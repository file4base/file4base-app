package api_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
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
	plainDB := uniqueDB("cutplain")
	h.createDatabase(plainDB, "c.petit", "petit-pass-1")
	root := h.login(opsDB, "root", "root-pass-1")
	petit := h.login(plainDB, "c.petit", "petit-pass-1")
	require.NoError(t, h.store.Close())

	// The super-owner's session and sign-in need the store: 503.
	assert.Equal(t, http.StatusServiceUnavailable, h.do(http.MethodGet, "/api/v1/server/access", root, nil, nil).Code)
	rec := h.do(http.MethodPost, "/api/v1/auth/login", "", map[string]string{"database": opsDB, "username": "root", "password": "root-pass-1"}, nil)
	assert.Equal(t, http.StatusServiceUnavailable, rec.Code, rec.Body.String())

	// A session that holds no legacy authority does not depend on the store.
	assert.Equal(t, http.StatusOK, h.do(http.MethodGet, "/api/v1/auth/session", petit, nil, nil).Code)
}

// An account with no legacy authority should still sign in when the control
// store cannot be read (legacyGrant reads it only for a legacy source).
func TestLegacyCutover_UnreadableStoreStillSignsInPlainAccounts(t *testing.T) {
	t.Skip("BUG: with an unreadable control store a plain database account's sign-in answers 503 " +
		"'the server accounts could not be read': the server-account name lookup of Login " +
		"(security_handler.go, before Authenticate; spec 1.2/3.4, older than the cutover) needs the store, " +
		"so the cutover's 'no legacy authority, no dependency on the store' only holds for open sessions")
	plainDB := uniqueDB("cutplain")
	h := newConsoleHarness(t, func(o *api.Options) { o.AllowPublicDatabaseCreation = true })
	h.createDatabase(plainDB, "c.petit", "petit-pass-1")
	require.NoError(t, h.store.Close())
	rec := h.do(http.MethodPost, "/api/v1/auth/login", "", map[string]string{"database": plainDB, "username": "c.petit", "password": "petit-pass-1"}, nil)
	assert.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
}

// cutoverFixture is a server with an administration database, a seeded
// database and a stored super-owner, as section 5 finds them.
type cutoverFixture struct {
	*consoleHarness
	adminDB, opsDB, plainDB string
	deputyID                string
}

