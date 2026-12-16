package api

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/file4base/file4base-app/server/internal/auth"
	"github.com/file4base/file4base-app/server/internal/clientip"
	"github.com/file4base/file4base-app/server/internal/control"
	"github.com/file4base/file4base-app/server/internal/dbal"
	"github.com/file4base/file4base-app/server/internal/schema"
	"github.com/file4base/file4base-app/server/internal/telemetry"
	"github.com/go-chi/chi/v5"
)

// AuthMiddleware resolves the caller's session from the Authorization header
// and binds the request to the session's database.
type AuthMiddleware struct {
	sessions *auth.Store
	dbMgr    *dbal.MultiDatabaseManager
	// clientIP resolves the caller's address for session metadata, honouring
	// forwarding headers only from trusted proxies. A nil resolver falls back
	// to the direct peer address.
	clientIP *clientip.Resolver
	// serverAccounts checks the server accounts that sessions were opened
	// with. Nil means no server account can have a live session.
	serverAccounts serverAccountChecker
	// adminDatabase is FILE4BASE_ADMIN_DATABASE (see capAdminDatabase).
	adminDatabase string
	// cutover ends database-account sessions that hold legacy super-owner
	// authority once it is retired (spec section 5).
	cutover *legacyCutover
}

// serverAccountChecker is the part of the control store a session needs to
// confirm its server account is still valid for its database, and to read
// the grant it holds there now; and, for a console session, the account
// with its roles.
type serverAccountChecker interface {
	ServerAccountSession(ctx context.Context, accountID, database string) (control.SessionAccess, error)
	GetServerAccount(ctx context.Context, id string) (*control.ServerAccount, error)
}

// currentStamp returns the stamp the session's account has now: from the
// server account for a server-account session, from the database row
// otherwise. For a server-account session it also puts the grant resolved
// now into sess: its role, server administration and grant come from the
// control store on every request, never from the session or the database.
func (m *AuthMiddleware) currentStamp(ctx context.Context, sess *auth.Session, driver dbal.DatabaseDriver) (string, error) {
	if sess.ServerAccount == "" {
		return schema.NewService(driver).CurrentAccountStamp(ctx, sess.UserID)
	}
	if m.serverAccounts == nil {
		return "", control.ErrServerAccountNotFound
	}
	now, err := m.serverAccounts.ServerAccountSession(ctx, sess.ServerAccount, sess.Database)
	if err != nil {
		return "", err
	}
	now.Access = capAdminDatabase(now.Access, sess.Database, m.adminDatabase, now.AdministerServer)
	applyServerAccess(sess, now)
	return now.Stamp, nil
}

// ValidateToken verifies that token names an active session whose account
// stamp and legacy-cutover state still match the backing store, revoking the
// token when the account was disabled, deleted, demoted, or re-passworded.
func (m *AuthMiddleware) ValidateToken(ctx context.Context, token string) (auth.Session, bool) {
	sess, ok := m.sessions.Get(token)
	if !ok {
		return auth.Session{}, false
	}
	driver, err := m.dbMgr.DriverFor(ctx, sess.Database)
	if err != nil {
		return auth.Session{}, false
	}
	stamp, err := m.currentStamp(ctx, &sess, driver)
	if err != nil && !errors.Is(err, schema.ErrAccountNotFound) && !errors.Is(err, control.ErrServerAccountNotFound) {
		return auth.Session{}, false
	}
	if err != nil || stamp != sess.Stamp {
		m.sessions.Revoke(token)
		return auth.Session{}, false
	}
	retired, err := legacySessionRetired(ctx, m.cutover, sess)
	if err != nil {
		return auth.Session{}, false
	}
	if retired {
		m.sessions.Revoke(token)
		return auth.Session{}, false
	}
	return sess, true
}

// capAdminDatabase keeps a data grant from becoming server administration.
// The owners of the server administration database are server
// administrators, and full access there includes making owners (an account,
// a solution import, a migration), so a full grant on it applies as
// read_write with design unless the account holds administer_server.
func capAdminDatabase(a control.Access, database, adminDatabase string, administer bool) control.Access {
	if administer || adminDatabase == "" || a.Level != control.LevelFull || !strings.EqualFold(database, adminDatabase) {
		return a
	}
	a.Level, a.Design = control.LevelReadWrite, true
	return a
}

