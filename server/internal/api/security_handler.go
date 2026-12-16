package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/file4base/file4base-app/server/internal/auth"
	"github.com/file4base/file4base-app/server/internal/clientip"
	"github.com/file4base/file4base-app/server/internal/control"
	"github.com/file4base/file4base-app/server/internal/dbal"
	"github.com/file4base/file4base-app/server/internal/schema"
	"github.com/file4base/file4base-app/server/internal/telemetry"
	"github.com/go-chi/chi/v5"
)

// SecurityHandler serves authentication (login, logout, session) and the
// management of user accounts and layout/table permissions.
type SecurityHandler struct {
	dbMgr        *dbal.MultiDatabaseManager
	sessions     *auth.Store
	controlStore *control.Store
	// cutover retires the legacy super-owner sources (spec section 5).
	cutover  *legacyCutover
	throttle *auth.LoginThrottle
	// clientIP resolves the caller's address for the audit log, session
	// metadata and the login-throttle key, honouring forwarding headers only
	// from trusted proxies. A nil resolver falls back to the direct peer.
	clientIP *clientip.Resolver
	// superOwnerSeed bootstraps super-ownership for accounts named by
	// FILE4BASE_SUPER_OWNER. Keys are "database\x00username", both folded to
	// lower case. A seeded account signs in as a super-owner even before its
	// stored super_owner flag is set, so the first super-owner can exist
	// without another one to grant it.
	superOwnerSeed map[string]bool
	// adminDatabase mirrors FILE4BASE_ADMIN_DATABASE: owners of this database
	// are server administrators, so they may manage the super-owner switch even
	// before any super-owner exists (the bootstrap path from the UI, without the
	// FILE4BASE_SUPER_OWNER seed).
	adminDatabase string
}

// ConfigureServerAdmin records which database's owners are server
// administrators (FILE4BASE_ADMIN_DATABASE). Empty means none.
func (h *SecurityHandler) ConfigureServerAdmin(adminDatabase string) {
	h.adminDatabase = strings.ToLower(strings.TrimSpace(adminDatabase))
}

// isAdminDatabaseOwner reports whether an owner of the given database is a
// server administrator by virtue of FILE4BASE_ADMIN_DATABASE. Such an account
// signs in as an effective super-owner, so it can reach the server-wide tools
// and delegate super-owner from the UI without the FILE4BASE_SUPER_OWNER seed.
func (h *SecurityHandler) isAdminDatabaseOwner(database, role string) bool {
	return h.adminDatabase != "" && role == auth.RoleOwner && strings.EqualFold(database, h.adminDatabase)
}

// ConfigureSuperOwner records the FILE4BASE_SUPER_OWNER bootstrap seeds. Each
// entry is "database:username"; blank or malformed entries are ignored.
func (h *SecurityHandler) ConfigureSuperOwner(entries []string) {
	seed := make(map[string]bool, len(entries))
	for _, raw := range entries {
		db, user, ok := strings.Cut(raw, ":")
		db, user = strings.TrimSpace(db), strings.TrimSpace(user)
		if !ok || db == "" || user == "" {
			continue
		}
		seed[superOwnerSeedKey(db, user)] = true
	}
	h.superOwnerSeed = seed
}

func superOwnerSeedKey(database, username string) string {
	return strings.ToLower(strings.TrimSpace(database)) + "\x00" + strings.ToLower(strings.TrimSpace(username))
}

// isSeededSuperOwner reports whether an account is a bootstrap super-owner.
func (h *SecurityHandler) isSeededSuperOwner(database, username string) bool {
	return h.superOwnerSeed[superOwnerSeedKey(database, username)]
}

// errSuperOwnerTarget is the reason a caller that is not a super-owner gets
// for an operation on a super-owner account.
const errSuperOwnerTarget = "only a super-owner can manage a super-owner account"

// isEffectiveSuperOwner reports whether an account of the database signs in as
// a super-owner: its stored flag, the bootstrap seed, or ownership of the
// server administration database, as Login computes it.
func (h *SecurityHandler) isEffectiveSuperOwner(database string, u *schema.UserMetadata) bool {
	return u.SuperOwner || h.isSeededSuperOwner(database, u.Username) || h.isAdminDatabaseOwner(database, u.Role)
}

// guardSuperOwnerTarget refuses (403) an operation on another account that is
// a super-owner when the caller is not one: a database owner must not gain the
// server-wide privilege by taking over such an account (#209). It reports
// whether the operation may go on.
func (h *SecurityHandler) guardSuperOwnerTarget(w http.ResponseWriter, r *http.Request, target *schema.UserMetadata) bool {
	sess := currentSession(r)
	if sess.SuperOwner || sess.UserID == target.ID {
		return true
	}
	// GetUser may have read the account without its flag (legacy fallback),
	// so the stored flag is read again, and an error refuses the operation.
	stored, err := schemaService(r).StoredSuperOwner(r.Context(), target.ID)
	if err != nil {
		telemetry.WriteInternalError(w, r, fmt.Errorf("reading the super-owner flag: %w", err))
		return false
	}
	if !stored && !h.isEffectiveSuperOwner(sess.Database, target) {
		return true
	}
	// The protection outlives the legacy cutover: the account would be a
	// super-owner again were the cutover's record lost. A server
	// administrator clears the stored flag; a seeded name is released by
	// removing it from FILE4BASE_SUPER_OWNER.
	writeForbidden(w, r, errSuperOwnerTarget)
	return false
}

// errServerAccountManaged is the reason a change to a server account's row
// is refused: the account is managed in the control store, by the server's
// administrators, and its row in a database is an identity only.
const errServerAccountManaged = "this account is a server account: its password, role, status, second factor, super-owner flag and permissions are managed in Server Tools, not in the database"

