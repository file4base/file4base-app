package api_test

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/stretchr/testify/require"
)

// legacyGrant is the grant the role of a #189/#190 account maps to (spec 5).
func legacyGrant(role, database string) map[string]interface{} {
	g := map[string]interface{}{
		"database": database, "level": "read_write", "paths": map[string]interface{}{"client": true},
		"export": true, "import": true,
	}
	switch role {
	case "owner":
		g["level"] = "full"
	case "admin":
		g["design"] = true
	}
	return g
}

// legacyGrants turns a test body in the #189/#190 shape (role,
// all_databases, databases) into the grant set it maps to.
func legacyGrants(body map[string]interface{}) []map[string]interface{} {
	role, _ := body["role"].(string)
	var out []map[string]interface{}
	if all, _ := body["all_databases"].(bool); all {
		out = append(out, legacyGrant(role, "*"))
	}
	if dbs, ok := body["databases"].([]string); ok {
		for _, db := range dbs {
			out = append(out, legacyGrant(role, db))
		}
	}
	return out
}

// createServerAccount creates a server account from a test body in the
// #189/#190 shape (name, password, role, super_owner, all_databases,
// databases), through the accounts and grants API, and returns its id.
func createServerAccount(t *testing.T, s *serverToolsHarness, body map[string]interface{}) string {
	t.Helper()
	create := map[string]interface{}{"name": body["name"], "password": body["password"]}
	if super, _ := body["super_owner"].(bool); super {
		create["roles"] = []string{"administer_server"}
	}
	var acc struct {
		ID string `json:"id"`
	}
	rec := s.do(http.MethodPost, "/api/v1/server/accounts", s.adminToken, create, &acc)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	if grants := legacyGrants(body); len(grants) > 0 {
		rec = s.do(http.MethodPut, "/api/v1/server/accounts/"+acc.ID+"/grants", s.adminToken,
			map[string]interface{}{"grants": grants}, nil)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	}
	return acc.ID
}

// accountPath is the path of the server account of this name.
func accountPath(t *testing.T, s *serverToolsHarness, name string) string {
	t.Helper()
	var list struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	rec := s.do(http.MethodGet, "/api/v1/server/accounts?filter[name]="+url.QueryEscape(name), s.adminToken, nil, &list)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Len(t, list.Data, 1, "server account %q", name)
	return "/api/v1/server/accounts/" + list.Data[0].ID
}

// setScope replaces an account's grants by the scope of a #189/#190 body
// (all_databases or databases), as a user.
func setScope(t *testing.T, s *serverToolsHarness, name string, body map[string]interface{}) *httptest.ResponseRecorder {
	t.Helper()
	grants := legacyGrants(body)
	if grants == nil {
		grants = []map[string]interface{}{}
	}
	return s.do(http.MethodPut, accountPath(t, s, name)+"/grants", s.adminToken,
		map[string]interface{}{"grants": grants}, nil)
}

// setActive enables or disables an account.
func setActive(t *testing.T, s *serverToolsHarness, name string, active bool) {
	t.Helper()
	rec := s.do(http.MethodPatch, accountPath(t, s, name), s.adminToken, map[string]bool{"active": active}, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
}