// sessionRoleForGrant maps a grant to the session role the server already
// enforces (spec 2.3): full is owner, read_write with design is admin,
// anything else user.
func sessionRoleForGrant(a control.Access) string {
	switch {
	case a.Level == control.LevelFull:
		return auth.RoleOwner
	case a.Level == control.LevelReadWrite && a.Design:
		return auth.RoleAdmin
	default:
		return auth.RoleUser
	}
}

// applyServerAccess sets what a server-account session may do from the
// state the control store holds now.
func applyServerAccess(sess *auth.Session, now control.SessionAccess) {
	sess.Role = sessionRoleForGrant(now.Access)
	sess.SuperOwner = now.AdministerServer
	sess.Grant = auth.ServerGrant{
		Level: now.Access.Level, Client: now.Access.Paths.Client,
		Export: now.Access.Export, Import: now.Access.Import, Design: now.Access.Design,
	}
}

// NewAuthMiddleware creates the session-resolving middleware.
func NewAuthMiddleware(sessions *auth.Store, dbMgr *dbal.MultiDatabaseManager) *AuthMiddleware {
	return &AuthMiddleware{sessions: sessions, dbMgr: dbMgr}
}

// bearerToken extracts the token from an "Authorization: Bearer <token>" header.
func bearerToken(r *http.Request) string {
	header := strings.TrimSpace(r.Header.Get("Authorization"))
	const prefix = "bearer "
	if len(header) <= len(prefix) || !strings.EqualFold(header[:len(prefix)], prefix) {
		return ""
	}
	return strings.TrimSpace(header[len(prefix):])
}

// requestedDatabase returns the database a client explicitly named on the request, if any.
func requestedDatabase(r *http.Request) string {
	if r.URL.Path == effectiveAccessPath ||
		r.URL.Path == "/api/v1/server/backups" || strings.HasPrefix(r.URL.Path, "/api/v1/server/backups/") ||
		r.URL.Path == "/api/v1/server/maintenance" || strings.HasPrefix(r.URL.Path, "/api/v1/server/maintenance/") {
		// These server tools take ?database= as the target of a server
		// administrator's operation, rather than switching the caller's session.
		return strings.TrimSpace(r.Header.Get("X-Database-Name"))
	}
	if name := strings.TrimSpace(r.URL.Query().Get("database")); name != "" {
		return name
	}
	return strings.TrimSpace(r.Header.Get("X-Database-Name"))
}

func writeUnauthorized(w http.ResponseWriter, r *http.Request, detail string) {
	w.Header().Set("WWW-Authenticate", `Bearer realm="file4base"`)
	telemetry.WriteProblem(w, r, http.StatusUnauthorized, "Authentication Required", detail)
}

func extractClientSessionMeta(r *http.Request, resolver *clientip.Resolver) (clientIP, webContainer, userAgent string) {
	// The client address is only derived from X-Forwarded-For / X-Real-IP when
	// the request arrived through a configured trusted proxy; otherwise those
	// headers are attacker-controlled and the direct peer address is used.
	clientIP = resolver.ClientIP(r)
	webContainer = strings.TrimSpace(r.Header.Get("X-Web-Container"))
	if webContainer == "" {
		if strings.Contains(strings.ToLower(r.UserAgent()), "dart") {
			webContainer = "desktop-native"
		} else {
			webContainer = "direct-api"
		}
	}
	userAgent = strings.TrimSpace(r.UserAgent())
	return clientIP, webContainer, userAgent
}

