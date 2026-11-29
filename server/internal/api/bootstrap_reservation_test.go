package api_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/file4base/file4base-app/server/internal/api"
)

type reservedProblem struct {
	Detail            string `json:"detail"`
	ReservedDatabase  string `json:"reserved_database"`
	SetupCodeRequired bool   `json:"setup_code_required"`
}

// The databases whose owners become server administrators cannot be taken
// by whoever creates them first (#236): only a super-owner, or the operator
// with the setup code, may create, clone or migrate into them.
func TestBootstrap_ReservedDatabasesNeedSuperOwnerOrSetupCode(t *testing.T) {
	opsDB, spareDB, adminDB, otherDB := uniqueDB("f4b_ops"), uniqueDB("f4b_spare"), uniqueDB("f4b_adm"), uniqueDB("f4b_other")
	h := newAPIHarness(t, api.Options{
		AllowPublicDatabaseCreation: true,
		AdminDatabase:               adminDB,
		SuperOwnerSeed:              []string{opsDB + ":root", spareDB + ":deputy"},
	})
	h.createDatabase(otherDB, "mallory", "mallory-secret-pw")
	mallory := h.login(otherDB, "mallory", "mallory-secret-pw")
	ctx := context.Background()
	exists := func(db string) bool {
		_, ok, err := h.mgr.LookupDatabase(ctx, db)
		require.NoError(t, err)
		return ok
	}
	create := func(token string, body map[string]string) (int, reservedProblem) {
		var p reservedProblem
		rec := h.do(http.MethodPost, "/api/v1/databases", token, body, &p)
		if rec.Code == http.StatusCreated {
			t.Cleanup(func() { _ = h.mgr.DropDatabase(ctx, body["database"]) })
		}
		return rec.Code, p
	}

	for _, db := range []string{opsDB, adminDB} {
		// Anonymous, then an owner of another database: refused, nothing created.
		for _, token := range []string{"", mallory} {
			code, p := create(token, map[string]string{"database": db, "user": "root", "password": "squatter-secret-pw"})
			assert.Equal(t, http.StatusForbidden, code, db)
			assert.Equal(t, db, p.ReservedDatabase)
			assert.True(t, p.SetupCodeRequired)
			assert.Contains(t, p.Detail, "setup code")
		}
		code, p := create("", map[string]string{"database": db, "user": "root", "password": "squatter-secret-pw", "setup_code": "WRONG-CODE"})
		assert.Equal(t, http.StatusForbidden, code)
		assert.Contains(t, p.Detail, "not valid")

		// Clone and migration into it, by an owner of another database or anonymously.
		var cp reservedProblem
		rec := h.do(http.MethodPost, "/api/v1/solutions/clone", mallory,
			map[string]string{"target_database": db, "owner_user": "root", "owner_password": "squatter-secret-pw"}, &cp)
		assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
		assert.False(t, cp.SetupCodeRequired, "clone takes no setup code")
		for _, token := range []string{"", mallory} {
			rec = h.do(http.MethodPost, "/api/v1/solutions/migrate/apply", token,
				map[string]string{"design_xml": "<FMSaveAsXML/>", "target_database": db, "owner_user": "root", "owner_password": "squatter-secret-pw"}, nil)
			assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
		}
		assert.False(t, exists(db), "%s was not created", db)
	}

	// With the code, a seeded database must get its seeded owner, or nobody
	// could create that super-owner account afterwards.
	code, _ := create("", map[string]string{"database": opsDB, "user": "admin", "password": "admin-secret-pw", "setup_code": testSetupCode})
	assert.Equal(t, http.StatusUnprocessableEntity, code)
	rec := h.do(http.MethodPost, "/api/v1/solutions/migrate/apply", "",
		map[string]string{"design_xml": "<FMSaveAsXML/>", "target_database": opsDB, "owner_user": "admin", "owner_password": "admin-secret-pw", "setup_code": testSetupCode}, nil)
	assert.Equal(t, http.StatusUnprocessableEntity, rec.Code, rec.Body.String())
	assert.False(t, exists(opsDB))

	// The operator creates the seeded database with the setup code, typed in
	// any case and grouping; its seeded owner signs in as a super-owner.
	code, _ = create("", map[string]string{"database": opsDB, "user": "root", "password": "root-secret-pw", "setup_code": " test-setup-code0236 "})
	require.Equal(t, http.StatusCreated, code)
	root := h.login(opsDB, "root", "root-secret-pw")
	var access accessView
	h.do(http.MethodGet, "/api/v1/server/access", root, nil, &access)
	assert.True(t, access.SuperOwner)

	// A super-owner needs no code, for creation as for clone.
	code, _ = create(root, map[string]string{"database": adminDB, "user": "admin", "password": "admin-secret-pw"})
	assert.Equal(t, http.StatusCreated, code)
	rec = h.do(http.MethodPost, "/api/v1/solutions/clone", root,
		map[string]string{"target_database": spareDB, "owner_user": "deputy", "owner_password": "deputy-secret-pw"}, nil)
	assert.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	if rec.Code == http.StatusCreated {
		t.Cleanup(func() { _ = h.mgr.DropDatabase(ctx, spareDB) })
	}

	// Other names are not affected.
	code, _ = create("", map[string]string{"database": uniqueDB("f4b_free"), "user": "eve", "password": "eve-secret-pw"})
	assert.Equal(t, http.StatusCreated, code)
}