// refuseServerAccountRow answers 409 server_account_managed when id is the
// row of a server account, and reports whether it did. Neither a database
// owner nor the account itself changes such a row (#190, findings 1 and 2):
// a password set on it would be a credential the control store knows
// nothing of, and a role or flag on it would be read as one.
func refuseServerAccountRow(w http.ResponseWriter, r *http.Request, id string) bool {
	if !schema.IsServerAccountMirror(id) {
		return false
	}
	writeCodedProblem(w, r, http.StatusConflict, "Server Account", errServerAccountManaged, "server_account_managed")
	return true
}

// codedProblem is a problem with a stable machine-readable code.
type codedProblem struct {
	telemetry.ProblemDetails
	Code string `json:"code"`
}

// writeCodedProblem writes an RFC 9457 problem that carries a code.
func writeCodedProblem(w http.ResponseWriter, r *http.Request, status int, title, detail, code string) {
	w.Header().Set("Content-Type", "application/problem+json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(codedProblem{
		ProblemDetails: telemetry.ProblemDetails{
			Type:     telemetry.DefaultTypeForStatus(status),
			Title:    title,
			Status:   status,
			Detail:   detail,
			Instance: r.URL.Path,
			TraceID:  telemetry.TraceIDFromContext(r.Context()),
		},
		Code: code,
	})
}

// DefaultLoginThrottle locks a database+username+client out for 15 minutes
// after 10 failed password checks in a row (a 15-minute window forgets
// earlier failures). FILE4BASE_LOGIN_MAX_ATTEMPTS=0 disables it.
func DefaultLoginThrottle() *auth.LoginThrottle {
	max := envInt("FILE4BASE_LOGIN_MAX_ATTEMPTS", 10)
	window := time.Duration(envInt("FILE4BASE_LOGIN_WINDOW_SECONDS", 900)) * time.Second
	lockout := time.Duration(envInt("FILE4BASE_LOGIN_LOCKOUT_SECONDS", 900)) * time.Second
	return auth.NewLoginThrottle(max, window, lockout)
}

func envInt(name string, def int) int {
	if raw := strings.TrimSpace(os.Getenv(name)); raw != "" {
		if v, err := strconv.Atoi(raw); err == nil && v >= 0 {
			return v
		}
	}
	return def
}

// loginThrottleKey is the throttle key of a sign-in attempt; see
// auth.LoginThrottleKey.
func loginThrottleKey(database, username string, r *http.Request, resolver *clientip.Resolver) string {
	ip, _, _ := extractClientSessionMeta(r, resolver)
	return auth.LoginThrottleKey(database, username, ip)
}

// serverAccountThrottleKey is the throttle key of a server account's sign-in
// attempt; see auth.ServerAccountThrottleKey.
func serverAccountThrottleKey(username string, r *http.Request, resolver *clientip.Resolver) string {
	ip, _, _ := extractClientSessionMeta(r, resolver)
	return auth.ServerAccountThrottleKey(username, ip)
}

// writeLockedOut refuses an attempt that is currently locked out.
func writeLockedOut(w http.ResponseWriter, r *http.Request, retryAfter time.Duration) {
	secs := int(retryAfter.Seconds())
	if secs < 1 {
		secs = 1
	}
	w.Header().Set("Retry-After", strconv.Itoa(secs))
	telemetry.WriteProblem(w, r, http.StatusTooManyRequests, "Too Many Attempts",
		fmt.Sprintf("too many failed attempts; try again in %d seconds", secs))
}

func NewSecurityHandler(dbMgr *dbal.MultiDatabaseManager, sessions *auth.Store) *SecurityHandler {
	return &SecurityHandler{
		dbMgr:    dbMgr,
		sessions: sessions,
	}
}

func NewSecurityHandlerWithControl(dbMgr *dbal.MultiDatabaseManager, sessions *auth.Store, controlStore *control.Store) *SecurityHandler {
	return &SecurityHandler{
		dbMgr:        dbMgr,
		sessions:     sessions,
		controlStore: controlStore,
	}
}

func (h *SecurityHandler) syncProjectSecurity(ctx context.Context, dbName string, svc *schema.Service) {
	if h.controlStore == nil || svc == nil || strings.TrimSpace(dbName) == "" {
		return
	}
	if meta, err := svc.GetSolutionMeta(ctx, dbName); err == nil {
		_ = h.controlStore.UpsertProject(ctx, control.ProjectRecord{
			Database:     dbName,
			Name:         meta.SolutionName,
			Engine:       string(h.dbMgr.Engine()),
			DesignLocked: meta.DesignLocked,
		})
	}
	users, err := svc.ListUsers(ctx)
	if err != nil {
		return
	}
	uRecs := make([]control.UserRecord, 0, len(users))
	for _, u := range users {
		uRecs = append(uRecs, control.UserRecord{
			ID:       u.ID,
			Username: u.Username,
			Role:     u.Role,
			IsActive: u.IsActive,
		})
		if lPerms, err := svc.GetUserPermissions(ctx, u.ID); err == nil {
			lpRecs := make([]control.LayoutPermissionRecord, 0, len(lPerms))
			for _, lp := range lPerms {
				lpRecs = append(lpRecs, control.LayoutPermissionRecord{
					UserID:      u.ID,
					LayoutID:    lp.LayoutID,
					LayoutName:  lp.LayoutName,
					AccessLevel: lp.AccessLevel,
				})
			}
			_ = h.controlStore.SetLayoutPermissions(ctx, dbName, u.ID, lpRecs)
		}
		if tPerms, err := svc.GetUserTablePermissions(ctx, u.ID); err == nil {
			tpRecs := make([]control.TablePermissionRecord, 0, len(tPerms))
			for _, tp := range tPerms {
				tpRecs = append(tpRecs, control.TablePermissionRecord{
					UserID:          u.ID,
					TableName:       tp.TableName,
					AccessLevel:     tp.AccessLevel,
					CanCreate:       tp.CanCreate,
					CanEdit:         tp.CanEdit,
					CanDelete:       tp.CanDelete,
					CanModifySchema: tp.CanModifySchema,
				})
			}
			_ = h.controlStore.SetTablePermissions(ctx, dbName, u.ID, tpRecs)
		}
	}
	_ = h.controlStore.SyncUsers(ctx, dbName, uRecs)
}