// attach loads the session for the request's bearer token into the context.
// It returns the request unchanged (ok=false) when there is no valid session.
func (m *AuthMiddleware) attach(w http.ResponseWriter, r *http.Request) (*http.Request, bool, bool) {
	token := bearerToken(r)
	if token == "" {
		return r, false, false
	}
	sess, ok := m.sessions.Get(token)
	if !ok {
		// A console token is looked at only on the console's routes: it
		// is not a session anywhere else.
		if isServerPath(r) {
			return m.attachConsole(w, r, token)
		}
		return r, false, false
	}

	driver, err := m.dbMgr.DriverFor(r.Context(), sess.Database)
	if err != nil {
		if dbal.IsTooManyConnections(err) {
			telemetry.WriteDatabaseBusy(w, r)
			return r, false, true
		}
		telemetry.WriteProblem(w, r, http.StatusServiceUnavailable, "Database Unavailable",
			"the database bound to this session is not reachable")
		return r, false, true
	}

	// The account must still be in the state the session was opened with:
	// this rejects sessions of deleted, disabled, demoted or re-passworded
	// accounts, including one created by a sign-in that raced a revocation.
	stamp, err := m.currentStamp(r.Context(), &sess, driver)
	if err != nil && !errors.Is(err, schema.ErrAccountNotFound) && !errors.Is(err, control.ErrServerAccountNotFound) {
		if dbal.IsTooManyConnections(err) {
			w.Header().Set("Retry-After", telemetry.DatabaseBusyRetryAfter)
		}
		telemetry.WriteProblem(w, r, http.StatusServiceUnavailable, "Database Unavailable",
			"the account of this session could not be checked")
		return r, false, true
	}
	if err != nil || stamp != sess.Stamp {
		m.sessions.Revoke(token)
		return r, false, false
	}
	// The cutover does not change the file account's stamp: a session that
	// still holds legacy super-owner authority, one signed in while the
	// cutover was being recorded included, ends here.
	retired, err := legacySessionRetired(r.Context(), m.cutover, sess)
	if err != nil {
		if dbal.IsTooManyConnections(err) {
			w.Header().Set("Retry-After", telemetry.DatabaseBusyRetryAfter)
		}
		writeLegacyCutoverUnavailable(w, r)
		return r, false, true
	}
	if retired {
		m.sessions.Revoke(token)
		return r, false, false
	}

	clientIP, webContainer, userAgent := extractClientSessionMeta(r, m.clientIP)
	m.sessions.TouchMeta(token, clientIP, webContainer, userAgent)

	ctx := auth.WithSession(r.Context(), sess)
	if sess.ServerAccount != "" {
		// The database's own permission rows never apply to a server
		// account's row: its record access is the grant's level.
		ctx = schema.WithServerAccountLevel(ctx, sess.UserID, sess.Grant.Level)
	}
	ctx = auth.WithToken(ctx, token)
	ctx = dbal.WithDriver(ctx, driver)
	// A write that reads what it writes (a field along a path, #206) runs in
	// a transaction on the same solution.
	ctx = withRecordTxOpener(ctx, func(c context.Context) (*dbal.TxDriver, error) {
		return m.dbMgr.OpenWriteTransaction(c, sess.Database)
	})
	// The solutions the session's group is signed in to, for reads through
	// external table occurrences (#107).
	ctx = withPeers(ctx, newGroupPeers(m.sessions, m.dbMgr, sess.Group))
	return r.WithContext(ctx), true, false
}

// serverPathPrefix is where console sessions are accepted (spec 3.1).
const serverPathPrefix = "/api/v1/server"

// isServerPath reports whether a request is for /api/v1/server or below it.
// Both the path chi routes, the escaped one when there is one, and the
// decoded one must be.
func isServerPath(r *http.Request) bool {
	under := func(p string) bool {
		return p == serverPathPrefix || strings.HasPrefix(p, serverPathPrefix+"/")
	}
	return under(r.URL.Path) && (r.URL.RawPath == "" || under(r.URL.RawPath))
}

// attachConsole loads a console session (#200). It is bound to no database:
// the request carries no driver. The account must still be active, hold a
// server role, and be in the state the session was opened with (spec 2.5);
// its roles are read now, never taken from the session.
func (m *AuthMiddleware) attachConsole(w http.ResponseWriter, r *http.Request, token string) (*http.Request, bool, bool) {
	sess, ok := m.sessions.Console(token)
	if !ok {
		return r, false, false
	}
	if m.serverAccounts == nil {
		m.sessions.Revoke(token)
		return r, false, false
	}
	acc, err := m.serverAccounts.GetServerAccount(r.Context(), sess.ServerAccount)
	if err != nil && !errors.Is(err, control.ErrServerAccountNotFound) {
		if dbal.IsTooManyConnections(err) {
			w.Header().Set("Retry-After", telemetry.DatabaseBusyRetryAfter)
		}
		telemetry.WriteProblem(w, r, http.StatusServiceUnavailable, "Accounts Unavailable",
			"the account of this session could not be checked")
		return r, false, true
	}
	if err != nil || !acc.Active || len(acc.Roles) == 0 || acc.SessionStamp() != sess.Stamp {
		m.sessions.Revoke(token)
		return r, false, false
	}
	sess.Username = acc.Name
	sess.Role = ""
	sess.SuperOwner = acc.HasRole(control.RoleAdministerServer)

	clientIP, webContainer, userAgent := extractClientSessionMeta(r, m.clientIP)
	m.sessions.TouchMeta(token, clientIP, webContainer, userAgent)

	ctx := auth.WithSession(r.Context(), sess)
	ctx = auth.WithToken(ctx, token)
	return r.WithContext(ctx), true, false
}

