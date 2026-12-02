package api

import (
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/file4base/file4base-app/server/internal/auth"
	"github.com/file4base/file4base-app/server/internal/clientip"
	"github.com/file4base/file4base-app/server/internal/control"
	"github.com/file4base/file4base-app/server/internal/telemetry"
	"github.com/go-chi/chi/v5"
)

// The console's first run and sign-in (#200; docs/specs/server_access_model.md
// 3.1 "Console sign-in" and 6.2). The setup page and the sign-in are the
// console's only routes that need no session.

// Codes of the setup and console sign-in problems.
const (
	codeAlreadySetUp    = "already_set_up"
	codeInvalidSetup    = "invalid_setup_code"
	codeNoServerRole    = "no_server_role"
	codeNoChangeNeeded  = "password_change_not_required"
	maxSetupRequestSize = 1 << 12
)

// consoleAuth is what the setup page and the console sign-in need.
type consoleAuth struct {
	// code is the setup code, with its own throttle (setupCode.limit).
	code     *setupCode
	throttle *auth.LoginThrottle
	clientIP *clientip.Resolver
}

// configureConsole sets the setup code, and the sign-in throttle the
// console shares with the other sign-in paths.
func (h *ServerAdminHandler) configureConsole(code *setupCode, throttle *auth.LoginThrottle, resolver *clientip.Resolver) {
	h.console = consoleAuth{code: code, throttle: throttle, clientIP: resolver}
}

func (h *ServerAdminHandler) registerConsolePublicRoutes(r chi.Router) {
	r.Get("/api/v1/server/setup", h.GetSetup)
	r.Post("/api/v1/server/setup", h.PostSetup)
	r.Post("/api/v1/server/auth/login", h.ConsoleLogin)
	r.Post("/api/v1/server/auth/change-password", h.ConsoleChangePassword)
}

// setUp reports whether the server is set up: the control store was read
// and holds an active administer_server account. A store that cannot be read
// is an error, never "not set up" (spec 6.2).
func (h *ServerAdminHandler) setUp(r *http.Request) (bool, error) {
	if h.controlStore == nil {
		return false, errors.New("no control store")
	}
	n, err := h.controlStore.CountActiveAdministrators(r.Context())
	return n > 0, err
}

// GetSetup answers whether the server is set up.
func (h *ServerAdminHandler) GetSetup(w http.ResponseWriter, r *http.Request) {
	done, err := h.setUp(r)
	if err != nil {
		writeServerAccountsUnavailable(w, r)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]bool{"set_up": done})
}

type setupRequest struct {
	SetupCode string `json:"setup_code"`
	Name      string `json:"name"`
	Password  string `json:"password"`
}

// PostSetup creates the first administer_server account, with the setup
// code, while the server has none. Checking and creating are one
// control-store transaction, so of two submissions only one succeeds.
func (h *ServerAdminHandler) PostSetup(w http.ResponseWriter, r *http.Request) {
	var req setupRequest
	if !decodeStrict(w, r, maxSetupRequestSize, &req) {
		return
	}
	done, err := h.setUp(r)
	if err != nil {
		writeServerAccountsUnavailable(w, r)
		return
	}
	if done {
		writeAlreadySetUp(w, r)
		return
	}

	ip, _, _ := extractClientSessionMeta(r, h.console.clientIP)
	switch result, retryAfter := h.console.code.check(r, req.SetupCode); result {
	case setupCodeLockedOut:
		writeLockedOut(w, r, retryAfter)
		return
	case setupCodeWrong:
		h.auditSetup("anonymous", "refused", map[string]any{"error": codeInvalidSetup, "client_ip": ip})
		if retryAfter > 0 { // this wrong code locked the client out
			writeLockedOut(w, r, retryAfter)
			return
		}
		writeCodedProblem(w, r, http.StatusForbidden, "Invalid Setup Code",
			"the setup code is not valid; it is printed in the server log (docker logs file4base-api 2>&1 | grep 'setup code')",
			codeInvalidSetup)
		return
	}

	acc, err := h.controlStore.CreateFirstAdministrator(r.Context(), req.Name, req.Password)
	switch {
	case errors.Is(err, control.ErrAlreadySetUp):
		writeAlreadySetUp(w, r)
		return
	case err != nil:
		writeServerAccountError(w, r, err)
		return
	}
	h.auditSetup(acc.Name, "success", map[string]any{"after": h.snapshot(r, acc.ID), "client_ip": ip})
	log.Printf("Setup: the first administrator %q was created; the setup page is closed", acc.Name)
	writeAccount(w, http.StatusCreated, accountWithWarnings{ServerAccount: acc})
}

