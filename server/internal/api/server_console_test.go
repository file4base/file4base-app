package api_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/file4base/file4base-app/server/internal/api"
	"github.com/file4base/file4base-app/server/internal/auth"
	"github.com/file4base/file4base-app/server/internal/control"
	"github.com/file4base/file4base-app/server/internal/dbal"
	"github.com/file4base/file4base-app/server/internal/testdb"
)

// consoleHarness is a server whose control store the test holds. The
// console's setup, sign-in and account routes never open a solution
// database, so it needs no database engine: the manager is never pinged.
type consoleHarness struct {
	*apiHarness
	store *control.Store
}

func newConsoleHarness(t *testing.T, tune func(*api.Options)) *consoleHarness {
	t.Helper()
	store, err := control.NewStore(filepath.Join(t.TempDir(), "control.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = store.Close() })
	mgr, err := dbal.NewMultiDatabaseManager(testdb.Engine(), testdb.AdminDSN())
	require.NoError(t, err)
	t.Cleanup(func() { _ = mgr.Close() })
	opts := api.Options{
		ControlStore: store, SetupCode: testSetupCode,
		BackupsDir: t.TempDir(), TLSDir: filepath.Join(t.TempDir(), "tls"),
	}
	if tune != nil {
		tune(&opts)
	}
	sessions := auth.NewStore(time.Hour)
	handler := api.Mount(chi.NewRouter(), mgr, sessions, opts)
	return &consoleHarness{apiHarness: &apiHarness{t: t, router: handler, mgr: mgr, sessions: sessions}, store: store}
}

// doFrom is do from another client address.
func (h *apiHarness) doFrom(ip, method, target, token string, body interface{}) *httptest.ResponseRecorder {
	h.t.Helper()
	raw, err := json.Marshal(body)
	require.NoError(h.t, err)
	req := httptest.NewRequest(method, target, bytes.NewReader(raw))
	req.RemoteAddr = ip + ":40000"
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	h.router.ServeHTTP(rec, req)
	return rec
}

type codedReply struct {
	Status int    `json:"status"`
	Code   string `json:"code"`
	Detail string `json:"detail"`
}

func (h *apiHarness) setUpStatus() (int, bool) {
	h.t.Helper()
	var res struct {
		SetUp bool `json:"set_up"`
	}
	rec := h.do(http.MethodGet, "/api/v1/server/setup", "", nil, &res)
	return rec.Code, res.SetUp
}

func (h *apiHarness) setup(code, name, password string) (*httptest.ResponseRecorder, codedReply) {
	h.t.Helper()
	var p codedReply
	rec := h.do(http.MethodPost, "/api/v1/server/setup", "",
		map[string]string{"setup_code": code, "name": name, "password": password}, nil)
	_ = json.Unmarshal(rec.Body.Bytes(), &p)
	return rec, p
}

type consoleLoginReply struct {
	Token   string `json:"token"`
	Kind    string `json:"kind"`
	Account struct {
		ID    string   `json:"id"`
		Name  string   `json:"name"`
		Roles []string `json:"roles"`
	} `json:"account"`
	codedReply
}

func (h *apiHarness) consoleLogin(name, password string) (int, consoleLoginReply) {
	h.t.Helper()
	var res consoleLoginReply
	rec := h.do(http.MethodPost, "/api/v1/server/auth/login", "", map[string]string{"name": name, "password": password}, nil)
	_ = json.Unmarshal(rec.Body.Bytes(), &res)
	return rec.Code, res
}

// consoleToken signs in to the console and returns the token.
func (h *apiHarness) consoleToken(name, password string) string {
	h.t.Helper()
	code, res := h.consoleLogin(name, password)
	require.Equal(h.t, http.StatusOK, code, "%+v", res)
	require.NotEmpty(h.t, res.Token)
	return res.Token
}

// firstAdmin sets the server up with an administrator and signs it in to
// the console.
func (h *apiHarness) firstAdmin(name, password string) string {
	h.t.Helper()
	rec, _ := h.setup(testSetupCode, name, password)
	require.Equal(h.t, http.StatusCreated, rec.Code, rec.Body.String())
	return h.consoleToken(name, password)
}

// ifMatch is the If-Match header of an account revision.
func ifMatch(rev int64) map[string]string {
	return map[string]string{"If-Match": `"` + strconv.FormatInt(rev, 10) + `"`}
}

// Spec 6.2: "set up" means an administrator exists. Setup happens once,
// and answers the account, never its password.
func TestConsoleSetup_CreatesTheFirstAdministratorOnce(t *testing.T) {
	h := newConsoleHarness(t, nil)

	code, done := h.setUpStatus()
	require.Equal(t, http.StatusOK, code)
	assert.False(t, done, "a new server is not set up")

	// A name or password the store refuses is 422, and the server stays new.
	rec, _ := h.setup(testSetupCode, "has space", "admin-pass-1")
	assert.Equal(t, http.StatusUnprocessableEntity, rec.Code, rec.Body.String())
	rec, _ = h.setup(testSetupCode, "c.dupont", "")
	assert.Equal(t, http.StatusUnprocessableEntity, rec.Code, rec.Body.String())
	rec = h.do(http.MethodPost, "/api/v1/server/setup", "", map[string]string{"setup_code": testSetupCode, "name": "x", "password": "y", "role": "z"}, nil)
	assert.Equal(t, http.StatusUnprocessableEntity, rec.Code, "unknown fields are refused: %s", rec.Body.String())
	_, done = h.setUpStatus()
	assert.False(t, done)

	var acc serverAccountView
	rec, _ = h.setup(testSetupCode, "c.dupont", "admin-pass-1")
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &acc))
	assert.Equal(t, "c.dupont", acc.Name)
	assert.Equal(t, []string{"administer_server"}, acc.Roles)
	assert.True(t, acc.Active)
	assert.NotContains(t, rec.Body.String(), "admin-pass-1")
	assert.NotEmpty(t, rec.Header().Get("ETag"))

	_, done = h.setUpStatus()
	assert.True(t, done)

	// Any other submission, with the right code included, is 409.
	rec, p := h.setup(testSetupCode, "s.bernard", "other-pass-1")
	assert.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())
	assert.Equal(t, "already_set_up", p.Code)
	rec, p = h.setup("WRONG", "s.bernard", "other-pass-1")
	assert.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())
	assert.Equal(t, "already_set_up", p.Code)

	// The setup is audited, without the password or the code.
	token := h.consoleToken("c.dupont", "admin-pass-1")
	rec = h.do(http.MethodGet, "/api/v1/server/audit-logs", token, nil, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), "Set Up Server")
	assert.NotContains(t, rec.Body.String(), "admin-pass-1")
	assert.NotContains(t, rec.Body.String(), "TEST-SETUP")
}