// Authenticate rejects requests without a valid session. On success the
// request context carries the session and the driver of the session's
// database; a request can only ever reach the database it signed in to.
func (m *AuthMiddleware) Authenticate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authed, ok, handled := m.attach(w, r)
		if handled {
			return
		}
		if !ok {
			writeUnauthorized(w, r, "a valid session token is required; sign in via POST /api/v1/auth/login")
			return
		}

		sess, _ := auth.FromContext(authed.Context())
		// A console session is bound to no database, and the routes that
		// accept it never use the request's.
		if requested := requestedDatabase(authed); sess.Kind != auth.KindConsole && requested != "" && !strings.EqualFold(requested, sess.Database) {
			telemetry.WriteProblem(w, r, http.StatusForbidden, "Forbidden",
				"this session is bound to another database; sign in to the requested database first")
			return
		}

		next.ServeHTTP(w, authed)
	})
}

// Optional attaches the session when a valid token is present and lets
// anonymous requests through. Used by the few public endpoints whose response
// is merely enriched for signed-in callers.
func (m *AuthMiddleware) Optional(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authed, _, handled := m.attach(w, r)
		if handled {
			return
		}
		next.ServeHTTP(w, authed)
	})
}

// RequireSession is the deny-by-default guard every protected route group
// installs: without a session and a request-scoped database driver in the
// context (both set by AuthMiddleware.Authenticate) the request is rejected.
func RequireSession(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, ok := auth.FromContext(r.Context()); !ok {
			writeUnauthorized(w, r, "a valid session token is required; sign in via POST /api/v1/auth/login")
			return
		}
		if _, ok := dbal.DriverFromContext(r.Context()); !ok {
			writeUnauthorized(w, r, "the session is not bound to a database")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// RequireServerSession is RequireSession for /api/v1/server, which also
// takes a console session (#200): that one has no database, so no driver.
func RequireServerSession(next http.Handler) http.Handler {
	bound := RequireSession(next)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if sess, ok := auth.FromContext(r.Context()); ok && sess.Kind == auth.KindConsole {
			next.ServeHTTP(w, r)
			return
		}
		bound.ServeHTTP(w, r)
	})
}

// codeDatabaseSessionRequired refuses a console session on a route that
// works on the database a session signed in to.
const codeDatabaseSessionRequired = "database_session_required"

// RequireDatabaseSession refuses a console session (403) on the routes of
// /api/v1/server that work on the session's own database: a console
// session has none. Other sessions pass.
func RequireDatabaseSession(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if sess, ok := auth.FromContext(r.Context()); ok && sess.Kind == auth.KindConsole {
			writeCodedProblem(w, r, http.StatusForbidden, "Database Session Required",
				"this tool works on the database a session signed in to; a console session has none", codeDatabaseSessionRequired)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// RequireRole only lets sessions holding one of the given roles through.
func RequireRole(roles ...string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			sess, ok := auth.FromContext(r.Context())
			if !ok {
				writeUnauthorized(w, r, "a valid session token is required; sign in via POST /api/v1/auth/login")
				return
			}
			for _, role := range roles {
				if sess.Role == role {
					next.ServeHTTP(w, r)
					return
				}
			}
			writeForbidden(w, r, "your role does not allow this operation")
		})
	}
}

// RequireAdmin lets owners and admins through.
func RequireAdmin(next http.Handler) http.Handler {
	return RequireRole(auth.RoleOwner, auth.RoleAdmin)(next)
}

// RequireOwner lets only owners through.
func RequireOwner(next http.Handler) http.Handler {
	return RequireRole(auth.RoleOwner)(next)
}