// RegisterPublicRoutes registers the endpoints reachable without a session.
func (h *SecurityHandler) RegisterPublicRoutes(r chi.Router) {
	r.Post("/api/v1/auth/login", h.Login)
}

// RegisterRoutes registers the endpoints that require a session.
func (h *SecurityHandler) RegisterRoutes(r chi.Router) {
	r.With(RequireSession).Post("/api/v1/auth/logout", h.Logout)
	r.With(RequireSession).Get("/api/v1/auth/session", h.CurrentSession)
	r.With(RequireSession).Post("/api/v1/auth/link", h.Link)
	r.With(RequireSession).Delete("/api/v1/auth/link/{database}", h.Unlink)

	r.Route("/api/v1/security", func(r chi.Router) {
		r.Use(RequireSession)
		// Database accounts and privilege sets: a server account needs a
		// full grant, even where a route lets admins through (spec 3.2).
		// On its own row it reaches the handler, which refuses the row.
		full, fullOrSelf := RequireFullAccess, requireFullAccessUnlessSelf
		r.With(RequireAdmin, full).Get("/users", h.ListUsers)
		r.With(RequireAdmin, full).Post("/users", h.CreateUser)
		r.With(fullOrSelf).Put("/users/{id}", h.UpdateUser) // admins, or a user changing their own password
		// Super-ownership is a server-wide privilege, so only a super-owner may
		// grant or revoke it (never a mere database owner or admin).
		r.With(RequireSuperOwner).Put("/users/{id}/super-owner", h.SetSuperOwner)
		r.With(RequireAdmin, fullOrSelf).Delete("/users/{id}", h.DeleteUser)
		r.With(fullOrSelf, deprecatedRoute).Get("/users/{id}/permissions", h.GetUserPermissions) // admins, or the user themselves
		r.With(RequireAdmin, fullOrSelf, deprecatedRoute).Put("/users/{id}/permissions", h.SetUserPermissions)
		r.With(fullOrSelf).Get("/users/{id}/table-permissions", h.GetUserTablePermissions) // admins, or the user themselves
		r.With(RequireAdmin, fullOrSelf).Put("/users/{id}/table-permissions", h.SetUserTablePermissions)
		r.With(fullOrSelf).Post("/users/{id}/mfa/setup", h.SetupUserMFA)
		r.With(fullOrSelf).Post("/users/{id}/mfa/enable", h.EnableUserMFA)
		r.With(fullOrSelf).Post("/users/{id}/mfa/disable", h.DisableUserMFA)
		r.With(RequireAdmin, full, deprecatedRoute).Get("/privileges", h.GetRolePrivileges)
		// Granting a capability to a role is a change to the security
		// policy of the database, so only an owner may make it.
		r.With(RequireOwner, deprecatedRoute).Put("/privileges", h.SetRolePrivileges)
		// Privilege sets (5.2). The caller is checked against its own set (6), so
		// these need a session, and a full grant on a server account, not a role.
		r.With(full).Get("/privilege-sets", h.ListPrivilegeSets)
		r.With(full).Post("/privilege-sets", h.CreatePrivilegeSet)
		r.With(full).Get("/privilege-sets/{id}", h.GetPrivilegeSet)
		r.With(full).Patch("/privilege-sets/{id}", h.UpdatePrivilegeSet)
		r.With(full).Delete("/privilege-sets/{id}", h.DeletePrivilegeSet)
		r.With(full).Post("/privilege-sets/{id}/duplicate", h.DuplicatePrivilegeSet)
		r.With(full).Get("/privilege-sets/{id}/tables", h.GetPrivilegeSetTables)
		r.With(full).Put("/privilege-sets/{id}/tables", h.PutPrivilegeSetTables)
		r.With(full).Get("/privilege-sets/{id}/fields", h.GetPrivilegeSetFields)
		r.With(full).Put("/privilege-sets/{id}/fields", h.PutPrivilegeSetFields)
		r.With(full).Get("/privilege-sets/{id}/layouts", h.GetPrivilegeSetLayouts)
		r.With(full).Put("/privilege-sets/{id}/layouts", h.PutPrivilegeSetLayouts)
		r.With(full).Get("/privilege-sets/{id}/value-lists", h.GetPrivilegeSetValueLists)
		r.With(full).Put("/privilege-sets/{id}/value-lists", h.PutPrivilegeSetValueLists)
		r.With(full).Get("/privilege-sets/{id}/scripts", h.GetPrivilegeSetScripts)
		r.With(full).Put("/privilege-sets/{id}/scripts", h.PutPrivilegeSetScripts)
		r.With(full).Put("/users/{id}/privilege-set", h.AssignPrivilegeSet)
	})
}

type LoginRequest struct {
	Database string `json:"database"`
	Username string `json:"username"`
	Password string `json:"password"`
	TOTPCode string `json:"totp_code,omitempty"`
}