// Spec 6.2: "Not set up fails closed": a control store that cannot be read
// answers 503, never "not set up".
func TestConsoleSetup_UnreadableStoreFailsClosed(t *testing.T) {
	h := newConsoleHarness(t, nil)
	require.NoError(t, h.store.Close())

	code, _ := h.setUpStatus()
	assert.Equal(t, http.StatusServiceUnavailable, code)
	rec, _ := h.setup(testSetupCode, "c.dupont", "admin-pass-1")
	assert.Equal(t, http.StatusServiceUnavailable, rec.Code, rec.Body.String())
	status, _ := h.consoleLogin("c.dupont", "admin-pass-1")
	assert.Equal(t, http.StatusServiceUnavailable, status)
}

// Spec 6.2: checking that no administrator exists and creating the first
// one are one transaction: of concurrent submissions with a valid code, one
// succeeds and every other one answers that the server is already set up.
func TestConsoleSetup_ConcurrentSubmissionsHaveOneWinner(t *testing.T) {
	h := newConsoleHarness(t, nil)
	const n = 8
	codes := make([]int, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			req := httptest.NewRequest(http.MethodPost, "/api/v1/server/setup", strings.NewReader(
				fmt.Sprintf(`{"setup_code":%q,"name":"admin%d","password":"admin-pass-%d"}`, testSetupCode, i, i)))
			rec := httptest.NewRecorder()
			h.router.ServeHTTP(rec, req)
			codes[i] = rec.Code
		}(i)
	}
	wg.Wait()
	created := 0
	for _, c := range codes {
		if c == http.StatusCreated {
			created++
		} else {
			assert.Equal(t, http.StatusConflict, c)
		}
	}
	assert.Equal(t, 1, created, "%v", codes)
	n2, err := h.store.CountActiveAdministrators(t.Context())
	require.NoError(t, err)
	assert.Equal(t, 1, n2)
}

