package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/file4base/file4base-app/server/internal/control"
	"github.com/file4base/file4base-app/server/internal/dbal"
	"github.com/file4base/file4base-app/server/internal/schema"
	"github.com/file4base/file4base-app/server/internal/telemetry"
)

// takesServerAccountPath reports whether a sign-in to database goes through
// the server accounts: only when a server account of the name reaches it, on
// an engine server accounts sign in to. Anywhere else the name is a database
// account name like any other, so a server account bob scoped to one
// database does not lock out the database account bob of another. A name
// with "@" is a directory account and never one of these. A failed read of
// the control store is an error, never "not a server account": the caller
// refuses the sign-in rather than check the name against the database's own
// accounts.
func (h *SecurityHandler) takesServerAccountPath(ctx context.Context, username, database string, driver dbal.DatabaseDriver) (bool, error) {
	return takesServerAccountPath(ctx, h.controlStore, username, database, driver)
}

func takesServerAccountPath(ctx context.Context, store *control.Store, username, database string, driver dbal.DatabaseDriver) (bool, error) {
	if store == nil || strings.Contains(username, "@") {
		return false, nil
	}
	if driver.Dialect().Engine() != dbal.EnginePostgres {
		return false, nil
	}
	return store.ServerAccountReaches(ctx, username, database)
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

// serverAccountReaches reports whether a server account may sign in to a
// database. Names are compared exactly, as the control store compares them
// when it checks the session: two databases may differ in case only.
func serverAccountReaches(acc *control.ServerAccount, database string) bool {
	if acc.AllDatabases {
		return true
	}
	for _, db := range acc.Databases {
		if db == database {
			return true
		}
	}
	return false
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
		telemetry.WriteInternalError(w, r, errors.New("failed checking the server account"))
		return
	}
	if err != nil || !serverAccountReaches(acc, dbName) {
		if locked, retryAfter := h.throttle.Fail(throttleKey); locked {
			writeLockedOut(w, r, retryAfter)
			return
		}
		telemetry.WriteProblem(w, r, http.StatusUnauthorized, "Authentication Failed", schema.ErrInvalidCredentials.Error())
		return
	}

	if driver.Dialect().Engine() != dbal.EnginePostgres {
		telemetry.WriteProblem(w, r, http.StatusUnprocessableEntity, "Validation Failed",
			"server accounts sign in to PostgreSQL databases only")
		return
	}

	h.throttle.Succeed(throttleKey)
	h.syncProjectSecurity(ctx, dbName, svc)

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
	token, sess, err := h.sessions.CreateForServerAccount(userID, acc.Name, acc.Role, dbName, acc.SessionStamp(), acc.SuperOwner, acc.ID)
	if err != nil {
		telemetry.WriteInternalError(w, r, errors.New("failed creating session"))
		return
	}
	clientIP, webContainer, userAgent := extractClientSessionMeta(r, h.clientIP)
	h.sessions.TouchMeta(token, clientIP, webContainer, userAgent)

	capabilities, err := svc.CapabilitiesOf(ctx, acc.Role)
	if err != nil {
		telemetry.WriteInternalError(w, r, errors.New("failed reading role privileges"))
		return
	}

	resp := map[string]interface{}{
		"status":   "ok",
		"database": dbName,
		"user": map[string]interface{}{
			"id":             userID,
			"username":       acc.Name,
			"role":           acc.Role,
			"super_owner":    acc.SuperOwner,
			"server_account": true,
		},
		"token":        token,
		"token_type":   "Bearer",
		"capabilities": capabilities,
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
