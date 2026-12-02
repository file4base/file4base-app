package api_test

import (
	"net/http"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// serverAccountView is the part of a server account the API answers.
type serverAccountView struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	Active   bool     `json:"active"`
	Roles    []string `json:"roles"`
	Revision int64    `json:"revision"`
}

type grantView struct {
	Database string `json:"database"`
	Level    string `json:"level"`
	Paths    struct {
		Client  bool   `json:"client"`
		DataAPI string `json:"data_api"`
	} `json:"paths"`
	Export    bool `json:"export"`
	Design    bool `json:"design"`
	Inherited bool `json:"inherited"`
}

type reservedReply struct {
	Type           string   `json:"type"`
	Status         int      `json:"status"`
	Code           string   `json:"code"`
	ReservedFields []string `json:"reserved_fields"`
}

func TestServerAccountsAPI_SuperOwnerManagesAccounts(t *testing.T) {
	// The owner of the admin database is an effective super-owner here.
	s := newServerToolsHarness(t, true)

	var created serverAccountView
	rec := s.do(http.MethodPost, "/api/v1/server/accounts", s.adminToken, map[string]interface{}{
		"name": "Clerk", "password": "clerk-pass-1",
	}, &created)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	assert.NotContains(t, rec.Body.String(), "clerk-pass-1", "a password is never answered")
	assert.NotContains(t, rec.Body.String(), "password_hash")
	assert.Len(t, created.ID, 32)
	assert.Empty(t, created.Roles, "a new account has no roles")
	assert.True(t, created.Active)
	assert.Equal(t, `"`+strconv.FormatInt(created.Revision, 10)+`"`, rec.Header().Get("ETag"))
	path := "/api/v1/server/accounts/" + created.ID

	var grants struct {
		Data []grantView `json:"data"`
	}
	rec = s.do(http.MethodGet, path+"/grants", s.adminToken, nil, &grants)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Empty(t, grants.Data, "and no grants")

	var list struct {
		Data       []serverAccountView `json:"data"`
		Pagination struct {
			TotalCount int `json:"total_count"`
		} `json:"pagination"`
	}
	rec = s.do(http.MethodGet, "/api/v1/server/accounts?q=cle&filter[active]=true", s.adminToken, nil, &list)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Len(t, list.Data, 1)
	assert.Equal(t, 1, list.Pagination.TotalCount)

	// Rename and disable, with If-Match; a stale revision answers 412.
	var renamed serverAccountView
	rec = s.doWithHeaders(http.MethodPatch, path, s.adminToken, map[string]interface{}{"name": "Clerk2", "active": false},
		map[string]string{"If-Match": `"` + strconv.FormatInt(created.Revision, 10) + `"`}, &renamed)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, "Clerk2", renamed.Name)
	assert.False(t, renamed.Active)
	assert.Equal(t, created.ID, renamed.ID, "renaming keeps the id")
	rec = s.doWithHeaders(http.MethodPatch, path, s.adminToken, map[string]interface{}{"active": true},
		map[string]string{"If-Match": `"` + strconv.FormatInt(created.Revision, 10) + `"`}, nil)
	assert.Equal(t, http.StatusPreconditionFailed, rec.Code, rec.Body.String())

	rec = s.do(http.MethodPut, path+"/password", s.adminToken, map[string]string{"password": "clerk-pass-2"}, nil)
	assert.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.NotContains(t, rec.Body.String(), "clerk-pass-2")

	// The audit names the change, never the password.
	rec = s.do(http.MethodGet, "/api/v1/server/audit-logs", s.adminToken, nil, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), "server_access")
	assert.Contains(t, rec.Body.String(), "Set Server Account Password")
	assert.NotContains(t, rec.Body.String(), "clerk-pass")

	rec = s.do(http.MethodDelete, path, s.adminToken, nil, nil)
	assert.Equal(t, http.StatusNoContent, rec.Code, rec.Body.String())
	rec = s.do(http.MethodGet, path, s.adminToken, nil, nil)
	assert.Equal(t, http.StatusNotFound, rec.Code)
}