// Spec 6.2: "The setup page is throttled": wrong codes count per client
// address, and for the whole server, with the limits of sign-in.
func TestConsoleSetup_WrongCodesAreThrottled(t *testing.T) {
	h := newConsoleHarness(t, func(o *api.Options) { o.LoginThrottle = auth.NewLoginThrottle(3, time.Hour, time.Hour) })
	body := map[string]string{"setup_code": "WRONG-CODE-0000-0000", "name": "c.dupont", "password": "admin-pass-1"}

	for i := 0; i < 2; i++ {
		rec := h.doFrom("198.51.100.1", http.MethodPost, "/api/v1/server/setup", "", body)
		require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
		assert.Contains(t, rec.Body.String(), "invalid_setup_code")
	}
	rec := h.doFrom("198.51.100.1", http.MethodPost, "/api/v1/server/setup", "", body)
	assert.Equal(t, http.StatusTooManyRequests, rec.Code, "the third failure locks this address")
	assert.NotEmpty(t, rec.Header().Get("Retry-After"))
	good := map[string]string{"setup_code": testSetupCode, "name": "c.dupont", "password": "admin-pass-1"}
	rec = h.doFrom("198.51.100.1", http.MethodPost, "/api/v1/server/setup", "", good)
	assert.Equal(t, http.StatusTooManyRequests, rec.Code, "even with the right code, until the lockout ends")

	// The whole server takes five times as many failures (15 here) from
	// all addresses together; then every address is locked out.
	for ip := 2; ip <= 5; ip++ {
		for i := 0; i < 3; i++ {
			h.doFrom(fmt.Sprintf("198.51.100.%d", ip), http.MethodPost, "/api/v1/server/setup", "", body)
		}
	}
	rec = h.doFrom("198.51.100.9", http.MethodPost, "/api/v1/server/setup", "", good)
	assert.Equal(t, http.StatusTooManyRequests, rec.Code, rec.Body.String())
	_, done := h.setUpStatus()
	assert.False(t, done)
}

// Spec 6.2: a random code changes after 10 wrong ones, and the new one is
// printed; the old one is refused from then on. FILE4BASE_SETUP_CODE is
// never printed, and never changes.
func TestConsoleSetup_RandomCodeChangesAfterTenFailures(t *testing.T) {
	var logs bytes.Buffer
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	codeRe := regexp.MustCompile(`setup code[^:]*: ([A-Z2-7]{4}-[A-Z2-7]{4}-[A-Z2-7]{4}-[A-Z2-7]{4})`)

	h := newConsoleHarness(t, func(o *api.Options) {
		o.SetupCode = "-" // too short: a random code
		o.LoginThrottle = auth.NewLoginThrottle(0, 0, 0)
	})
	m := codeRe.FindStringSubmatch(logs.String())
	require.Len(t, m, 2, "the code is printed at startup while the server is not set up: %s", logs.String())
	first := m[1]

	for i := 0; i < 10; i++ {
		rec, _ := h.setup("AAAA-AAAA-AAAA-AAAA", "c.dupont", "admin-pass-1")
		require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	}
	all := codeRe.FindAllStringSubmatch(logs.String(), -1)
	require.Len(t, all, 2, "a new code is printed: %s", logs.String())
	second := all[1][1]
	assert.NotEqual(t, first, second)

	rec, _ := h.setup(first, "c.dupont", "admin-pass-1")
	assert.Equal(t, http.StatusForbidden, rec.Code, "the old code is no longer accepted")
	rec, _ = h.setup(strings.ToLower(second), "c.dupont", "admin-pass-1")
	assert.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())

	// FILE4BASE_SETUP_CODE: never printed, never changed.
	logs.Reset()
	env := newConsoleHarness(t, func(o *api.Options) { o.LoginThrottle = auth.NewLoginThrottle(0, 0, 0) })
	for i := 0; i < 25; i++ {
		rec, _ := env.setup("AAAA-AAAA-AAAA-AAAA", "c.dupont", "admin-pass-1")
		require.Equal(t, http.StatusForbidden, rec.Code)
	}
	assert.NotContains(t, logs.String(), "TEST-SETUP-CODE")
	assert.Empty(t, codeRe.FindAllString(logs.String(), -1), logs.String())
	assert.Contains(t, logs.String(), "FILE4BASE_SETUP_CODE")
	rec, _ = env.setup(testSetupCode, "c.dupont", "admin-pass-1")
	assert.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
}