func writeAlreadySetUp(w http.ResponseWriter, r *http.Request) {
	writeCodedProblem(w, r, http.StatusConflict, "Already Set Up",
		"this server is already set up: sign in to the console with a server account", codeAlreadySetUp)
}

// auditSetup records a setup attempt as a server_access event.
func (h *ServerAdminHandler) auditSetup(actor, outcome string, details map[string]any) {
	text, _ := json.Marshal(details)
	target := actor
	if outcome != "success" {
		target = "first administrator"
	}
	h.recordAudit("server_access", "Set Up Server", actor, "", target, outcome, string(text))
}

type consoleLoginRequest struct {
	Name     string `json:"name"`
	Password string `json:"password"`
}

// consoleAccount is the account a console session belongs to.
type consoleAccount struct {
	ID    string   `json:"id"`
	Name  string   `json:"name"`
	Roles []string `json:"roles"`
}

// ConsoleLogin signs a server account in to the console (spec 3.1, "Console
// sign-in"): with at least one server role, without a database and without
// any grant. It shares the throttle of the server-account sign-in, and a
// control store that cannot be read refuses it (503).
func (h *ServerAdminHandler) ConsoleLogin(w http.ResponseWriter, r *http.Request) {
	var req consoleLoginRequest
	if !decodeStrict(w, r, maxSetupRequestSize, &req) {
		return
	}
	if h.controlStore == nil {
		writeServerAccountsUnavailable(w, r)
		return
	}
	throttleKey := serverAccountThrottleKey(req.Name, r, h.console.clientIP)
	if ok, retryAfter := h.console.throttle.Allow(throttleKey); !ok {
		writeLockedOut(w, r, retryAfter)
		return
	}
	fail := func() { h.failConsoleSignIn(w, r, throttleKey) }
	if strings.TrimSpace(req.Password) == "" {
		fail()
		return
	}
	acc, err := h.controlStore.AuthenticateServerAccount(r.Context(), req.Name, req.Password)
	if errors.Is(err, control.ErrInvalidCredentials) {
		fail()
		return
	}
	if err != nil {
		writeServerAccountsUnavailable(w, r)
		return
	}
	h.console.throttle.Succeed(throttleKey)
	// The password was right: its holder is told to change it first, with
	// or without a server role, as the change is made from the console.
	if acc.MustChangePassword {
		h.recordAudit("server_access", "Console Sign-In", acc.Name, "", acc.Name, "refused",
			`{"error":"`+codePasswordChangeRequired+`"}`)
		writePasswordChangeRequired(w, r)
		return
	}
	// The password was right: that the account has no server role is told
	// to its holder only, as access_path_denied is at the client sign-in.
	if len(acc.Roles) == 0 {
		writeCodedProblem(w, r, http.StatusForbidden, "No Server Role",
			"this server account holds no server role, so it cannot use the console", codeNoServerRole)
		return
	}

	// The stamp of the state the password was checked against: a change in
	// between ends the session on its first request.
	token, sess, err := h.sessions.CreateConsole(acc.ID, acc.Name, acc.SessionStamp())
	if err != nil {
		telemetry.WriteInternalError(w, r, errors.New("failed creating session"))
		return
	}
	clientIP, webContainer, userAgent := extractClientSessionMeta(r, h.console.clientIP)
	h.sessions.TouchMeta(token, clientIP, webContainer, userAgent)
	h.recordAudit("server_access", "Console Sign-In", acc.Name, "", acc.Name, "success", "")

	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{
		"token":      token,
		"token_type": "Bearer",
		"kind":       auth.KindConsole.String(),
		"account":    consoleAccount{ID: acc.ID, Name: acc.Name, Roles: acc.Roles},
		"expires_at": sess.ExpiresAt.UTC().Format(time.RFC3339),
	})
}

type consoleChangePasswordRequest struct {
	Name        string `json:"name"`
	Password    string `json:"password"`
	NewPassword string `json:"new_password"`
}