// Principle 1.3: a write that sets something not enforced yet answers 501 in
// the reserved problem shape and stores nothing; an unknown field is 422.
func TestServerAccountsAPI_ReservedAndUnknownFieldsAreNeverAccepted(t *testing.T) {
	s := newServerToolsHarness(t, true)
	var problem reservedReply
	rec := s.do(http.MethodPost, "/api/v1/server/accounts", s.adminToken, map[string]interface{}{
		"name": "delegate", "password": "delegate-pass-1", "roles": []string{"manage_accounts"},
	}, &problem)
	require.Equal(t, http.StatusNotImplemented, rec.Code, rec.Body.String())
	assert.Equal(t, "https://file4base.org/errors/reserved", problem.Type)
	assert.Equal(t, "reserved", problem.Code)
	assert.Equal(t, []string{"roles.manage_accounts"}, problem.ReservedFields)

	for _, body := range []map[string]interface{}{
		{"name": "x", "password": "x-pass-1", "auth_method": "directory"},
		{"name": "x", "password": "x-pass-1", "mfa": map[string]bool{"enabled": true}},
	} {
		rec = s.do(http.MethodPost, "/api/v1/server/accounts", s.adminToken, body, nil)
		assert.Equal(t, http.StatusNotImplemented, rec.Code, rec.Body.String())
	}
	// The #189/#190 shape is refused, not silently ignored.
	rec = s.do(http.MethodPost, "/api/v1/server/accounts", s.adminToken, map[string]interface{}{
		"name": "x", "password": "x-pass-1", "all_databases": true,
	}, nil)
	assert.Equal(t, http.StatusUnprocessableEntity, rec.Code, rec.Body.String())
	rec = s.do(http.MethodGet, "/api/v1/server/accounts?filter[name]=x", s.adminToken, nil, nil)
	assert.Contains(t, rec.Body.String(), `"total_count":0`, "nothing was stored")

	id := createServerAccount(t, s, map[string]interface{}{"name": "clerk", "password": "clerk-pass-1"})
	grants := "/api/v1/server/accounts/" + id + "/grants/"
	for field, body := range map[string]map[string]interface{}{
		"paths.data_api": {"level": "read_only", "paths": map[string]string{"data_api": "ro"}},
		"paths.odata":    {"level": "read_only", "paths": map[string]string{"odata": "ro"}},
		"run_scripts":    {"level": "read_only", "run_scripts": true},
		"tables":         {"level": "read_only", "tables": map[string]interface{}{"t1": map[string]string{"access": "none"}}},
	} {
		var p reservedReply
		rec = s.do(http.MethodPut, grants+s.aliceDB, s.adminToken, body, &p)
		require.Equal(t, http.StatusNotImplemented, rec.Code, rec.Body.String())
		assert.Equal(t, []string{field}, p.ReservedFields)
	}
	// Reserved fields at their default are accepted, so a client can send back what it read.
	rec = s.do(http.MethodPut, grants+s.aliceDB, s.adminToken, map[string]interface{}{
		"level": "read_only", "paths": map[string]interface{}{"client": true, "data_api": "off", "odata": "off"},
		"run_scripts": false, "inherited": false,
	}, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	// Invalid grants are 422.
	for _, body := range []map[string]interface{}{
		{"level": "read_only", "design": true},
		{"level": "owner"},
		{"level": "read_only", "databases": []string{s.aliceDB}},
	} {
		rec = s.do(http.MethodPut, grants+s.aliceDB, s.adminToken, body, nil)
		assert.Equal(t, http.StatusUnprocessableEntity, rec.Code, rec.Body.String())
	}
	rec = s.do(http.MethodPut, grants+"nowhere", s.adminToken, map[string]interface{}{"level": "read_only"}, nil)
	assert.Equal(t, http.StatusUnprocessableEntity, rec.Code, rec.Body.String())

	// Groups are reserved: reads are empty, writes 501.
	rec = s.do(http.MethodGet, "/api/v1/server/groups/g1/grants", s.adminToken, nil, nil)
	assert.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	rec = s.do(http.MethodPut, "/api/v1/server/groups/g1/grants/"+s.aliceDB, s.adminToken, map[string]string{"level": "read_only"}, nil)
	assert.Equal(t, http.StatusNotImplemented, rec.Code, rec.Body.String())
}

func TestServerAccountsAPI_LastAdministratorIsProtected(t *testing.T) {
	s := newServerToolsHarness(t, true)
	path := "/api/v1/server/accounts/" + createServerAccount(t, s, map[string]interface{}{
		"name": "root2", "password": "root2-pass-1", "super_owner": true, "all_databases": true,
	})
	var problem struct {
		Code string `json:"code"`
	}
	rec := s.do(http.MethodPatch, path, s.adminToken, map[string]bool{"active": false}, &problem)
	assert.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())
	assert.Equal(t, "last_administrator", problem.Code)
	rec = s.do(http.MethodPut, path+"/roles", s.adminToken, map[string]interface{}{"roles": []string{}}, nil)
	assert.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())
	rec = s.do(http.MethodDelete, path, s.adminToken, nil, nil)
	assert.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())
}

func TestServerAccountsAPI_OnlySuperOwnersReach(t *testing.T) {
	s := newServerToolsHarness(t, true)
	id := createServerAccount(t, s, map[string]interface{}{"name": "clerk", "password": "clerk-pass-1"})

	// An ordinary owner of one database is not a super-owner: no read and
	// no write of accounts or grants.
	for _, c := range []struct{ method, path string }{
		{http.MethodGet, "/api/v1/server/accounts"},
		{http.MethodPost, "/api/v1/server/accounts"},
		{http.MethodGet, "/api/v1/server/accounts/" + id + "/grants"},
		{http.MethodPut, "/api/v1/server/accounts/" + id + "/grants/%2A"},
		{http.MethodGet, "/api/v1/server/access/matrix"},
		{http.MethodGet, "/api/v1/server/access/effective?account=" + id + "&database=" + s.bobDB},
		{http.MethodPost, "/api/v1/server/grants/batch"},
		{http.MethodGet, "/api/v1/server/access-model"},
	} {
		rec := s.do(c.method, c.path, s.aliceToken, map[string]interface{}{"level": "full"}, nil)
		assert.Equal(t, http.StatusForbidden, rec.Code, c.method+" "+c.path)
	}
}