// A random code is accepted even from a locked-out address: when Nginx
// gives every browser one address (FILE4BASE_TRUSTED_PROXIES unset), an
// attacker's wrong codes must not keep the administrator out. Locked-out
// wrong codes do not count toward replacing the code, and the server has no
// lockout of its own for a random code.
func TestConsoleSetup_WrongCodesCannotLockOutARandomCode(t *testing.T) {
	var logs bytes.Buffer
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	codeRe := regexp.MustCompile(`setup code[^:]*: ([A-Z2-7]{4}-[A-Z2-7]{4}-[A-Z2-7]{4}-[A-Z2-7]{4})`)
	printed := func() []string {
		var codes []string
		for _, m := range codeRe.FindAllStringSubmatch(logs.String(), -1) {
			codes = append(codes, m[1])
		}
		return codes
	}

	h := newConsoleHarness(t, func(o *api.Options) {
		o.SetupCode = "-" // too short: a random code
		o.LoginThrottle = auth.NewLoginThrottle(3, time.Hour, time.Hour)
	})
	require.Len(t, printed(), 1, logs.String())
	wrong := map[string]string{"setup_code": "AAAA-AAAA-AAAA-AAAA", "name": "c.dupont", "password": "admin-pass-1"}
	const proxy = "198.51.100.1" // every browser behind an untrusted proxy

	for i := 0; i < 2; i++ {
		rec := h.doFrom(proxy, http.MethodPost, "/api/v1/server/setup", "", wrong)
		require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	}
	rec := h.doFrom(proxy, http.MethodPost, "/api/v1/server/setup", "", wrong)
	require.Equal(t, http.StatusTooManyRequests, rec.Code, "the third wrong code locks the address")
	for i := 0; i < 20; i++ {
		rec = h.doFrom(proxy, http.MethodPost, "/api/v1/server/setup", "", wrong)
		require.Equal(t, http.StatusTooManyRequests, rec.Code)
	}
	assert.Len(t, printed(), 1, "wrong codes from a locked-out address do not replace the code")

	// 15 more wrong codes from five other addresses: 18 counted, past the
	// old server-wide limit; the code is replaced once, at the 10th.
	for ip := 2; ip <= 6; ip++ {
		for i := 0; i < 3; i++ {
			h.doFrom(fmt.Sprintf("198.51.100.%d", ip), http.MethodPost, "/api/v1/server/setup", "", wrong)
		}
	}
	codes := printed()
	require.Len(t, codes, 2, logs.String())

	good := map[string]string{"setup_code": codes[1], "name": "c.dupont", "password": "admin-pass-1"}
	rec = h.doFrom(proxy, http.MethodPost, "/api/v1/server/setup", "", good)
	assert.Equal(t, http.StatusCreated, rec.Code, "the right code from the locked-out address: %s", rec.Body.String())
}

// The reserved databases take the same code (#236): their wrong codes are
// throttled with the setup page's, per address, and count toward replacing
// a random code.
func TestConsoleSetup_ReservedDatabaseCodesShareTheThrottle(t *testing.T) {
	var logs bytes.Buffer
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	codeRe := regexp.MustCompile(`setup code[^:]*: ([A-Z2-7]{4}-[A-Z2-7]{4}-[A-Z2-7]{4}-[A-Z2-7]{4})`)
	// Both the setup page and the reservation print the code at startup.
	codes := func() int {
		seen := map[string]bool{}
		for _, m := range codeRe.FindAllStringSubmatch(logs.String(), -1) {
			seen[m[1]] = true
		}
		return len(seen)
	}

	reserved := uniqueDB("f4b_adm")
	h := newConsoleHarness(t, func(o *api.Options) {
		o.SetupCode = "-"
		o.AdminDatabase = reserved
		o.LoginThrottle = auth.NewLoginThrottle(3, time.Hour, time.Hour)
	})
	require.Equal(t, 1, codes(), logs.String())
	create := map[string]string{"database": reserved, "user": "c.dupont", "password": "admin-pass-1", "setup_code": "AAAA-AAAA-AAAA-AAAA"}
	setup := map[string]string{"setup_code": "AAAA-AAAA-AAAA-AAAA", "name": "c.dupont", "password": "admin-pass-1"}

	for i := 0; i < 2; i++ {
		var p codedReply
		rec := h.doFrom("198.51.100.7", http.MethodPost, "/api/v1/databases", "", create)
		require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &p))
		assert.Contains(t, p.Detail, "not valid")
	}
	rec := h.doFrom("198.51.100.7", http.MethodPost, "/api/v1/databases", "", create)
	assert.Equal(t, http.StatusTooManyRequests, rec.Code, rec.Body.String())
	assert.NotEmpty(t, rec.Header().Get("Retry-After"))
	rec = h.doFrom("198.51.100.7", http.MethodPost, "/api/v1/server/setup", "", setup)
	assert.Equal(t, http.StatusTooManyRequests, rec.Code, "one throttle for both")

	// 3 counted so far; 7 more, on either path, replace the code.
	for ip := 8; ip <= 9; ip++ {
		for i := 0; i < 3; i++ {
			h.doFrom(fmt.Sprintf("198.51.100.%d", ip), http.MethodPost, "/api/v1/databases", "", create)
		}
	}
	require.Equal(t, 1, codes(), "not yet")
	rec = h.doFrom("198.51.100.10", http.MethodPost, "/api/v1/server/setup", "", setup)
	require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	assert.Equal(t, 2, codes(), "a new code after 10 wrong ones: %s", logs.String())
}