// Login authenticates a user against one database and opens a session bound
// to that database. It changes no server-wide state.
func (h *SecurityHandler) Login(w http.ResponseWriter, r *http.Request) {
	var req LoginRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		telemetry.WriteProblem(w, r, http.StatusBadRequest, "Invalid JSON", "Request body contains invalid JSON format")
		return
	}

	dbName := strings.TrimSpace(req.Database)
	if dbName == "" {
		telemetry.WriteProblem(w, r, http.StatusUnprocessableEntity, "Validation Failed", "database is required")
		return
	}

	canonical, exists, err := h.dbMgr.LookupDatabase(r.Context(), dbName)
	if err != nil {
		if dbal.IsTooManyConnections(err) {
			telemetry.WriteDatabaseBusy(w, r)
			return
		}
		telemetry.WriteProblem(w, r, http.StatusServiceUnavailable, "Database Unavailable", "the database server is not reachable")
		return
	}
	if !exists {
		telemetry.WriteProblem(w, r, http.StatusNotFound, "Database Not Found", "database '"+dbName+"' does not exist on this server")
		return
	}
	dbName = canonical

	driver, err := h.dbMgr.DriverFor(r.Context(), dbName)
	if err != nil {
		if dbal.IsTooManyConnections(err) {
			telemetry.WriteDatabaseBusy(w, r)
			return
		}
		telemetry.WriteProblem(w, r, http.StatusServiceUnavailable, "Database Unavailable", "database '"+dbName+"' is not reachable")
		return
	}

	svc := schema.NewService(driver)
	// Signing in never initializes a database: only databases that already
	// carry the File4Base catalog accept logins. For those, pending catalog
	// migrations are applied (idempotent, creates no accounts).
	hasCatalog, catErr := svc.HasSystemCatalogErr(r.Context())
	if catErr != nil {
		if dbal.IsTooManyConnections(catErr) {
			telemetry.WriteDatabaseBusy(w, r)
			return
		}
		telemetry.WriteProblem(w, r, http.StatusServiceUnavailable, "Database Unavailable", "database '"+dbName+"' is not reachable")
		return
	}
	if !hasCatalog {
		telemetry.WriteProblem(w, r, http.StatusUnauthorized, "Authentication Failed", schema.ErrInvalidCredentials.Error())
		return
	}
	if err := svc.EnsureSystemTables(r.Context()); err != nil {
		if dbal.IsTooManyConnections(err) {
			telemetry.WriteDatabaseBusy(w, r)
			return
		}
		telemetry.WriteInternalError(w, r, errors.New("failed preparing the system catalog"))
		return
	}

	isServer, err := h.takesServerAccountPath(r.Context(), req.Username, dbName)
	if err != nil {
		if dbal.IsTooManyConnections(err) {
			w.Header().Set("Retry-After", telemetry.DatabaseBusyRetryAfter)
		}
		writeServerAccountsUnavailable(w, r)
		return
	}
	throttleKey := loginThrottleKey(dbName, req.Username, r, h.clientIP)
	if isServer {
		throttleKey = serverAccountThrottleKey(req.Username, r, h.clientIP)
	}
	if ok, retryAfter := h.throttle.Allow(throttleKey); !ok {
		writeLockedOut(w, r, retryAfter)
		return
	}

	if isServer {
		h.signInServerAccount(w, r, dbName, driver, svc, throttleKey, req.Username, req.Password)
		return
	}

	user, err := svc.Authenticate(r.Context(), req.Username, req.Password, req.TOTPCode)
	if err != nil {
		if dbal.IsTooManyConnections(err) {
			telemetry.WriteDatabaseBusy(w, r)
			return
		}
		// A missing second factor is not a wrong credential: the first factor
		// was right, so it does not count against the limit.
		if !errors.Is(err, schema.ErrMFARequired) {
			if locked, retryAfter := h.throttle.Fail(throttleKey); locked {
				writeLockedOut(w, r, retryAfter)
				return
			}
		}
		if errors.Is(err, schema.ErrMFARequired) {
			w.Header().Set("Content-Type", "application/problem+json")
			w.WriteHeader(http.StatusUnauthorized)
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"type":         "about:blank",
				"title":        "MFA Required",
				"status":       http.StatusUnauthorized,
				"detail":       err.Error(),
				"mfa_required": true,
			})
			return
		}
		telemetry.WriteProblem(w, r, http.StatusUnauthorized, "Authentication Failed", err.Error())
		return
	}

	h.throttle.Succeed(throttleKey)
	h.syncProjectSecurity(r.Context(), dbName, svc)

	// Effective super-ownership combines the account's stored flag, the
	// bootstrap seed, and ownership of the server administration database (which
	// already confers server-wide administration). Computing it here means a
	// server administrator can manage the super-owner switch from the UI without
	// the FILE4BASE_SUPER_OWNER seed, and the response and session agree on what
	// the caller may do before any grant has been persisted.
	// After the legacy cutover (spec section 5) none of the three grants
	// anything; whether it happened is read only when one of them applies.
	superOwner, err := h.cutover.legacyGrant(r.Context(), user.SuperOwner ||
		h.isSeededSuperOwner(dbName, user.Username) ||
		h.isAdminDatabaseOwner(dbName, user.Role))
	if err != nil {
		writeLegacyCutoverUnavailable(w, r)
		return
	}
	user.SuperOwner = superOwner

	token, sess, err := h.sessions.Create(user.ID, user.Username, user.Role, dbName, user.Stamp, user.SuperOwner)
	if err != nil {
		telemetry.WriteInternalError(w, r, errors.New("failed creating session"))
		return
	}
	clientIP, webContainer, userAgent := extractClientSessionMeta(r, h.clientIP)
	h.sessions.TouchMeta(token, clientIP, webContainer, userAgent)

	// The capabilities of the account's privilege set (5.2) travel with the
	// sign-in so a client can tell a user what they may do before they try
	// it. They are a courtesy: the server enforces them on every call (#39).
	capabilities, err := svc.AccountCapabilities(r.Context(), user.ID)
	if err != nil {
		telemetry.WriteInternalError(w, r, errors.New("failed reading role privileges"))
		return
	}

	resp := map[string]interface{}{
		"status":       "ok",
		"database":     dbName,
		"user":         user,
		"token":        token,
		"token_type":   "Bearer",
		"capabilities": capabilities,
		"expires_at":   sess.ExpiresAt.UTC().Format(time.RFC3339),
	}
	// The solutions this one reads are signed in to with the same
	// credentials where they are accepted (#107). One that is not stays for
	// the user to open; it never fails this sign-in.
	if linked := h.linkDependencies(r, sess.Group, dbName, svc, req.Username, req.Password); len(linked) > 0 {
		resp["linked"] = linked
	}
	h.addSignInProjectFields(r.Context(), dbName, resp)

	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(resp)
}

