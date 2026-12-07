package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/file4base/file4base-app/server/internal/auth"
	"github.com/file4base/file4base-app/server/internal/control"
	"github.com/file4base/file4base-app/server/internal/dbal"
	"github.com/file4base/file4base-app/server/internal/schema"
	"github.com/file4base/file4base-app/server/internal/telemetry"
)

// takesServerAccountPath reports whether a sign-in to database goes through
// the server accounts: only when a server account of the name reaches it,
// on any engine. Anywhere else the name is a database
// account name like any other, so a server account bob scoped to one
// database does not lock out the database account bob of another. A name
// with "@" is a directory account and never one of these. A failed read of
// the control store is an error, never "not a server account": the caller
// refuses the sign-in rather than check the name against the database's own
// accounts.
func (h *SecurityHandler) takesServerAccountPath(ctx context.Context, username, database string) (bool, error) {
	return takesServerAccountPath(ctx, h.controlStore, username, database)
}

func takesServerAccountPath(ctx context.Context, store *control.Store, username, database string) (bool, error) {
	if store == nil || strings.Contains(username, "@") {
		return false, nil
	}
	return store.ServerAccountReaches(ctx, username, database)
}

// codeAccessPathDenied is a sign-in with the right password through a path
// the account's grant does not open (spec 3.1, step 4).
const codeAccessPathDenied = "access_path_denied"

// codePasswordChangeRequired is a sign-in with the right password of an
// account whose password an administrator or the host set to be changed:
// no session opens until its holder changes it in the console.
const codePasswordChangeRequired = "password_change_required"

// writePasswordChangeRequired refuses a sign-in until the password is changed.
func writePasswordChangeRequired(w http.ResponseWriter, r *http.Request) {
	writeCodedProblem(w, r, http.StatusForbidden, "Password Change Required",
		"this server account's password must be changed before signing in; change it in the server console (/admin/)",
		codePasswordChangeRequired)
}

var (
	// errServerAccountsUnavailable is a sign-in refused because the control
	// store could not be read.
	errServerAccountsUnavailable = errors.New("the server accounts could not be read; try again later")
	// errServerAccountCannotLink is a linked sign-in with the name of a
	// server account that reaches the solution.
	errServerAccountCannotLink = errors.New("a server account of that name signs in to this database, and server accounts cannot link yet")
)

// writeServerAccountsUnavailable refuses a sign-in whose name could not be
// looked up in the control store.
func writeServerAccountsUnavailable(w http.ResponseWriter, r *http.Request) {
	telemetry.WriteProblem(w, r, http.StatusServiceUnavailable, "Accounts Unavailable",
		errServerAccountsUnavailable.Error())
}