// Spec 3.1, "Console sign-in": a server account with a server role signs in
// without a database or grant; a session of kind console.
func TestConsoleLogin_NeedsAServerRole(t *testing.T) {
	h := newConsoleHarness(t, nil)
	admin := h.firstAdmin("c.dupont", "admin-pass-1")

	// An account with no role: the right password is told it cannot use
	// the console; a wrong one reads as any wrong password.
	rec := h.do(http.MethodPost, "/api/v1/server/accounts", admin, map[string]any{"name": "s.bernard", "password": "user-pass-1"}, nil)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	code, res := h.consoleLogin("s.bernard", "user-pass-1")
	assert.Equal(t, http.StatusForbidden, code)
	assert.Equal(t, "no_server_role", res.Code)
	assert.Empty(t, res.Token)
	code, res = h.consoleLogin("s.bernard", "wrong-pass")
	assert.Equal(t, http.StatusUnauthorized, code)
	assert.Empty(t, res.Code)

	code, _ = h.consoleLogin("nobody", "whatever-1")
	assert.Equal(t, http.StatusUnauthorized, code)
	code, _ = h.consoleLogin("c.dupont", "")
	assert.Equal(t, http.StatusUnauthorized, code)

	// A disabled administrator is refused like a wrong password.
	var second serverAccountView
	rec = h.do(http.MethodPost, "/api/v1/server/accounts", admin, map[string]any{
		"name": "m.leroy", "password": "admin-pass-2", "roles": []string{"administer_server"}, "active": false,
	}, &second)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	code, _ = h.consoleLogin("m.leroy", "admin-pass-2")
	assert.Equal(t, http.StatusUnauthorized, code)

	code, res = h.consoleLogin("C.Dupont", "admin-pass-1")
	require.Equal(t, http.StatusOK, code)
	assert.Equal(t, "console", res.Kind)
	assert.Equal(t, "c.dupont", res.Account.Name)
	assert.Equal(t, []string{"administer_server"}, res.Account.Roles)

	var who struct {
		Kind             string `json:"kind"`
		AdministerServer bool   `json:"administer_server"`
		Database         string `json:"database"`
		Account          struct {
			Name string `json:"name"`
		} `json:"account"`
	}
	rec = h.do(http.MethodGet, "/api/v1/server/auth/session", res.Token, nil, &who)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, "console", who.Kind)
	assert.True(t, who.AdministerServer)
	assert.Empty(t, who.Database)
	assert.Equal(t, "c.dupont", who.Account.Name)

	// Sign-out ends the session.
	rec = h.do(http.MethodPost, "/api/v1/server/auth/logout", res.Token, nil, nil)
	assert.Equal(t, http.StatusNoContent, rec.Code)
	rec = h.do(http.MethodGet, "/api/v1/server/auth/session", res.Token, nil, nil)
	assert.Equal(t, http.StatusUnauthorized, rec.Code)
}

// The console sign-in shares the server-account throttle: name and client
// address, server wide.
func TestConsoleLogin_IsThrottled(t *testing.T) {
	h := newConsoleHarness(t, func(o *api.Options) { o.LoginThrottle = auth.NewLoginThrottle(2, time.Hour, time.Hour) })
	h.firstAdmin("c.dupont", "admin-pass-1")
	code, _ := h.consoleLogin("c.dupont", "wrong-1")
	assert.Equal(t, http.StatusUnauthorized, code)
	code, _ = h.consoleLogin("c.dupont", "wrong-2")
	assert.Equal(t, http.StatusTooManyRequests, code)
	code, _ = h.consoleLogin("c.dupont", "admin-pass-1")
	assert.Equal(t, http.StatusTooManyRequests, code, "locked out, even with the right password")
}