// ConsoleChangePassword lets the holder of an account whose password must be
// changed choose a new one, with the current password and no session, as a
// sign-in refused with password_change_required cannot open one. It shares
// the sign-in throttle, answers a wrong password as the sign-in does, and
// 503 when the control store cannot be read. Success is 204: the account's
// revision rose, so the console signs in again with the new password.
func (h *ServerAdminHandler) ConsoleChangePassword(w http.ResponseWriter, r *http.Request) {
	var req consoleChangePasswordRequest
	if !decodeStrict(w, r, maxSetupRequestSize, &req) {
		return
	}
	if h.controlStore == nil {
		writeServerAccountsUnavailable(w, r)
		return
	}
	throttleKey := serverAccountThrottleKey(req.Name, r, h.console.clientIP)
	if ok, retryAfter := h.console.throttle.Allow(throttleKey); !ok {
		writeLockedOut(w, r, retryAfter)
		return
	}
	if strings.TrimSpace(req.Password) == "" {
		h.failConsoleSignIn(w, r, throttleKey)
		return
	}
	acc, err := h.controlStore.ChangeServerAccountPassword(r.Context(), req.Name, req.Password, req.NewPassword)
	switch {
	case errors.Is(err, control.ErrInvalidCredentials):
		h.failConsoleSignIn(w, r, throttleKey)
		return
	case errors.Is(err, control.ErrInvalidServerAccount):
		// The new password is checked before the current one, so this tells
		// nothing about the account, except "must differ", which follows a
		// right password.
		telemetry.WriteValidationProblem(w, r, err.Error(),
			[]telemetry.InvalidParam{{Name: "new_password", Reason: strings.TrimPrefix(err.Error(), control.ErrInvalidServerAccount.Error()+": ")}})
		return
	case errors.Is(err, control.ErrPasswordChangeNotRequired):
		h.console.throttle.Succeed(throttleKey)
		writeCodedProblem(w, r, http.StatusConflict, "No Password Change Required",
			"this server account's password is not set to be changed; an administrator changes it from the console", codeNoChangeNeeded)
		return
	case errors.Is(err, control.ErrRevisionMismatch), errors.Is(err, control.ErrServerAccountNotFound):
		// The account changed, or was deleted, after its password was checked.
		writeCodedProblem(w, r, http.StatusConflict, "Account Changed",
			"the server account changed while its password was being changed; sign in again", "revision_mismatch")
		return
	case err != nil:
		writeServerAccountsUnavailable(w, r)
		return
	}
	h.console.throttle.Succeed(throttleKey)
	h.recordAudit("server_access", "Change Own Password", acc.Name, "", acc.Name, "success", `{"changed":"password"}`)
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusNoContent)
}

// failConsoleSignIn counts a wrong password against the sign-in throttle and
// answers it, or the lockout it caused.
func (h *ServerAdminHandler) failConsoleSignIn(w http.ResponseWriter, r *http.Request, throttleKey string) {
	if locked, retryAfter := h.console.throttle.Fail(throttleKey); locked {
		writeLockedOut(w, r, retryAfter)
		return
	}
	telemetry.WriteProblem(w, r, http.StatusUnauthorized, "Authentication Failed", control.ErrInvalidCredentials.Error())
}

// ConsoleLogout ends the caller's session.
func (h *ServerAdminHandler) ConsoleLogout(w http.ResponseWriter, r *http.Request) {
	h.sessions.Revoke(auth.TokenFromContext(r.Context()))
	w.WriteHeader(http.StatusNoContent)
}

// ConsoleSession answers who the caller is: the session's kind, and for a
// server account its id, name and roles as the control store holds them now.
func (h *ServerAdminHandler) ConsoleSession(w http.ResponseWriter, r *http.Request) {
	sess := currentSession(r)
	resp := map[string]any{
		"kind":              sess.Kind.String(),
		"username":          sess.Username,
		"administer_server": sess.SuperOwner,
		"expires_at":        sess.ExpiresAt.UTC().Format(time.RFC3339),
	}
	if sess.Database != "" {
		resp["database"] = sess.Database
	}
	if sess.ServerAccount != "" {
		acc, err := h.controlStore.GetServerAccount(r.Context(), sess.ServerAccount)
		if err != nil {
			writeServerAccountError(w, r, err)
			return
		}
		resp["account"] = consoleAccount{ID: acc.ID, Name: acc.Name, Roles: acc.Roles}
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, resp)
}

// keepOwnConsoleSession keeps the console session a change was made from,
// when the change was to its own account: an administrator who gives
// themselves a grant, or changes their own password, stays signed in to the
// console. Every other session of the account ends, as the change raised
// its revision (spec 2.5). The session is restamped only if the account
// changed exactly once since its stamp, by this request, and can still use
// the console.
func (h *ServerAdminHandler) keepOwnConsoleSession(r *http.Request, accountID string) {
	sess := currentSession(r)
	if sess.Kind != auth.KindConsole || sess.ServerAccount != accountID {
		return
	}
	acc, err := h.controlStore.GetServerAccount(r.Context(), accountID)
	// A password set to be changed signs its holder out here too.
	if err != nil || !acc.Active || len(acc.Roles) == 0 || acc.MustChangePassword {
		return
	}
	before := *acc
	before.Revision--
	if before.SessionStamp() != sess.Stamp {
		return
	}
	h.sessions.Restamp(auth.TokenFromContext(r.Context()), acc.SessionStamp())
}
