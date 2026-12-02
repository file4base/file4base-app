package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/file4base/file4base-app/server/internal/control"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// changeOwnPassword calls the console's password change, which needs no
// session.
func (h *consoleHarness) changeOwnPassword(name, current, next string) (int, codedReply) {
	h.t.Helper()
	var p codedReply
	rec := h.do(http.MethodPost, "/api/v1/server/auth/change-password", "",
		map[string]string{"name": name, "password": current, "new_password": next}, nil)
	_ = json.Unmarshal(rec.Body.Bytes(), &p)
	return rec.Code, p
}

// An administrator sets a password to be changed: no console session opens
// with it, its holder changes it with the current one, then signs in.
func TestConsolePasswordChange_RequiredAtNextSignIn(t *testing.T) {
	h := newConsoleHarness(t, nil)
	admin := h.firstAdmin("c.dupont", "admin-pass-1")
	var acc serverAccountView
	rec := h.do(http.MethodPost, "/api/v1/server/accounts", admin, map[string]any{
		"name": "s.bernard", "password": "first-pass-1", "roles": []string{"administer_server"},
	}, &acc)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	sessionBefore := h.consoleToken("s.bernard", "first-pass-1")

	var reset struct {
		MustChangePassword bool  `json:"must_change_password"`
		Revision           int64 `json:"revision"`
	}
	rec = h.do(http.MethodPut, "/api/v1/server/accounts/"+acc.ID+"/password", admin,
		map[string]any{"password": "temporary-pass-1", "must_change_password": true}, &reset)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.True(t, reset.MustChangePassword)
	rec = h.do(http.MethodGet, "/api/v1/server/auth/session", sessionBefore, nil, nil)
	assert.Equal(t, http.StatusUnauthorized, rec.Code, "the reset ends the account's sessions")

	// The right password is told to change; a wrong one is a wrong password.
	code, res := h.consoleLogin("s.bernard", "temporary-pass-1")
	assert.Equal(t, http.StatusForbidden, code)
	assert.Equal(t, "password_change_required", res.Code)
	assert.Empty(t, res.Token)
	code, res = h.consoleLogin("s.bernard", "wrong-pass-1")
	assert.Equal(t, http.StatusUnauthorized, code)
	assert.Empty(t, res.Code)

	code, p := h.changeOwnPassword("s.bernard", "wrong-pass-1", "second-pass-1")
	assert.Equal(t, http.StatusUnauthorized, code)
	assert.Empty(t, p.Code)
	code, _ = h.changeOwnPassword("s.bernard", "temporary-pass-1", "temporary-pass-1")
	assert.Equal(t, http.StatusUnprocessableEntity, code, "the new password must differ")
	code, _ = h.changeOwnPassword("s.bernard", "temporary-pass-1", strings.Repeat("x", 80))
	assert.Equal(t, http.StatusUnprocessableEntity, code)

	code, p = h.changeOwnPassword("S.Bernard", "temporary-pass-1", "second-pass-1")
	require.Equal(t, http.StatusNoContent, code, "%+v", p)
	code, _ = h.consoleLogin("s.bernard", "temporary-pass-1")
	assert.Equal(t, http.StatusUnauthorized, code)
	h.consoleToken("s.bernard", "second-pass-1")

	// With nothing required, the holder changes it again.
	code, p = h.changeOwnPassword("s.bernard", "second-pass-1", "third-pass-1")
	require.Equal(t, http.StatusNoContent, code, "%+v", p)
	h.consoleToken("s.bernard", "third-pass-1")

	// Without must_change_password, a reset is as before.
	rec = h.do(http.MethodPut, "/api/v1/server/accounts/"+acc.ID+"/password", admin,
		map[string]any{"password": "fourth-pass-1"}, &reset)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.False(t, reset.MustChangePassword)
	h.consoleToken("s.bernard", "fourth-pass-1")
}

// An administrator who sets their own password to be changed is signed out
// of the console too, instead of keeping the session the change came from.
func TestConsolePasswordChange_OwnAccountIsSignedOut(t *testing.T) {
	h := newConsoleHarness(t, nil)
	admin := h.firstAdmin("c.dupont", "admin-pass-1")
	id := h.accountID("c.dupont")
	rec := h.do(http.MethodPut, "/api/v1/server/accounts/"+id+"/password", admin,
		map[string]any{"password": "temporary-pass-1", "must_change_password": true}, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	rec = h.do(http.MethodGet, "/api/v1/server/auth/session", admin, nil, nil)
	assert.Equal(t, http.StatusUnauthorized, rec.Code)
}

// The change shares the sign-in's throttle and its 503.
func TestConsolePasswordChange_ThrottledAndFailsClosed(t *testing.T) {
	h := newConsoleHarness(t, nil)
	h.firstAdmin("c.dupont", "admin-pass-1")
	for i := 0; i < 10; i++ {
		h.changeOwnPassword("c.dupont", "wrong-pass-1", "second-pass-1")
	}
	code, _ := h.changeOwnPassword("c.dupont", "admin-pass-1", "second-pass-1")
	assert.Equal(t, http.StatusTooManyRequests, code, "locked out, even with the right password")
	code, _ = h.consoleLogin("c.dupont", "admin-pass-1")
	assert.Equal(t, http.StatusTooManyRequests, code, "one throttle for both")

	closed := newConsoleHarness(t, nil)
	require.NoError(t, closed.store.Close())
	code, _ = closed.changeOwnPassword("c.dupont", "admin-pass-1", "second-pass-1")
	assert.Equal(t, http.StatusServiceUnavailable, code)
}

// A recovery from the host is in the server's audit trail, as the host
// command wrote it in the control store (#254), and clearing the trail keeps
// it.
func TestAuditLogs_ListHostRecoveryAndKeepItOnClear(t *testing.T) {
	h := newConsoleHarness(t, nil)
	admin := h.firstAdmin("c.dupont", "admin-pass-1")
	_, err := h.store.RecoverServerAccount(context.Background(), "c.dupont", control.ServerAccountRecovery{
		Enable: true, HostDetails: []string{"open sessions ended", "enabled"}})
	require.NoError(t, err)
	// The recovery raised the revision, so the console signs in again.
	admin = h.consoleToken("c.dupont", "admin-pass-1")

	type trail struct {
		Events []struct {
			Category, Action, Actor, Target, Details string
		} `json:"events"`
	}
	hostEvents := func() (n int, details string) {
		t.Helper()
		var got trail
		rec := h.do(http.MethodGet, "/api/v1/server/audit-logs", admin, nil, &got)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		for _, ev := range got.Events {
			if ev.Actor == "host" {
				n++
				details = ev.Details
				assert.Equal(t, "server_access", ev.Category)
				assert.Equal(t, "Host reset-password", ev.Action)
				assert.Equal(t, "c.dupont", ev.Target)
			}
		}
		return n, details
	}
	n, details := hostEvents()
	require.Equal(t, 1, n)
	assert.Contains(t, details, "enabled")

	rec := h.do(http.MethodDelete, "/api/v1/server/audit-logs", admin, nil, nil)
	require.Equal(t, http.StatusNoContent, rec.Code, rec.Body.String())
	n, _ = hostEvents()
	assert.Equal(t, 1, n, "clearing the trail keeps the host's recoveries")
}