// Spec 3.1: a console session is accepted only on /api/v1/server, and the
// routes there that work on the session's own database refuse it clearly.
func TestConsoleSession_OnlyOnServerRoutes(t *testing.T) {
	h := newConsoleHarness(t, nil)
	token := h.firstAdmin("c.dupont", "admin-pass-1")

	for _, route := range []struct{ method, path string }{
		{http.MethodGet, "/api/v1/auth/session"},
		{http.MethodPost, "/api/v1/auth/logout"},
		{http.MethodGet, "/api/v1/schemas/tables"},
		{http.MethodGet, "/api/v1/security/users"},
		{http.MethodGet, "/api/v1/mail/status"},
		{http.MethodGet, "/api/v1/layouts/"},
	} {
		rec := h.do(route.method, route.path, token, nil, nil)
		assert.Equal(t, http.StatusUnauthorized, rec.Code, "%s %s: %s", route.method, route.path, rec.Body.String())
	}
	for _, route := range []struct{ method, path string }{
		{http.MethodGet, "/api/v1/server/backups"},
		{http.MethodPost, "/api/v1/server/backups"},
		{http.MethodGet, "/api/v1/server/maintenance"},
		// Its snapshot is of the session's database: none to take here.
		{http.MethodPost, "/api/v1/server/containers/update"},
	} {
		var p codedReply
		rec := h.do(route.method, route.path, token, nil, &p)
		assert.Equal(t, http.StatusForbidden, rec.Code, "%s %s", route.method, route.path)
		assert.Equal(t, "database_session_required", p.Code, route.path)
	}
	// The session survives those refusals.
	for _, path := range []string{"/api/v1/server/accounts", "/api/v1/server/access-model", "/api/v1/server/access",
		"/api/v1/server/sessions", "/api/v1/server/audit-logs", "/api/v1/server/access/matrix"} {
		rec := h.do(http.MethodGet, path, token, nil, nil)
		assert.Equal(t, http.StatusOK, rec.Code, "%s: %s", path, rec.Body.String())
	}
	// It names no database, and does not take one.
	rec := h.doWithHeaders(http.MethodGet, "/api/v1/server/accounts", token, nil, map[string]string{"X-Database-Name": "sales"}, nil)
	assert.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	// The sessions list shows it as a console session.
	var list struct {
		Sessions []struct {
			Kind     string `json:"kind"`
			Username string `json:"username"`
			Database string `json:"database"`
		} `json:"sessions"`
	}
	rec = h.do(http.MethodGet, "/api/v1/server/sessions", token, nil, &list)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Len(t, list.Sessions, 1)
	assert.Equal(t, "console", list.Sessions[0].Kind)
	assert.Equal(t, "c.dupont", list.Sessions[0].Username)
	assert.Empty(t, list.Sessions[0].Database)
}