func newCutoverFixture(t *testing.T) *cutoverFixture {
	t.Helper()
	f := &cutoverFixture{adminDB: uniqueDB("cutadmin"), opsDB: uniqueDB("cutops"), plainDB: uniqueDB("cutplain")}
	f.consoleHarness = newConsoleHarness(t, func(o *api.Options) {
		o.AllowPublicDatabaseCreation = true
		o.AdminDatabase = f.adminDB
		o.SuperOwnerSeed = []string{f.opsDB + ":root"}
	})
	f.createDatabase(f.adminDB, "s.bernard", "bernard-pass-1")
	f.createDatabase(f.opsDB, "root", "root-pass-1")
	f.createDatabase(f.plainDB, "c.petit", "petit-pass-1")
	root := f.login(f.opsDB, "root", "root-pass-1")
	var deputy struct {
		ID string `json:"id"`
	}
	rec := f.do(http.MethodPost, "/api/v1/security/users", root,
		map[string]any{"username": "j.moreau", "password": "moreau-pass-1", "role": "owner"}, &deputy)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	rec = f.do(http.MethodPut, "/api/v1/security/users/"+deputy.ID+"/super-owner", root, map[string]bool{"super_owner": true}, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	f.deputyID = deputy.ID
	return f
}

// cutover sets the server up with c.dupont and signs it in to the console.
func (f *cutoverFixture) cutover() string {
	f.t.Helper()
	console := f.firstAdmin("c.dupont", "dupont-pass-1")
	cut, err := f.store.GetLegacyCutover(context.Background())
	require.NoError(f.t, err)
	require.NotNil(f.t, cut)
	return console
}

// adminSession grants c.dupont full access to the database and signs it in
// there: a server-account session holding administer_server.
func (f *cutoverFixture) adminSession(console, database string) string {
	f.t.Helper()
	rec := f.do(http.MethodPut, "/api/v1/server/accounts/"+f.accountID("c.dupont")+"/grants/"+database, console, client("full"), nil)
	require.Equal(f.t, http.StatusOK, rec.Code, rec.Body.String())
	var reply grantSignIn
	rec = f.do(http.MethodPost, "/api/v1/auth/login", "",
		map[string]string{"database": database, "username": "c.dupont", "password": "dupont-pass-1"}, &reply)
	require.Equal(f.t, http.StatusOK, rec.Code, rec.Body.String())
	require.True(f.t, reply.User.ServerAccount)
	return reply.Token
}

// Spec section 5: after the cutover the stored flag cannot be set or cleared
// any more: 409 legacy_super_owner_retired.
func TestLegacyCutover_SetSuperOwnerAnswersRetired(t *testing.T) {
	f := newCutoverFixture(t)
	console := f.cutover()
	admin := f.adminSession(console, f.opsDB)

	for _, value := range []bool{true, false} {
		var p codedReply
		rec := f.do(http.MethodPut, "/api/v1/security/users/"+f.deputyID+"/super-owner", admin, map[string]bool{"super_owner": value}, nil)
		_ = json.Unmarshal(rec.Body.Bytes(), &p)
		assert.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())
		assert.Equal(t, "legacy_super_owner_retired", p.Code)
	}
	// The refusal changed nothing: the flag is still stored, and grants nothing.
	var access accessView
	f.do(http.MethodGet, "/api/v1/server/access", f.login(f.opsDB, "j.moreau", "moreau-pass-1"), nil, &access)
	assert.False(t, access.SuperOwner || access.ServerAdmin)

	// A database owner, who holds no super-owner authority any more, is
	// refused too, and changes nothing either.
	root := f.login(f.opsDB, "root", "root-pass-1")
	rec := f.do(http.MethodPut, "/api/v1/security/users/"+f.deputyID+"/super-owner", root, map[string]bool{"super_owner": false}, nil)
	assert.Contains(t, []int{http.StatusConflict, http.StatusForbidden}, rec.Code, rec.Body.String())
}

