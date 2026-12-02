package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/file4base/file4base-app/server/internal/api"
	"github.com/file4base/file4base-app/server/internal/auth"
)

// Spec section 5: the first console sign-in of an administer_server account
// retires the three legacy sources of server administration (the stored
// super_owner flag, FILE4BASE_SUPER_OWNER and FILE4BASE_ADMIN_DATABASE), at
// every sign-in path, and ends the sessions that held that authority.
func TestLegacyCutover_FirstConsoleSignInRetiresLegacySuperOwners(t *testing.T) {
	adminDB, opsDB := uniqueDB("cutadmin"), uniqueDB("cutops")
	var opts api.Options
	h := newConsoleHarness(t, func(o *api.Options) {
		o.AllowPublicDatabaseCreation = true
		o.AdminDatabase = adminDB
		o.SuperOwnerSeed = []string{opsDB + ":root"}
		opts = *o
	})
	h.createDatabase(adminDB, "s.bernard", "bernard-pass-1")
	h.createDatabase(opsDB, "root", "root-pass-1")
	bernard := h.login(adminDB, "s.bernard", "bernard-pass-1")
	root := h.login(opsDB, "root", "root-pass-1")

	// A stored super-owner: the seeded owner grants the flag to another owner.
	var deputy struct {
		ID string `json:"id"`
	}
	rec := h.do(http.MethodPost, "/api/v1/security/users", root,
		map[string]any{"username": "j.moreau", "password": "moreau-pass-1", "role": "owner"}, &deputy)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	rec = h.do(http.MethodPut, "/api/v1/security/users/"+deputy.ID+"/super-owner", root, map[string]bool{"super_owner": true}, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	moreau := h.login(opsDB, "j.moreau", "moreau-pass-1")

	for name, token := range map[string]string{"admin database": bernard, "seed": root, "stored flag": moreau} {
		var access accessView
		h.do(http.MethodGet, "/api/v1/server/access", token, nil, &access)
		require.True(t, access.SuperOwner && access.ServerAdmin, "before the cutover the %s grants server administration", name)
	}

	// Creating the first administrator is not the cutover: signing in is.
	rec, _ = h.setup(testSetupCode, "c.dupont", "dupont-pass-1")
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	cut, err := h.store.GetLegacyCutover(context.Background())
	require.NoError(t, err)
	assert.Nil(t, cut, "setup alone does not retire the legacy sources")
	assert.Equal(t, http.StatusOK, h.do(http.MethodGet, "/api/v1/server/sessions", root, nil, nil).Code)

	console := h.consoleToken("c.dupont", "dupont-pass-1")
	cut, err = h.store.GetLegacyCutover(context.Background())
	require.NoError(t, err)
	require.NotNil(t, cut)
	assert.Equal(t, "c.dupont", cut.AccountName)

	// Every session that held legacy authority ended with the cutover.
	for name, token := range map[string]string{"admin database": bernard, "seed": root, "stored flag": moreau} {
		assert.Equal(t, http.StatusUnauthorized, h.do(http.MethodGet, "/api/v1/server/access", token, nil, nil).Code,
			"the %s session ended at the cutover", name)
	}

	// A new sign-in by any of them is an ordinary database owner.
	bernard = h.login(adminDB, "s.bernard", "bernard-pass-1")
	root = h.login(opsDB, "root", "root-pass-1")
	moreau = h.login(opsDB, "j.moreau", "moreau-pass-1")
	for name, token := range map[string]string{"admin database": bernard, "seed": root, "stored flag": moreau} {
		var access accessView
		h.do(http.MethodGet, "/api/v1/server/access", token, nil, &access)
		assert.False(t, access.SuperOwner, "after the cutover the %s grants nothing", name)
		assert.False(t, access.ServerAdmin, "after the cutover the %s grants nothing", name)
		assert.Equal(t, http.StatusForbidden, h.do(http.MethodGet, "/api/v1/server/sessions", token, nil, nil).Code)
	}

	// A database owner can no longer drop the database, with or without
	// owner credentials: that needs a server role.
	var p codedReply
	rec = h.do(http.MethodDelete, "/api/v1/databases/"+opsDB, root, map[string]string{"username": "root", "password": "root-pass-1"}, nil)
	_ = json.Unmarshal(rec.Body.Bytes(), &p)
	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	assert.Equal(t, "server_role_required", p.Code)

	// The stored flag protects nothing any more: an owner manages that account.
	rec = h.do(http.MethodPut, "/api/v1/security/users/"+deputy.ID, root, map[string]any{"role": "owner", "is_active": true}, nil)
	assert.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	// The console keeps working, and the step is audited once.
	assert.Equal(t, http.StatusOK, h.do(http.MethodGet, "/api/v1/server/sessions", console, nil, nil).Code)
	h.consoleToken("c.dupont", "dupont-pass-1")
	rec = h.do(http.MethodGet, "/api/v1/server/audit-logs?page_size=200", console, nil, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, 1, strings.Count(rec.Body.String(), "Retire Legacy Super-Owners"))

	// The cutover is durable: a restarted server reads it from the store.
	restarted := &apiHarness{t: t, mgr: h.mgr, sessions: auth.NewStore(time.Hour)}
	opts.TLSDir = filepath.Join(t.TempDir(), "tls")
	restarted.router = api.Mount(chi.NewRouter(), h.mgr, restarted.sessions, opts)
	var access accessView
	restarted.do(http.MethodGet, "/api/v1/server/access", restarted.login(adminDB, "s.bernard", "bernard-pass-1"), nil, &access)
	assert.False(t, access.SuperOwner || access.ServerAdmin, "the admin database grants nothing after a restart")
	restarted.do(http.MethodGet, "/api/v1/server/access", restarted.login(opsDB, "root", "root-pass-1"), nil, &access)
	assert.False(t, access.SuperOwner || access.ServerAdmin, "the seed grants nothing after a restart")
}

// Spec 5 and principle 1.4: a control store that cannot be read never lets a
// legacy source grant server administration.
func TestLegacyCutover_UnreadableStoreFailsClosed(t *testing.T) {
	opsDB := uniqueDB("cutfail")
	h := newConsoleHarness(t, func(o *api.Options) {
		o.AllowPublicDatabaseCreation = true
		o.SuperOwnerSeed = []string{opsDB + ":root"}
	})
	h.createDatabase(opsDB, "root", "root-pass-1")
	h.createDatabase(uniqueDB("cutplain"), "c.petit", "petit-pass-1")
	root := h.login(opsDB, "root", "root-pass-1")
	require.NoError(t, h.store.Close())

	// The super-owner's session and sign-in need the store: 503.
	assert.Equal(t, http.StatusServiceUnavailable, h.do(http.MethodGet, "/api/v1/server/access", root, nil, nil).Code)
	rec := h.do(http.MethodPost, "/api/v1/auth/login", "", map[string]string{"database": opsDB, "username": "root", "password": "root-pass-1"}, nil)
	assert.Equal(t, http.StatusServiceUnavailable, rec.Code, rec.Body.String())
}