// Logout revokes the caller's session, and with the sign-in that started a
// session group every session linked to it.
func (h *SecurityHandler) Logout(w http.ResponseWriter, r *http.Request) {
	h.sessions.Revoke(auth.TokenFromContext(r.Context()))
	w.WriteHeader(http.StatusNoContent)
}

// CurrentSession returns the user and database of the caller's session.
func (h *SecurityHandler) CurrentSession(w http.ResponseWriter, r *http.Request) {
	sess := currentSession(r)
	svc := schemaService(r)
	perms, err := svc.GetUserPermissions(r.Context(), sess.UserID)
	if err != nil {
		perms = make([]schema.UserLayoutPermission, 0)
	}
	tablePerms, err := svc.GetUserTablePermissions(r.Context(), sess.UserID)
	if err != nil {
		tablePerms = make([]schema.UserTablePermission, 0)
	}

	var capabilities []string
	if sess.ServerAccount != "" {
		capabilities = serverGrantCapabilities(sess.Grant)
	} else if capabilities, err = svc.AccountCapabilities(r.Context(), sess.UserID); err != nil {
		telemetry.WriteInternalError(w, r, err)
		return
	}

	resp := map[string]interface{}{
		"database":     sess.Database,
		"capabilities": capabilities,
		"user": schema.AuthUser{
			ID:               sess.UserID,
			Username:         sess.Username,
			Role:             sess.Role,
			IsActive:         true,
			SuperOwner:       sess.SuperOwner,
			Permissions:      perms,
			TablePermissions: tablePerms,
		},
		"expires_at": sess.ExpiresAt.UTC().Format(time.RFC3339),
		"linked":     h.linkedSolutions(sess.Group),
	}
	if sess.ServerAccount != "" {
		// A courtesy for the interface: the server checks every call.
		resp["server_account"] = true
		resp["access"] = sess.Grant
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(resp)
}

func (h *SecurityHandler) ListUsers(w http.ResponseWriter, r *http.Request) {
	svc := schemaService(r)
	users, err := svc.ListUsers(r.Context())
	if err != nil {
		telemetry.WriteInternalError(w, r, err)
		return
	}
	h.syncProjectSecurity(r.Context(), currentSession(r).Database, svc)

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(users)
}

type CreateUserRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
	Role     string `json:"role"`
	IsActive *bool  `json:"is_active,omitempty"`
}

func (h *SecurityHandler) CreateUser(w http.ResponseWriter, r *http.Request) {
	var req CreateUserRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		telemetry.WriteProblem(w, r, http.StatusBadRequest, "Invalid JSON", "Request body contains invalid JSON format")
		return
	}

	// Only an owner can mint another owner
	if req.Role == auth.RoleOwner && !currentSession(r).IsOwner() {
		writeForbidden(w, r, "only an owner can create owner accounts")
		return
	}
	// An account with a bootstrap super-owner name signs in as a
	// super-owner until the legacy cutover, and the name stays out of
	// database owners' reach while FILE4BASE_SUPER_OWNER names it.
	if sess := currentSession(r); !sess.SuperOwner && h.isSeededSuperOwner(sess.Database, req.Username) {
		writeForbidden(w, r, errSuperOwnerTarget)
		return
	}

	svc := schemaService(r)
	var user *schema.UserMetadata
	var err error
	if req.IsActive != nil {
		user, err = svc.CreateUser(r.Context(), req.Username, req.Password, req.Role, *req.IsActive)
	} else {
		user, err = svc.CreateUser(r.Context(), req.Username, req.Password, req.Role)
	}
	if err != nil {
		telemetry.WriteProblem(w, r, http.StatusBadRequest, "User Creation Error", err.Error())
		return
	}
	h.syncProjectSecurity(r.Context(), currentSession(r).Database, svc)

	var warnings []nameCollision
	if driver, ok := dbal.DriverFromContext(r.Context()); ok {
		if c := databaseAccountCollision(r.Context(), h.controlStore, driver, currentSession(r).Database, user.Username); c != nil {
			warnings = append(warnings, *c)
		}
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(struct {
		*schema.UserMetadata
		Warnings []nameCollision `json:"warnings,omitempty"`
	}{user, warnings})
}

type UpdateUserRequest struct {
	Password string `json:"password,omitempty"`
	// CurrentPassword is required when a user changes their own password.
	CurrentPassword string `json:"current_password,omitempty"`
	Role            string `json:"role"`
	IsActive        *bool  `json:"is_active,omitempty"`
}

