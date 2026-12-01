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

// setupThrottleFactor is how many more failed setup codes the whole server
// takes than one client address before it locks the setup page.
const setupThrottleFactor = 5

// setupThrottleAllKey is the setup throttle's key for every client at once.
const setupThrottleAllKey = "*"

// Codes of the setup and console sign-in problems.
const (
	codeAlreadySetUp    = "already_set_up"
	codeInvalidSetup    = "invalid_setup_code"
	codeNoServerRole    = "no_server_role"
	maxSetupRequestSize = 1 << 12
)

// consoleAuth is what the setup page and the console sign-in need.
type consoleAuth struct {
	code     *setupCode
	throttle *auth.LoginThrottle
	// setupByClient and setupAll count failed setup codes per client
	// address and for the whole server. They are apart from the sign-in
	// throttle, with its limits (spec 6.2: "counts failed codes like
	// sign-in does").
	setupByClient *auth.LoginThrottle
	setupAll      *auth.LoginThrottle
	clientIP      *clientip.Resolver
}

// configureConsole sets the setup code, and the sign-in throttle the
// console shares with the other sign-in paths.
func (h *ServerAdminHandler) configureConsole(code *setupCode, throttle *auth.LoginThrottle, resolver *clientip.Resolver) {
	h.console = consoleAuth{
		code:          code,
		throttle:      throttle,
		setupByClient: throttle.Like(1),
		setupAll:      throttle.Like(setupThrottleFactor),
		clientIP:      resolver,
	}
}

func (h *ServerAdminHandler) registerConsolePublicRoutes(r chi.Router) {
	r.Get("/api/v1/server/setup", h.GetSetup)
	r.Post("/api/v1/server/setup", h.PostSetup)
	r.Post("/api/v1/server/auth/login", h.ConsoleLogin)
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
	for _, t := range []struct {
		throttle *auth.LoginThrottle
		key      string
	}{{h.console.setupByClient, ip}, {h.console.setupAll, setupThrottleAllKey}} {
		if ok, retryAfter := t.throttle.Allow(t.key); !ok {
			writeLockedOut(w, r, retryAfter)
			return
		}
	}
	if !h.console.code.matches(req.SetupCode) {
		h.console.code.failed()
		h.auditSetup("anonymous", "refused", map[string]any{"error": codeInvalidSetup, "client_ip": ip})
		lockedClient, retryClient := h.console.setupByClient.Fail(ip)
		lockedAll, retryAll := h.console.setupAll.Fail(setupThrottleAllKey)
		if lockedClient || lockedAll {
			writeLockedOut(w, r, max(retryClient, retryAll))
			return
		}
		writeCodedProblem(w, r, http.StatusForbidden, "Invalid Setup Code",
			"the setup code is not valid; it is printed in the server log (docker logs file4base-api 2>&1 | grep 'setup code')",
			codeInvalidSetup)
		return
	}
	h.console.setupByClient.Succeed(ip)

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
	fail := func() {
		if locked, retryAfter := h.console.throttle.Fail(throttleKey); locked {
			writeLockedOut(w, r, retryAfter)
			return
		}
		telemetry.WriteProblem(w, r, http.StatusUnauthorized, "Authentication Failed", control.ErrInvalidCredentials.Error())
	}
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
	if err != nil || !acc.Active || len(acc.Roles) == 0 {
		return
	}
	before := *acc
	before.Revision--
	if before.SessionStamp() != sess.Stamp {
		return
	}
	h.sessions.Restamp(auth.TokenFromContext(r.Context()), acc.SessionStamp())
}