// signInServerAccount signs a server account in to one database. The account
// is checked against the server, then a row standing for it is kept in the
// database, and the session is opened on that row. Every failure a caller
// could use to learn about other databases or accounts answers the same way
// as a wrong password.
func (h *SecurityHandler) signInServerAccount(w http.ResponseWriter, r *http.Request, dbName string, driver dbal.DatabaseDriver, svc *schema.Service, throttleKey, username, password string) {
	ctx := r.Context()

	// A refusal reads as the database's own sign-in does, so that it does
	// not tell which names are server accounts reaching the database.
	if strings.TrimSpace(password) == "" {
		if locked, retryAfter := h.throttle.Fail(throttleKey); locked {
			writeLockedOut(w, r, retryAfter)
			return
		}
		telemetry.WriteProblem(w, r, http.StatusUnauthorized, "Authentication Failed", schema.ErrPasswordRequired.Error())
		return
	}
	acc, err := h.controlStore.AuthenticateServerAccount(ctx, username, password)
	if err != nil && !errors.Is(err, control.ErrInvalidCredentials) {
		writeServerAccountsUnavailable(w, r)
		return
	}
	var access control.Access
	if err == nil {
		access, _, err = h.controlStore.EffectiveAccess(ctx, acc.ID, dbName)
		if err != nil && !errors.Is(err, control.ErrServerAccountNotFound) {
			writeServerAccountsUnavailable(w, r)
			return
		}
	}
	// No access there (a grant removed since the lookup) reads as a wrong
	// password: it tells nothing of the account's other databases.
	if err != nil || control.LevelRank(access.Level) == 0 {
		if locked, retryAfter := h.throttle.Fail(throttleKey); locked {
			writeLockedOut(w, r, retryAfter)
			return
		}
		telemetry.WriteProblem(w, r, http.StatusUnauthorized, "Authentication Failed", schema.ErrInvalidCredentials.Error())
		return
	}
	// The password was right: the access path is revealed to its holder only.
	if !access.Paths.Client {
		h.throttle.Succeed(throttleKey)
		writeCodedProblem(w, r, http.StatusForbidden, "Access Path Denied",
			"this server account's grant on the database does not include the File4Base client", codeAccessPathDenied)
		return
	}

	h.throttle.Succeed(throttleKey)
	// Told to the holder of the password only, after the path, as the
	// change is made in the console rather than here.
	if acc.MustChangePassword {
		writePasswordChangeRequired(w, r)
		return
	}
	h.syncProjectSecurity(ctx, dbName, svc)
	access = capAdminDatabase(access, dbName, h.adminDatabase, acc.HasRole(control.RoleAdministerServer))

	userID, err := svc.EnsureServerAccountMirror(ctx, acc.ID, acc.Name)
	if errors.Is(err, schema.ErrServerAccountNameTaken) {
		writeCodedProblem(w, r, http.StatusConflict, "Name Already Used",
			"this database already has a database account named '"+acc.Name+"'; rename one of them to sign in with the server account",
			codeNameCollision)
		return
	}
	if err != nil {
		telemetry.WriteInternalError(w, r, errors.New("failed preparing the server account in this database"))
		return
	}

	// The stamp of the state the password was checked against, not a later
	// read: a change in between ends the session on its first request.
	role := sessionRoleForGrant(access)
	administer := acc.HasRole(control.RoleAdministerServer)
	token, sess, err := h.sessions.CreateForServerAccount(userID, acc.Name, role, dbName, acc.SessionStamp(), administer, acc.ID)
	if err != nil {
		telemetry.WriteInternalError(w, r, errors.New("failed creating session"))
		return
	}
	clientIP, webContainer, userAgent := extractClientSessionMeta(r, h.clientIP)
	h.sessions.TouchMeta(token, clientIP, webContainer, userAgent)

	grant := auth.ServerGrant{Level: access.Level, Client: access.Paths.Client,
		Export: access.Export, Import: access.Import, Design: access.Design}
	resp := map[string]interface{}{
		"status":   "ok",
		"database": dbName,
		"user": map[string]interface{}{
			"id":             userID,
			"username":       acc.Name,
			"role":           role,
			"super_owner":    administer,
			"server_account": true,
		},
		"token":        token,
		"token_type":   "Bearer",
		"capabilities": serverGrantCapabilities(grant),
		"access":       access,
		"expires_at":   sess.ExpiresAt.UTC().Format(time.RFC3339),
	}
	h.addSignInProjectFields(ctx, dbName, resp)

	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(resp)
}

// addSignInProjectFields adds the solution's name, file options and page setup to a sign-in answer.
func (h *SecurityHandler) addSignInProjectFields(ctx context.Context, dbName string, resp map[string]interface{}) {
	if h.controlStore == nil {
		return
	}
	proj, err := h.controlStore.GetProject(ctx, dbName)
	if err != nil || proj == nil {
		return
	}
	if proj.Name != "" {
		resp["solution_name"] = proj.Name
	}
	if len(proj.FileOptions) > 0 {
		resp["file_options"] = proj.FileOptions
	}
	if len(proj.PageSetup) > 0 {
		resp["page_setup"] = proj.PageSetup
	}
}