func (h *SecurityHandler) UpdateUser(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if refuseServerAccountRow(w, r, id) {
		return
	}
	var req UpdateUserRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		telemetry.WriteProblem(w, r, http.StatusBadRequest, "Invalid JSON", "Request body contains invalid JSON format")
		return
	}

	sess := currentSession(r)
	svc := schemaService(r)

	target, err := svc.GetUser(r.Context(), id)
	if err != nil {
		telemetry.WriteProblem(w, r, http.StatusNotFound, "User Not Found", err.Error())
		return
	}
	if req.Role == "" {
		req.Role = target.Role
	}
	isSelf := sess.UserID == target.ID
	if !h.guardSuperOwnerTarget(w, r, target) {
		return
	}

	switch {
	case sess.IsOwner():
		// Owners manage every account but super-owners (guarded above).
	case sess.IsAdmin():
		// Admins manage admins and users, but can neither touch owner
		// accounts nor promote anyone to owner.
		if target.Role == auth.RoleOwner || req.Role == auth.RoleOwner {
			writeForbidden(w, r, "only an owner can manage owner accounts")
			return
		}
	case isSelf:
		// Regular users may only change their own password.
		if req.Role != target.Role || req.IsActive != nil {
			writeForbidden(w, r, "you can only change your own password")
			return
		}
	default:
		writeForbidden(w, r, "your role does not allow this operation")
		return
	}
	// Changing your own password takes the current one, as FileMaker's Change
	// Password does: a stolen session alone must not make a takeover permanent.
	if isSelf && req.Password != "" && !h.checkCurrentPassword(w, r, svc, target, req.CurrentPassword) {
		return
	}

	if err := svc.UpdateUser(r.Context(), id, req.Password, req.Role, req.IsActive); err != nil {
		telemetry.WriteProblem(w, r, http.StatusBadRequest, "User Update Error", err.Error())
		return
	}
	h.syncProjectSecurity(r.Context(), sess.Database, svc)

	// Credentials, role or status changed: the user's other sessions must not
	// outlive the change. The caller keeps their own session when editing themselves.
	deactivated := req.IsActive != nil && !*req.IsActive
	if req.Password != "" || req.Role != target.Role || deactivated {
		keep := ""
		if isSelf && !deactivated && req.Role == target.Role {
			keep = auth.TokenFromContext(r.Context())
		}
		h.sessions.RevokeUser(sess.Database, id, keep)
		if keep != "" {
			// The session the user changed their password from stays valid.
			if stamp, err := svc.CurrentAccountStamp(r.Context(), id); err == nil {
				h.sessions.Restamp(keep, stamp)
			}
		}
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]string{
		"id":     id,
		"status": "updated",
	})
}

// checkCurrentPassword verifies the current password a user gives to change
// their own. A wrong one counts against the sign-in throttle of the account,
// so a session cannot be used to guess it. It writes the refusal and reports
// whether the change may go on.
func (h *SecurityHandler) checkCurrentPassword(w http.ResponseWriter, r *http.Request, svc *schema.Service, target *schema.UserMetadata, current string) bool {
	if current == "" {
		writeForbidden(w, r, "enter your current password to change it")
		return false
	}
	key := loginThrottleKey(currentSession(r).Database, target.Username, r, h.clientIP)
	if ok, retryAfter := h.throttle.Allow(key); !ok {
		writeLockedOut(w, r, retryAfter)
		return false
	}
	if err := svc.VerifyUserPassword(r.Context(), target.ID, current); err != nil {
		if !errors.Is(err, schema.ErrInvalidCredentials) {
			telemetry.WriteInternalError(w, r, err)
			return false
		}
		if locked, retryAfter := h.throttle.Fail(key); locked {
			writeLockedOut(w, r, retryAfter)
			return false
		}
		writeForbidden(w, r, "the current password is incorrect")
		return false
	}
	h.throttle.Succeed(key)
	return true
}

type SetSuperOwnerRequest struct {
	SuperOwner bool `json:"super_owner"`
}

// SetSuperOwner grants or revokes the super-owner privilege of an account in
// the caller's database. Only a super-owner may call it (RequireSuperOwner),
// the privilege can only sit on an owner account, and a super-owner may not
// strip their own privilege (so the population cannot lock itself out by
// accident). The target's other sessions are revoked so the change takes hold
// at once.
//
// After the legacy cutover (spec section 5) the flag grants nothing: setting
// it answers 409 legacy_super_owner_retired, and clearing it, which lifts the
// account's protection from its database's owners, is still allowed.
func (h *SecurityHandler) SetSuperOwner(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if refuseServerAccountRow(w, r, id) {
		return
	}
	var req SetSuperOwnerRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		telemetry.WriteProblem(w, r, http.StatusBadRequest, "Invalid JSON", "Request body contains invalid JSON format")
		return
	}
	retired, err := h.cutover.retired(r.Context())
	if err != nil {
		writeLegacyCutoverUnavailable(w, r)
		return
	}
	if retired && req.SuperOwner {
		writeCodedProblem(w, r, http.StatusConflict, "Super-Owner Retired",
			"server administration is held by server accounts with administer_server; the super-owner flag no longer grants anything, and can only be cleared",
			codeLegacySuperOwnerRetired)
		return
	}

	sess := currentSession(r)
	svc := schemaService(r)

	target, err := svc.GetUser(r.Context(), id)
	if err != nil {
		telemetry.WriteProblem(w, r, http.StatusNotFound, "User Not Found", err.Error())
		return
	}
	if req.SuperOwner && target.Role != auth.RoleOwner {
		telemetry.WriteProblem(w, r, http.StatusUnprocessableEntity, "Owner Required",
			"super-owner can only be granted to an owner account")
		return
	}
	if sess.UserID == target.ID && !req.SuperOwner {
		writeForbidden(w, r, "you cannot remove your own super-owner privilege; ask another super-owner")
		return
	}

	if err := svc.SetSuperOwner(r.Context(), id, req.SuperOwner); err != nil {
		telemetry.WriteProblem(w, r, http.StatusBadRequest, "Super-Owner Update Error", err.Error())
		return
	}
	h.syncProjectSecurity(r.Context(), sess.Database, svc)
	// The target's privilege changed; drop their existing sessions so it is
	// re-evaluated on the next sign-in.
	h.sessions.RevokeUser(sess.Database, id, "")

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"id":          id,
		"super_owner": req.SuperOwner,
		"status":      "updated",
	})
}