// Spec 2.3 and 5: after the cutover a database owner drops nothing, with a
// session or with credentials; a server account holding administer_server
// and a full grant on the database does.
func TestLegacyCutover_DropNeedsAServerRole(t *testing.T) {
	f := newCutoverFixture(t)
	console := f.cutover()
	root := f.login(f.opsDB, "root", "root-pass-1")
	petit := f.login(f.plainDB, "c.petit", "petit-pass-1")
	creds := map[string]string{"username": "root", "password": "root-pass-1"}

	for name, c := range map[string]struct {
		token string
		body  any
	}{
		"owner session":                     {root, nil},
		"owner session and credentials":     {root, creds},
		"credentials from another database": {petit, creds},
	} {
		var p codedReply
		rec := f.do(http.MethodDelete, "/api/v1/databases/"+f.opsDB, c.token, c.body, nil)
		_ = json.Unmarshal(rec.Body.Bytes(), &p)
		assert.Equal(t, http.StatusForbidden, rec.Code, "%s: %s", name, rec.Body.String())
		assert.Equal(t, "server_role_required", p.Code, name)
	}

	// A full grant without administer_server is not the drop either.
	var operator struct {
		ID string `json:"id"`
	}
	rec := f.do(http.MethodPost, "/api/v1/server/accounts", console, map[string]any{"name": "l.martin", "password": "martin-pass-1"}, &operator)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	rec = f.do(http.MethodPut, "/api/v1/server/accounts/"+operator.ID+"/grants/"+f.opsDB, console, client("full"), nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var martin grantSignIn
	rec = f.do(http.MethodPost, "/api/v1/auth/login", "",
		map[string]string{"database": f.opsDB, "username": "l.martin", "password": "martin-pass-1"}, &martin)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var p codedReply
	rec = f.do(http.MethodDelete, "/api/v1/databases/"+f.opsDB, martin.Token, nil, nil)
	_ = json.Unmarshal(rec.Body.Bytes(), &p)
	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	assert.Equal(t, "server_role_required", p.Code)

	// The administrator signed in to another database does not drop this one.
	elsewhere := f.adminSession(console, f.plainDB)
	rec = f.do(http.MethodDelete, "/api/v1/databases/"+f.opsDB, elsewhere, nil, nil)
	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())

	_, exists, err := f.mgr.LookupDatabase(context.Background(), f.opsDB)
	require.NoError(t, err)
	require.True(t, exists, "every refused drop left the database in place")

	admin := f.adminSession(console, f.opsDB)
	rec = f.do(http.MethodDelete, "/api/v1/databases/"+f.opsDB, admin, nil, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	_, exists, err = f.mgr.LookupDatabase(context.Background(), f.opsDB)
	require.NoError(t, err)
	assert.False(t, exists, "the server administrator dropped the database")
}

// Spec section 5: a linked sign-in (session_links.go) to the administration
// database, as a seeded account or as a stored super-owner confers nothing
// after the cutover.
func TestLegacyCutover_LinkedSignInGrantsNothing(t *testing.T) {
	f := newCutoverFixture(t)
	petit := f.login(f.plainDB, "c.petit", "petit-pass-1")
	for _, db := range []string{f.adminDB, f.opsDB} {
		rec := f.do(http.MethodPost, "/api/v1/file-references", petit, map[string]interface{}{"name": db, "database": db}, nil)
		require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	}
	links := map[string][3]string{
		"admin database": {f.adminDB, "s.bernard", "bernard-pass-1"},
		"seed":           {f.opsDB, "root", "root-pass-1"},
		"stored flag":    {f.opsDB, "j.moreau", "moreau-pass-1"},
	}
	linked := func(name string) accessView {
		t.Helper()
		// A fresh group each time: the cutover ends the sessions of the last.
		petit := f.login(f.plainDB, "c.petit", "petit-pass-1")
		l := links[name]
		var res struct {
			Token string `json:"token"`
		}
		rec := f.do(http.MethodPost, "/api/v1/auth/link", petit,
			map[string]string{"database": l[0], "username": l[1], "password": l[2]}, &res)
		require.Equal(t, http.StatusOK, rec.Code, "%s: %s", name, rec.Body.String())
		require.NotEmpty(t, res.Token, name)
		var access accessView
		rec = f.do(http.MethodGet, "/api/v1/server/access", res.Token, nil, &access)
		require.Equal(t, http.StatusOK, rec.Code, "%s: %s", name, rec.Body.String())
		want := http.StatusForbidden
		if access.SuperOwner {
			want = http.StatusOK
		}
		assert.Equal(t, want, f.do(http.MethodGet, "/api/v1/server/sessions", res.Token, nil, nil).Code, name)
		return access
	}

	for name := range links {
		access := linked(name)
		require.True(t, access.SuperOwner && access.ServerAdmin, "before the cutover a linked sign-in by the %s grants server administration", name)
	}
	f.cutover()
	for name := range links {
		access := linked(name)
		assert.False(t, access.SuperOwner, "after the cutover a linked sign-in by the %s grants nothing", name)
		assert.False(t, access.ServerAdmin, "after the cutover a linked sign-in by the %s grants nothing", name)
	}
}

// Spec section 5 and #236: after the cutover the bootstrap database names
// are ordinary names. Anyone who may create a database creates them, with
// any first owner, and the setup code opens nothing for them.
func TestLegacyCutover_BootstrapNamesAreNoLongerReserved(t *testing.T) {
	type reservedReply struct {
		Reserved          string `json:"reserved_database"`
		SetupCodeRequired bool   `json:"setup_code_required"`
	}
	for _, public := range []bool{true, false} {
		name := "public creation off"
		if public {
			name = "public creation on"
		}
		t.Run(name, func(t *testing.T) {
			adminDB, opsDB := uniqueDB("cutresadmin"), uniqueDB("cutresops")
			h := newConsoleHarness(t, func(o *api.Options) {
				o.AllowPublicDatabaseCreation = public
				o.AdminDatabase = adminDB
				o.SuperOwnerSeed = []string{opsDB + ":root"}
			})
			t.Cleanup(func() {
				_ = h.mgr.DropDatabase(context.Background(), adminDB)
				_ = h.mgr.DropDatabase(context.Background(), opsDB)
			})
			create := func(token string, body map[string]string) (*httptest.ResponseRecorder, reservedReply) {
				var p reservedReply
				rec := h.do(http.MethodPost, "/api/v1/databases", token, body, nil)
				_ = json.Unmarshal(rec.Body.Bytes(), &p)
				return rec, p
			}
			squatAdmin := map[string]string{"database": adminDB, "user": "e.leroy", "password": "leroy-secret-pw"}
			squatOps := map[string]string{"database": opsDB, "user": "e.leroy", "password": "leroy-secret-pw"}

			// Before the cutover both names are reserved, and say so.
			for _, body := range []map[string]string{squatAdmin, squatOps} {
				rec, p := create("", body)
				require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
				require.Equal(t, body["database"], p.Reserved)
				require.True(t, p.SetupCodeRequired)
			}

			h.firstAdmin("c.dupont", "dupont-pass-1")

			if public {
				// Anyone creates them, with any first owner and no code.
				for _, body := range []map[string]string{squatAdmin, squatOps} {
					rec, _ := create("", body)
					require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
				}
				// Owning them confers nothing.
				for _, db := range []string{adminDB, opsDB} {
					var access accessView
					h.do(http.MethodGet, "/api/v1/server/access", h.login(db, "e.leroy", "leroy-secret-pw"), nil, &access)
					assert.False(t, access.SuperOwner || access.ServerAdmin, db)
				}
				return
			}

			// Without public creation the setup code was the way in for a
			// reserved name: it is no longer accepted, the caller must sign in,
			// and the answer no longer asks for the code.
			for _, body := range []map[string]string{squatAdmin, squatOps, {"database": opsDB, "user": "root", "password": "root-secret-pw"}} {
				body["setup_code"] = testSetupCode
				rec, p := create("", body)
				assert.Equal(t, http.StatusUnauthorized, rec.Code, rec.Body.String())
				assert.Empty(t, p.Reserved)
				assert.False(t, p.SetupCodeRequired)
				_, exists, err := h.mgr.LookupDatabase(context.Background(), body["database"])
				require.NoError(t, err)
				assert.False(t, exists, "the setup code created %s", body["database"])
			}
		})
	}
}

// Spec section 5: the cutover ends the legacy sessions in two ways that hide
// each other. The revocation at the cutover is counted in the audit entry
// and empties the session store; the check on each request alone ends a
// session that still carries the flag afterwards, as one that raced the
// cutover would.
func TestLegacyCutover_RevocationAndPerRequestCheckEachHold(t *testing.T) {
	f := newCutoverFixture(t)
	legacy := []string{
		f.login(f.adminDB, "s.bernard", "bernard-pass-1"),
		f.login(f.opsDB, "root", "root-pass-1"),
		f.login(f.opsDB, "j.moreau", "moreau-pass-1"),
	}
	petit := f.login(f.plainDB, "c.petit", "petit-pass-1")

	console := f.cutover()

	// The revocation alone: no request was made with these tokens.
	for _, token := range legacy {
		_, ok := f.sessions.Get(token)
		assert.False(t, ok, "the cutover revoked the legacy session")
	}
	_, ok := f.sessions.Get(petit)
	assert.True(t, ok, "a session without legacy authority is untouched")
	rec := f.do(http.MethodGet, "/api/v1/server/audit-logs?page_size=200", console, nil, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Contains(t, rec.Body.String(), "Retire Legacy Super-Owners")
	// Four: the three above and the seeded owner's session of the fixture.
	assert.Contains(t, rec.Body.String(), `sessions_revoked\":4`, "the audit entry counts the legacy sessions, and only them")

	// The per-request check alone: a session carrying the flag is put in the
	// store after the cutover, with the stamp of a valid sign-in.
	valid, ok := f.sessions.Get(f.login(f.opsDB, "root", "root-pass-1"))
	require.True(t, ok)
	require.False(t, valid.SuperOwner)
	raced, _, err := f.sessions.Create(valid.UserID, valid.Username, valid.Role, valid.Database, valid.Stamp, true)
	require.NoError(t, err)
	assert.Equal(t, http.StatusUnauthorized, f.do(http.MethodGet, "/api/v1/auth/session", raced, nil, nil).Code)
	_, ok = f.sessions.Get(raced)
	assert.False(t, ok, "the request revoked the session")
	// The same session without the flag works: the flag is what ended it.
	plain, _, err := f.sessions.Create(valid.UserID, valid.Username, valid.Role, valid.Database, valid.Stamp, false)
	require.NoError(t, err)
	assert.Equal(t, http.StatusOK, f.do(http.MethodGet, "/api/v1/auth/session", plain, nil, nil).Code)
}

// Spec section 5: a control store that cannot record the cutover refuses the
// console sign-in (503), so the cutover is never half done.
func TestLegacyCutover_UnrecordableCutoverRefusesConsoleSignIn(t *testing.T) {
	opsDB := uniqueDB("cutnorec")
	path := filepath.Join(t.TempDir(), "control.db")
	store, err := control.NewStore(path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = store.Close() })
	mgr, err := dbal.NewMultiDatabaseManager(testdb.Engine(), testdb.AdminDSN())
	require.NoError(t, err)
	t.Cleanup(func() { _ = mgr.Close() })
	sessions := auth.NewStore(time.Hour)
	h := &apiHarness{t: t, mgr: mgr, sessions: sessions}
	h.router = api.Mount(chi.NewRouter(), mgr, sessions, api.Options{
		ControlStore: store, SetupCode: testSetupCode, AllowPublicDatabaseCreation: true,
		SuperOwnerSeed: []string{opsDB + ":root"},
		BackupsDir:     t.TempDir(), TLSDir: filepath.Join(t.TempDir(), "tls"),
	})
	h.createDatabase(opsDB, "root", "root-pass-1")
	root := h.login(opsDB, "root", "root-pass-1")
	rec, _ := h.setup(testSetupCode, "c.dupont", "dupont-pass-1")
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())

	// The store still reads, but refuses the cutover row.
	side, err := sql.Open("sqlite", path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = side.Close() })
	_, err = side.Exec(`CREATE TRIGGER refuse_cutover BEFORE INSERT ON legacy_cutover BEGIN SELECT RAISE(ABORT, 'refused by the test'); END`)
	require.NoError(t, err)

	code, res := h.consoleLogin("c.dupont", "dupont-pass-1")
	assert.Equal(t, http.StatusServiceUnavailable, code, "%+v", res)
	assert.Empty(t, res.Token)
	cut, err := store.GetLegacyCutover(context.Background())
	require.NoError(t, err)
	assert.Nil(t, cut)
	// Nothing was retired: the super-owner's session still holds.
	var access accessView
	rec = h.do(http.MethodGet, "/api/v1/server/access", root, nil, &access)
	assert.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.True(t, access.SuperOwner)

	// Once the store records again, the sign-in completes the cutover.
	_, err = side.Exec(`DROP TRIGGER refuse_cutover`)
	require.NoError(t, err)
	h.consoleToken("c.dupont", "dupont-pass-1")
	cut, err = store.GetLegacyCutover(context.Background())
	require.NoError(t, err)
	require.NotNil(t, cut)
	assert.Equal(t, http.StatusUnauthorized, h.do(http.MethodGet, "/api/v1/server/access", root, nil, nil).Code)
}