// RequireSuperOwner lets only super-owners through. Super-ownership is a
// per-account privilege that grants full, server-wide control, independent of
// the database the session signed in to. It is how the super-owner population
// manages itself once bootstrapped; it is not implied by the legacy
// FILE4BASE_ADMIN_DATABASE compatibility path.
func RequireSuperOwner(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !currentSession(r).SuperOwner {
			writeForbidden(w, r, "only a super-owner can perform this operation")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// RequireCapability only lets sessions through whose role holds the given
// capability (see schema.Capabilities). Capabilities are actions the server
// performs, so this is the one place that can refuse them: a restriction
// applied in a client would be no restriction at all, since every client
// speaks to the same REST API.
func RequireCapability(capability string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			sess, ok := auth.FromContext(r.Context())
			if !ok {
				writeUnauthorized(w, r, "a valid session token is required; sign in via POST /api/v1/auth/login")
				return
			}
			allowed, err := sessionAllows(r, sess, capability)
			if err != nil {
				telemetry.WriteInternalError(w, r, err)
				return
			}
			if !allowed {
				writeForbidden(w, r, "your role does not hold the "+capability+" privilege")
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// sessionAllows reports whether a session holds a capability. A
// server-account session holds what its grant gives (export, import) and
// never the privileges of its account's set, which its owner could change.
func sessionAllows(r *http.Request, sess auth.Session, capability string) (bool, error) {
	if sess.ServerAccount == "" {
		return schemaService(r).AccountAllows(r.Context(), sess.UserID, capability)
	}
	return serverGrantAllows(sess.Grant, capability), nil
}

func serverGrantAllows(g auth.ServerGrant, capability string) bool {
	return schema.ServerGrantAllows(g.Export, g.Import, capability)
}

// serverGrantCapabilities lists the capabilities a server-account session
// holds, as a sign-in answers them.
func serverGrantCapabilities(g auth.ServerGrant) []string {
	out := []string{}
	for _, c := range schema.Capabilities() {
		if serverGrantAllows(g, c) {
			out = append(out, c)
		}
	}
	return out
}

// RequireFullAccess refuses a server-account session whose grant is not
// full on the routes that need it whatever their role guard says: the
// database accounts, privilege sets and data sources, and whole-database
// operations, which would bypass table overrides (spec 2.3 and 3.2).
// Database-account sessions pass to the route's own guard.
func RequireFullAccess(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sess, ok := auth.FromContext(r.Context())
		if ok && sess.ServerAccount != "" && sess.Grant.Level != control.LevelFull {
			writeForbidden(w, r, "this needs a full grant on the database")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// requireFullAccessUnlessSelf is RequireFullAccess for the account routes a
// session may use on its own row: a server account's request on its own
// mirror row goes on, so that the handler refuses the row itself (409
// server_account_managed).
func requireFullAccessUnlessSelf(next http.Handler) http.Handler {
	full := RequireFullAccess(next)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if sess, ok := auth.FromContext(r.Context()); ok && sess.ServerAccount != "" && chi.URLParam(r, "id") == sess.UserID {
			next.ServeHTTP(w, r)
			return
		}
		full.ServeHTTP(w, r)
	})
}

func writeForbidden(w http.ResponseWriter, r *http.Request, detail string) {
	telemetry.WriteProblem(w, r, http.StatusForbidden, "Forbidden", detail)
}

// RequireDesignUnlocked rejects design changes on a solution whose design has
// been permanently locked (#53). Record operations, searches, exports and
// account management remain available.
func RequireDesignUnlocked(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		locked, err := schemaService(r).IsDesignLocked(r.Context())
		if err != nil {
			telemetry.WriteInternalError(w, r, err)
			return
		}
		if locked {
			writeForbidden(w, r, "the design of this solution has been permanently locked")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// schemaService returns a schema service bound to the request's database.
// Callers sit behind RequireSession, which guarantees the driver is present.
func schemaService(r *http.Request) *schema.Service {
	driver, _ := dbal.DriverFromContext(r.Context())
	return schema.NewService(driver)
}

// currentSession returns the session of a request that passed RequireSession.
func currentSession(r *http.Request) auth.Session {
	sess, _ := auth.FromContext(r.Context())
	return sess
}