func TestServerAccountsAPI_GrantsAndOverview(t *testing.T) {
	s := newServerToolsHarness(t, true)
	ann := createServerAccount(t, s, map[string]interface{}{"name": "ann", "password": "ann-pass-1"})
	ben := createServerAccount(t, s, map[string]interface{}{"name": "ben", "password": "ben-pass-1"})
	annPath := "/api/v1/server/accounts/" + ann

	// The default grant, addressed as %2A, and a narrower one for aliceDB.
	rec := s.do(http.MethodPut, annPath+"/grants/%2A", s.adminToken, legacyGrant("user", "*"), nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	rec = s.do(http.MethodPut, annPath+"/grants/"+s.aliceDB, s.adminToken, map[string]interface{}{
		"level": "read_only", "paths": map[string]bool{"client": true},
	}, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	var grants struct {
		Data []grantView `json:"data"`
	}
	rec = s.do(http.MethodGet, annPath+"/grants", s.adminToken, nil, &grants)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Len(t, grants.Data, 2)
	assert.Equal(t, "*", grants.Data[0].Database, "* first")
	rec = s.do(http.MethodGet, annPath+"/grants?filter[differs_from_default]=true", s.adminToken, nil, &grants)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Len(t, grants.Data, 1)
	assert.Equal(t, s.aliceDB, grants.Data[0].Database)

	var cell struct {
		Access struct {
			Level  string `json:"level"`
			Source string `json:"source"`
		} `json:"access"`
		Sources []grantView `json:"sources"`
	}
	rec = s.do(http.MethodGet, "/api/v1/server/access/effective?account="+ann+"&database="+s.bobDB, s.adminToken, nil, &cell)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, "read_write", cell.Access.Level)
	assert.Equal(t, "*", cell.Access.Source)
	require.Len(t, cell.Sources, 1)
	assert.True(t, cell.Sources[0].Inherited)

	var who struct {
		Data []struct {
			Account struct {
				Name string `json:"name"`
			} `json:"account"`
		} `json:"data"`
	}
	rec = s.do(http.MethodGet, "/api/v1/server/databases/"+s.aliceDB+"/access?filter[min_level]=read_only", s.adminToken, nil, &who)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Len(t, who.Data, 1, "ben has no grant")
	assert.Equal(t, "ann", who.Data[0].Account.Name)

	var dbGrants struct {
		Data []grantView `json:"data"`
	}
	rec = s.do(http.MethodGet, "/api/v1/server/databases/"+s.bobDB+"/grants", s.adminToken, nil, &dbGrants)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Len(t, dbGrants.Data, 1)
	assert.True(t, dbGrants.Data[0].Inherited)

	// A batch is all or nothing.
	ro := map[string]interface{}{"level": "read_only", "paths": map[string]bool{"client": true}}
	change := func(id, db string, grant interface{}) map[string]interface{} {
		return map[string]interface{}{"principal": map[string]string{"type": "account", "id": id}, "database": db, "grant": grant}
	}
	rec = s.do(http.MethodPost, "/api/v1/server/grants/batch", s.adminToken, map[string]interface{}{"changes": []interface{}{
		change(ben, s.aliceDB, ro), change(ben, s.bobDB, map[string]interface{}{"level": "read_only", "run_scripts": true}),
	}}, nil)
	require.Equal(t, http.StatusNotImplemented, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), "changes[1].run_scripts")
	rec = s.do(http.MethodGet, "/api/v1/server/accounts/"+ben+"/grants", s.adminToken, nil, &grants)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Empty(t, grants.Data, "nothing of a refused batch is stored")

	rec = s.do(http.MethodPost, "/api/v1/server/grants/batch", s.adminToken, map[string]interface{}{"changes": []interface{}{
		change(ben, s.aliceDB, ro), change(ann, s.aliceDB, nil),
	}}, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	var matrix struct {
		Data []struct {
			Database string `json:"database"`
			Cells    map[string]struct {
				Level              string `json:"level"`
				DiffersFromDefault bool   `json:"differs_from_default"`
			} `json:"cells"`
		} `json:"data"`
		Accounts []struct {
			ID string `json:"id"`
		} `json:"accounts"`
	}
	rec = s.do(http.MethodGet, "/api/v1/server/access/matrix?accounts="+ann+","+ben+"&q="+s.aliceDB, s.adminToken, nil, &matrix)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Len(t, matrix.Accounts, 2)
	require.Len(t, matrix.Data, 1)
	assert.Equal(t, "read_write", matrix.Data[0].Cells[ann].Level, "ann's deleted grant fell back to *")
	assert.Equal(t, "read_only", matrix.Data[0].Cells[ben].Level)
	assert.True(t, matrix.Data[0].Cells[ben].DiffersFromDefault)

	rec = s.do(http.MethodGet, "/api/v1/server/access-model", s.adminToken, nil, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), `"paths.data_api":"reserved"`)
}