func (h *SecurityHandler) DeleteUser(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if refuseServerAccountRow(w, r, id) {
		return
	}
	sess := currentSession(r)
	svc := schemaService(r)

	target, err := svc.GetUser(r.Context(), id)
	if err != nil {
		telemetry.WriteProblem(w, r, http.StatusNotFound, "User Not Found", err.Error())
		return
	}
	if target.ID == sess.UserID {
		telemetry.WriteProblem(w, r, http.StatusBadRequest, "User Deletion Error", "you cannot delete your own account")
		return
	}
	if !h.guardSuperOwnerTarget(w, r, target) {
		return
	}
	if target.Role == auth.RoleOwner && !sess.IsOwner() {
		writeForbidden(w, r, "only an owner can manage owner accounts")
		return
	}

	if err := svc.DeleteUser(r.Context(), id); err != nil {
		telemetry.WriteProblem(w, r, http.StatusBadRequest, "User Deletion Error", err.Error())
		return
	}
	h.sessions.RevokeUser(sess.Database, id, "")
	h.syncProjectSecurity(r.Context(), sess.Database, svc)

	w.WriteHeader(http.StatusNoContent)
}

func (h *SecurityHandler) GetUserPermissions(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	sess := currentSession(r)
	if !sess.IsAdmin() && sess.UserID != id {
		writeForbidden(w, r, "you can only read your own permissions")
		return
	}

	perms, err := schemaService(r).GetUserPermissions(r.Context(), id)
	if err != nil {
		telemetry.WriteProblem(w, r, http.StatusNotFound, "User Permissions Not Found", err.Error())
		return
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(perms)
}

type SetPermissionsRequest struct {
	Permissions []schema.UserLayoutPermission `json:"permissions"`
}

func (h *SecurityHandler) SetUserPermissions(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if refuseServerAccountRow(w, r, id) {
		return
	}
	var req SetPermissionsRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		telemetry.WriteProblem(w, r, http.StatusBadRequest, "Invalid JSON", "Request body contains invalid JSON format")
		return
	}

	svc := schemaService(r)
	target, err := svc.GetUser(r.Context(), id)
	if err != nil {
		telemetry.WriteProblem(w, r, http.StatusNotFound, "User Not Found", err.Error())
		return
	}
	if !h.guardSuperOwnerTarget(w, r, target) {
		return
	}
	if target.Role == auth.RoleOwner && !currentSession(r).IsOwner() {
		writeForbidden(w, r, "only an owner can modify an owner account's permissions")
		return
	}

	if err := svc.SetUserPermissions(r.Context(), id, req.Permissions); err != nil {
		telemetry.WriteProblem(w, r, http.StatusBadRequest, "Permission Update Error", err.Error())
		return
	}
	h.syncProjectSecurity(r.Context(), currentSession(r).Database, svc)

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]string{"status": "updated"})
}

func (h *SecurityHandler) GetUserTablePermissions(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	sess := currentSession(r)
	if !sess.IsAdmin() && sess.UserID != id {
		writeForbidden(w, r, "you can only read your own permissions")
		return
	}

	perms, err := schemaService(r).GetUserTablePermissions(r.Context(), id)
	if err != nil {
		telemetry.WriteProblem(w, r, http.StatusNotFound, "User Table Permissions Not Found", err.Error())
		return
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(perms)
}

type SetTablePermissionsRequest struct {
	Permissions []schema.UserTablePermission `json:"permissions"`
}

func (h *SecurityHandler) SetUserTablePermissions(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if refuseServerAccountRow(w, r, id) {
		return
	}
	var req SetTablePermissionsRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		telemetry.WriteProblem(w, r, http.StatusBadRequest, "Invalid JSON", "Request body contains invalid JSON format")
		return
	}

	svc := schemaService(r)
	target, err := svc.GetUser(r.Context(), id)
	if err != nil {
		telemetry.WriteProblem(w, r, http.StatusNotFound, "User Not Found", err.Error())
		return
	}
	if !h.guardSuperOwnerTarget(w, r, target) {
		return
	}
	if target.Role == auth.RoleOwner && !currentSession(r).IsOwner() {
		writeForbidden(w, r, "only an owner can modify an owner account's table permissions")
		return
	}

	if err := svc.SetUserTablePermissions(r.Context(), id, req.Permissions); err != nil {
		telemetry.WriteProblem(w, r, http.StatusBadRequest, "Table Permission Update Error", err.Error())
		return
	}
	h.syncProjectSecurity(r.Context(), currentSession(r).Database, svc)

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]string{"status": "updated"})
}

type rolePrivilegesRequest struct {
	Privileges []schema.RolePrivileges `json:"privileges"`
}

// GetRolePrivileges returns the capabilities each account role holds (#39).
func (h *SecurityHandler) GetRolePrivileges(w http.ResponseWriter, r *http.Request) {
	privileges, err := schemaService(r).ListRolePrivileges(r.Context())
	if err != nil {
		telemetry.WriteInternalError(w, r, err)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"capabilities": schema.Capabilities(),
		"privileges":   privileges,
	})
}

// SetRolePrivileges replaces the capabilities of the roles in the request.
// The owner's entry is stored fully granted whatever it says: an owner must
// not be able to lock themselves out of their own database.
func (h *SecurityHandler) SetRolePrivileges(w http.ResponseWriter, r *http.Request) {
	var req rolePrivilegesRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		telemetry.WriteProblem(w, r, http.StatusBadRequest, "Invalid Request", "the request body is not valid JSON")
		return
	}
	svc := schemaService(r)
	// A client from before fmrest does not send it, which leaves it as is.
	if err := svc.SetRolePrivileges(r.Context(), req.Privileges); err != nil {
		if errors.Is(err, schema.ErrUnknownRole) {
			telemetry.WriteProblem(w, r, http.StatusUnprocessableEntity, "Unknown Role", err.Error())
			return
		}
		telemetry.WriteInternalError(w, r, err)
		return
	}
	// A Data API session is checked for fmrest when it signs in only, so
	// the sessions of a role that no longer holds it are closed now; all of
	// them when what is stored cannot be read back.
	stored, err := svc.ListRolePrivileges(r.Context())
	for _, role := range schema.PrivilegeRoles() {
		held := false
		for _, p := range stored {
			held = held || (err == nil && p.Role == role && p.FMRest)
		}
		if !held {
			h.sessions.RevokeDataAPIRole(currentSession(r).Database, role)
		}
	}
	h.GetRolePrivileges(w, r)
}