// Without public database creation (the default, #202), nobody can sign in on
// a fresh server, so the setup code alone lets the operator create a reserved
// database (#236): this is the README's First solution, with no setting to
// toggle and no restart.
func TestBootstrap_SetupCodeWithoutPublicCreation(t *testing.T) {
	adminDB, mainDB := uniqueDB("f4b_adm"), uniqueDB("f4b_main")
	h := newAPIHarness(t, api.Options{AllowPublicDatabaseCreation: false, AdminDatabase: adminDB, SuperOwnerSeed: []string{mainDB + ":admin"}})
	body := map[string]string{"database": mainDB, "user": "admin", "password": "admin-secret-pw"}

	// Without the code, a reserved name answers 403 setup_code_required, so
	// that the New Database dialog asks for the code.
	var p reservedProblem
	rec := h.do(http.MethodPost, "/api/v1/databases", "", body, &p)
	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	assert.True(t, p.SetupCodeRequired)
	assert.Equal(t, mainDB, p.ReservedDatabase)
	body["setup_code"] = "WRONG-CODE-0000-0000"
	rec = h.do(http.MethodPost, "/api/v1/databases", "", body, &p)
	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	assert.Contains(t, p.Detail, "not valid")
	free := uniqueDB("f4b_free")
	rec = h.do(http.MethodPost, "/api/v1/databases", "",
		map[string]string{"database": free, "user": "eve", "password": "eve-secret-pw", "setup_code": testSetupCode}, nil)
	assert.Equal(t, http.StatusUnauthorized, rec.Code, "the code opens only the reserved names")
	assert.Contains(t, rec.Body.String(), "setup code")

	body["setup_code"] = testSetupCode
	rec = h.do(http.MethodPost, "/api/v1/databases", "", body, nil)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	t.Cleanup(func() { _ = h.mgr.DropDatabase(context.Background(), mainDB) })
	admin := h.login(mainDB, "admin", "admin-secret-pw")
	var access accessView
	h.do(http.MethodGet, "/api/v1/server/access", admin, nil, &access)
	assert.True(t, access.SuperOwner, "the seeded first owner is a super-owner")

	// The deprecated admin database works the same way.
	rec = h.do(http.MethodPost, "/api/v1/databases", "",
		map[string]string{"database": adminDB, "user": "root", "password": "root-secret-pw", "setup_code": testSetupCode}, nil)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	t.Cleanup(func() { _ = h.mgr.DropDatabase(context.Background(), adminDB) })
	access = accessView{}
	h.do(http.MethodGet, "/api/v1/server/access", h.login(adminDB, "root", "root-secret-pw"), nil, &access)
	assert.True(t, access.ServerAdmin)

	// The next solutions come from the signed-in owner.
	rec = h.do(http.MethodPost, "/api/v1/databases", admin, map[string]string{"database": free, "user": "eve", "password": "eve-secret-pw"}, nil)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	t.Cleanup(func() { _ = h.mgr.DropDatabase(context.Background(), free) })
}