// Spec 2.5: a console session follows its account's revision: a disabled,
// re-passworded, demoted or deleted account ends it on its next request.
// The session a change to one's own account was made from stays.
func TestConsoleSession_EndsWithTheAccountRevision(t *testing.T) {
	h := newConsoleHarness(t, nil)
	admin := h.firstAdmin("c.dupont", "admin-pass-1")
	alive := func(token string) bool {
		h.t.Helper()
		rec := h.do(http.MethodGet, "/api/v1/server/auth/session", token, nil, nil)
		return rec.Code == http.StatusOK
	}
	createAdmin := func(name string) serverAccountView {
		var acc serverAccountView
		rec := h.do(http.MethodPost, "/api/v1/server/accounts", admin, map[string]any{
			"name": name, "password": name + "-pass", "roles": []string{"administer_server"},
		}, &acc)
		require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
		return acc
	}
	get := func(id string) serverAccountView {
		var acc serverAccountView
		rec := h.do(http.MethodGet, "/api/v1/server/accounts/"+id, admin, nil, &acc)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		return acc
	}

	// Password.
	b := createAdmin("s.bernard")
	tb := h.consoleToken("s.bernard", "s.bernard-pass")
	require.True(t, alive(tb))
	rec := h.doWithHeaders(http.MethodPut, "/api/v1/server/accounts/"+b.ID+"/password", admin, map[string]string{"password": "new-pass-1"}, ifMatch(b.Revision), nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.False(t, alive(tb), "password change")

	// Disable, then enable: the old token stays dead.
	tb = h.consoleToken("s.bernard", "new-pass-1")
	rec = h.do(http.MethodPatch, "/api/v1/server/accounts/"+b.ID, admin, map[string]bool{"active": false}, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	rec = h.do(http.MethodPatch, "/api/v1/server/accounts/"+b.ID, admin, map[string]bool{"active": true}, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.False(t, alive(tb), "disable")

	// Roles: without one, the account cannot use the console any more.
	tb = h.consoleToken("s.bernard", "new-pass-1")
	rec = h.do(http.MethodPut, "/api/v1/server/accounts/"+b.ID+"/roles", admin, map[string]any{"roles": []string{}}, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.False(t, alive(tb), "role removed")
	code, res := h.consoleLogin("s.bernard", "new-pass-1")
	assert.Equal(t, http.StatusForbidden, code)
	assert.Equal(t, "no_server_role", res.Code)

	// A grant change raises the revision too.
	rec = h.do(http.MethodPut, "/api/v1/server/accounts/"+b.ID+"/roles", admin, map[string]any{"roles": []string{"administer_server"}}, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	tb = h.consoleToken("s.bernard", "new-pass-1")
	rec = h.do(http.MethodPut, "/api/v1/server/accounts/"+b.ID+"/grants/%2A", admin,
		map[string]any{"level": "read_only", "paths": map[string]bool{"client": true}}, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.False(t, alive(tb), "grant change")

	// Delete.
	tb = h.consoleToken("s.bernard", "new-pass-1")
	rec = h.do(http.MethodDelete, "/api/v1/server/accounts/"+b.ID, admin, nil, nil)
	require.Equal(t, http.StatusNoContent, rec.Code, rec.Body.String())
	assert.False(t, alive(tb), "deleted")

	// A change to one's own account keeps the session it was made from,
	// and ends the account's other sessions.
	self := get(h.accountID("c.dupont"))
	other := h.consoleToken("c.dupont", "admin-pass-1")
	rec = h.doWithHeaders(http.MethodPut, "/api/v1/server/accounts/"+self.ID+"/grants", admin, map[string]any{"grants": []map[string]any{
		{"database": "*", "level": "read_only", "paths": map[string]bool{"client": true}},
	}}, ifMatch(self.Revision), nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.True(t, alive(admin), "the session the change was made from")
	assert.False(t, alive(other), "another session of the account")
	self = get(self.ID)
	rec = h.doWithHeaders(http.MethodPut, "/api/v1/server/accounts/"+self.ID+"/password", admin,
		map[string]string{"password": "admin-pass-2"}, ifMatch(self.Revision), nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.True(t, alive(admin), "own password")
	rec = h.do(http.MethodPost, "/api/v1/server/grants/batch", admin, map[string]any{"changes": []map[string]any{
		{"principal": map[string]string{"type": "account", "id": self.ID}, "database": "*", "grant": nil},
	}}, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.True(t, alive(admin), "own grants in a batch")
}

// accountID is the id of the server account of this name.
func (h *consoleHarness) accountID(name string) string {
	h.t.Helper()
	acc, err := h.store.GetServerAccountByName(h.t.Context(), name)
	require.NoError(h.t, err)
	return acc.ID
}

// The #254 routes take a console session of an administer_server account,
// grants on named databases included.
func TestConsoleSession_ManagesAccountsAndGrants(t *testing.T) {
	store, err := control.NewStore(filepath.Join(t.TempDir(), "control.db"))
	require.NoError(t, err)
	s := newServerToolsHarnessWith(t, false, func(o *api.Options) { o.ControlStore = store })
	admin := s.firstAdmin("c.dupont", "admin-pass-1")

	var acc serverAccountView
	rec := s.do(http.MethodPost, "/api/v1/server/accounts", admin, map[string]any{"name": "s.bernard", "password": "user-pass-1"}, &acc)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	rec = s.doWithHeaders(http.MethodPut, "/api/v1/server/accounts/"+acc.ID+"/grants", admin, map[string]any{"grants": []map[string]any{
		{"database": "*", "level": "read_only", "paths": map[string]bool{"client": true}},
		{"database": s.aliceDB, "level": "read_write", "paths": map[string]bool{"client": true}, "export": true},
	}}, ifMatch(acc.Revision), nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	var matrix struct {
		Data []struct {
			Database string `json:"database"`
			Cells    map[string]struct {
				Level              string `json:"level"`
				Source             string `json:"source"`
				DiffersFromDefault bool   `json:"differs_from_default"`
			} `json:"cells"`
		} `json:"data"`
		Accounts []struct {
			ID string `json:"id"`
		} `json:"accounts"`
	}
	rec = s.do(http.MethodGet, "/api/v1/server/access/matrix?accounts="+acc.ID, admin, nil, &matrix)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	cells := map[string]string{}
	for _, row := range matrix.Data {
		c := row.Cells[acc.ID]
		cells[row.Database] = c.Level + "/" + c.Source
	}
	assert.Equal(t, "read_write/"+s.aliceDB, cells[s.aliceDB])
	assert.Equal(t, "read_only/*", cells[s.bobDB])

	// A batch edit from the overview, then the account signs in to the
	// client with the grant.
	acc2 := serverAccountView{}
	rec = s.do(http.MethodGet, "/api/v1/server/accounts/"+acc.ID, admin, nil, &acc2)
	require.Equal(t, http.StatusOK, rec.Code)
	rec = s.do(http.MethodPost, "/api/v1/server/grants/batch", admin, map[string]any{"changes": []map[string]any{
		{"principal": map[string]string{"type": "account", "id": acc.ID}, "database": s.bobDB, "revision": acc2.Revision,
			"grant": map[string]any{"level": "full", "paths": map[string]bool{"client": true}}},
	}}, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	rec = s.do(http.MethodGet, "/api/v1/server/access/effective?account="+acc.ID+"&database="+s.bobDB, admin, nil, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), `"level":"full"`)
	rec = s.do(http.MethodGet, "/api/v1/server/databases/"+s.aliceDB+"/access", admin, nil, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	rec = s.do(http.MethodGet, "/api/v1/server/accounts/"+acc.ID+"/access", admin, nil, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	code, _ := signIn(t, s, s.bobDB, "s.bernard", "user-pass-1")
	assert.Equal(t, http.StatusOK, code)

	// The legacy super-owner path keeps working beside the console (the
	// cutover of spec 5 is not done yet).
	rec = s.do(http.MethodGet, "/api/v1/server/accounts", s.adminToken, nil, nil)
	assert.Equal(t, http.StatusForbidden, rec.Code, "no admin database here: the root owner is no super-owner")
	// A console session of an account whose only grant is data access, not a
	// role, is refused at sign-in already (TestConsoleLogin_NeedsAServerRole);
	// a client session keeps its database tools.
	rec = s.do(http.MethodGet, "/api/v1/server/backups", s.aliceToken, nil, nil)
	assert.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
}

// The console is served at /admin/ with a strict policy: its own files only,
// no inline script or style, no framing, no referrer.
func TestConsolePages_AreServedWithStrictHeaders(t *testing.T) {
	h := newConsoleHarness(t, nil)
	get := func(path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		h.router.ServeHTTP(rec, req)
		return rec
	}
	rec := get("/admin")
	assert.Equal(t, http.StatusMovedPermanently, rec.Code)
	assert.Equal(t, "/admin/", rec.Header().Get("Location"))

	rec = get("/admin/")
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "text/html; charset=utf-8", rec.Header().Get("Content-Type"))
	assert.Equal(t, "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; connect-src 'self'; "+
		"frame-ancestors 'none'; base-uri 'none'; form-action 'self'", rec.Header().Get("Content-Security-Policy"))
	assert.Equal(t, "nosniff", rec.Header().Get("X-Content-Type-Options"))
	assert.Equal(t, "no-referrer", rec.Header().Get("Referrer-Policy"))
	assert.Equal(t, "no-store", rec.Header().Get("Cache-Control"))
	index := rec.Body.String()
	assert.NotRegexp(t, `<script(?:\s+type="module")?>`, index, "no inline script")
	assert.NotContains(t, index, "<style")
	assert.NotContains(t, index, " style=")
	assert.NotContains(t, index, "http://")
	assert.NotContains(t, index, "https://")

	// Every file the index loads is embedded, with its type.
	refs := regexp.MustCompile(`(?:src|href)="([^"]+)"`).FindAllStringSubmatch(index, -1)
	require.NotEmpty(t, refs)
	for _, ref := range refs {
		rec := get("/admin/" + strings.TrimPrefix(ref[1], "./"))
		require.Equal(t, http.StatusOK, rec.Code, ref[1])
		assert.NotEmpty(t, rec.Header().Get("Content-Security-Policy"), ref[1])
		assert.Equal(t, "nosniff", rec.Header().Get("X-Content-Type-Options"), ref[1])
	}
	for _, name := range []string{"app.js", "api.js", "pages.js", "dom.js", "console.css"} {
		rec := get("/admin/" + name)
		require.Equal(t, http.StatusOK, rec.Code, name)
		if strings.HasSuffix(name, ".js") {
			assert.Equal(t, "text/javascript; charset=utf-8", rec.Header().Get("Content-Type"))
			assert.NotContains(t, rec.Body.String(), "innerHTML", "%s builds the page with DOM calls", name)
			assert.NotContains(t, rec.Body.String(), "localStorage", "%s keeps the token in sessionStorage only", name)
		} else {
			assert.Equal(t, "text/css; charset=utf-8", rec.Header().Get("Content-Type"))
		}
	}
	for _, path := range []string{"/admin/missing.js", "/admin/../go.mod", "/admin/.hidden.js", "/admin/index.html.bak"} {
		assert.Equal(t, http.StatusNotFound, get(path).Code, path)
	}
	assert.Equal(t, http.StatusMovedPermanently, get("/admin/index.html").Code)
}
