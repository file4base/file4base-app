package api_test

import (
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/file4base/file4base-app/server/internal/api"
	"github.com/file4base/file4base-app/server/internal/fmdapi"
)

// Spec 1.2 and 3.4: where a server account reaches a database, its name is
// the server account's there. The direct sign-in answers name_collision; a
// linked sign-in, the credentials that authorise a drop and the Data API
// sign-in refuse the name too, rather than sign in the database account of
// that name in its place. Elsewhere the database account signs in as before.
func TestServerAccountName_OtherSignInsRefuseTheDatabaseAccount(t *testing.T) {
	requireServerAccountSignIn(t)
	shop := uniqueDB("shop")
	s := newServerToolsHarnessWith(t, true, func(o *api.Options) {
		o.DataAPI = &fmdapi.Config{Databases: []fmdapi.DatabaseAlias{{Name: shop, Database: shop}}}
	})
	s.createDatabase(shop, "carol", "carol-pass-1")
	dataAPISignIn := func() int {
		req := httptest.NewRequest(http.MethodPost, "/fmi/data/vLatest/databases/"+shop+"/sessions", strings.NewReader(`{}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte("carol:carol-pass-1")))
		rec := httptest.NewRecorder()
		s.router.ServeHTTP(rec, req)
		return rec.Code
	}
	link := func() *httptest.ResponseRecorder {
		return s.do(http.MethodPost, "/api/v1/auth/link", s.bobToken,
			map[string]string{"database": s.aliceDB, "username": "alice", "password": "alice-pass-1"}, nil)
	}
	rec := s.do(http.MethodPost, "/api/v1/file-references", s.bobToken,
		map[string]interface{}{"name": "Alice", "database": s.aliceDB}, nil)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())

	// Before any server account of those names, both database accounts sign in.
	require.Equal(t, http.StatusOK, dataAPISignIn())
	require.Equal(t, http.StatusOK, link().Code)

	createServerAccount(t, s, map[string]interface{}{
		"name": "alice", "password": "server-alice-1", "databases": []string{s.aliceDB},
	})
	createServerAccount(t, s, map[string]interface{}{
		"name": "carol", "password": "server-carol-1", "databases": []string{shop},
	})

	var problem struct {
		Code string `json:"code"`
	}
	rec = s.do(http.MethodPost, "/api/v1/auth/link", s.bobToken,
		map[string]string{"database": s.aliceDB, "username": "alice", "password": "alice-pass-1"}, &problem)
	assert.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())
	assert.Equal(t, "name_collision", problem.Code)

	rec = s.do(http.MethodDelete, "/api/v1/databases/"+s.aliceDB, s.bobToken,
		map[string]string{"username": "alice", "password": "alice-pass-1"}, nil)
	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())

	assert.Equal(t, http.StatusUnauthorized, dataAPISignIn())

	// Out of the server account's scope, the database account is back.
	rec = s.do(http.MethodPut, "/api/v1/server/accounts/carol/scope", s.adminToken,
		map[string]interface{}{"databases": []string{s.bobDB}}, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, http.StatusOK, dataAPISignIn())
}