func (h *SecurityHandler) canManageUserMFA(w http.ResponseWriter, r *http.Request, targetID string) (*schema.UserMetadata, bool) {
	// A server account's second factor belongs to the control store, which
	// does not ask for one yet: a code enrolled on its row would never be
	// checked (#190, 3).
	if refuseServerAccountRow(w, r, targetID) {
		return nil, false
	}
	sess := currentSession(r)
	svc := schemaService(r)
	target, err := svc.GetUser(r.Context(), targetID)
	if err != nil {
		telemetry.WriteProblem(w, r, http.StatusNotFound, "User Not Found", err.Error())
		return nil, false
	}
	isSelf := sess.UserID == target.ID
	if !h.guardSuperOwnerTarget(w, r, target) {
		return nil, false
	}
	switch {
	case sess.IsOwner():
		return target, true
	case sess.IsAdmin():
		if target.Role == auth.RoleOwner {
			writeForbidden(w, r, "only an owner can manage owner accounts")
			return nil, false
		}
		return target, true
	case isSelf:
		return target, true
	default:
		writeForbidden(w, r, "your role does not allow this operation")
		return nil, false
	}
}

// SetupUserMFA generates a TOTP secret and otpauth:// URI for Google Authenticator.
func (h *SecurityHandler) SetupUserMFA(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if _, ok := h.canManageUserMFA(w, r, id); !ok {
		return
	}
	svc := schemaService(r)
	issuer := "File4Base (" + currentSession(r).Database + ")"
	resp, err := svc.SetupUserMFA(r.Context(), id, issuer)
	if err != nil {
		telemetry.WriteProblem(w, r, http.StatusBadRequest, "MFA Setup Error", err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(resp)
}

type enableMFARequest struct {
	Code            string `json:"code"`
	Secret          string `json:"secret,omitempty"`
	CurrentPassword string `json:"current_password,omitempty"`
	CurrentCode     string `json:"current_code,omitempty"`
}

// EnableUserMFA verifies a 6-digit TOTP code and enables MFA on the account.
// Re-enrolling one's own already-active MFA requires the current password and
// a live TOTP code from the currently active secret.
func (h *SecurityHandler) EnableUserMFA(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	target, ok := h.canManageUserMFA(w, r, id)
	if !ok {
		return
	}
	var req enableMFARequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		telemetry.WriteProblem(w, r, http.StatusBadRequest, "Invalid JSON", "Request body contains invalid JSON format")
		return
	}
	svc := schemaService(r)
	isSelf := currentSession(r).UserID == target.ID
	if isSelf && target.MFAEnabled {
		if !h.checkCurrentPassword(w, r, svc, target, req.CurrentPassword) {
			return
		}
		if strings.TrimSpace(req.CurrentCode) == "" {
			writeForbidden(w, r, "enter your current 6-digit authenticator code to change MFA")
			return
		}
		if err := svc.VerifyUserTOTP(r.Context(), id, req.CurrentCode); err != nil {
			writeForbidden(w, r, "invalid current authenticator code")
			return
		}
	}
	if err := svc.EnableUserMFA(r.Context(), id, req.Secret, req.Code); err != nil {
		telemetry.WriteProblem(w, r, http.StatusBadRequest, "MFA Verification Failed", err.Error())
		return
	}
	// The Data API cannot ask for the second factor, so the account's Data
	// API sessions end now, as its sign-in there is refused from now on.
	h.sessions.RevokeDataAPIUser(currentSession(r).Database, id)
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"id":          id,
		"mfa_enabled": true,
		"status":      "enabled",
	})
}

type disableMFARequest struct {
	CurrentPassword string `json:"current_password,omitempty"`
	Code            string `json:"code,omitempty"`
}

// DisableUserMFA turns off MFA and clears the TOTP secret on the account.
// Disabling one's own active MFA requires the current password and a live TOTP
// code so a stolen bearer session alone cannot strip the second factor.
func (h *SecurityHandler) DisableUserMFA(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	target, ok := h.canManageUserMFA(w, r, id)
	if !ok {
		return
	}
	var req disableMFARequest
	if r.Body != nil {
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
			telemetry.WriteProblem(w, r, http.StatusBadRequest, "Invalid JSON", "Request body contains invalid JSON format")
			return
		}
	}
	svc := schemaService(r)
	isSelf := currentSession(r).UserID == target.ID
	if isSelf && target.MFAEnabled {
		if !h.checkCurrentPassword(w, r, svc, target, req.CurrentPassword) {
			return
		}
		if strings.TrimSpace(req.Code) == "" {
			writeForbidden(w, r, "enter your 6-digit authenticator code to disable MFA")
			return
		}
		if err := svc.VerifyUserTOTP(r.Context(), id, req.Code); err != nil {
			writeForbidden(w, r, "invalid 6-digit authenticator code")
			return
		}
	}
	if err := svc.DisableUserMFA(r.Context(), id); err != nil {
		telemetry.WriteProblem(w, r, http.StatusBadRequest, "MFA Disable Error", err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"id":          id,
		"mfa_enabled": false,
		"status":      "disabled",
	})
}
