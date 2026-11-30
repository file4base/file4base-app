package api_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type withWarnings struct {
	Warnings []struct {
		Code     string `json:"code"`
		Database string `json:"database"`
		Detail   string `json:"detail"`
	} `json:"warnings"`
}

func (w withWarnings) databases() []string {
	out := []string{}
	for _, x := range w.Warnings {
		if x.Code == "name_collision" {
			out = append(out, x.Database)
		}
	}
	return out
}

// Mario's second point on #189: a server account and a database account of
// the same name in one database are never resolved silently. Creating or
// rescoping the server account warns for each database it reaches where the
// name is taken, and the sign-in there answers 409 name_collision.
func TestServerAccountCollisions_WarnedAtServerAccountCreation(t *testing.T) {
	requireServerAccountSignIn(t)
	s := newServerToolsHarness(t, true)

	id := createServerAccount(t, s, map[string]interface{}{"name": "Bob", "password": "server-bob-1"})
	grants := "/api/v1/server/accounts/" + id + "/grants"

	var created withWarnings
	rec := s.do(http.MethodPut, grants, s.adminToken, map[string]interface{}{
		"grants": legacyGrants(map[string]interface{}{"databases": []string{s.aliceDB, s.bobDB}}),
	}, &created)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, []string{s.bobDB}, created.databases(), "bob is a database account of bobDB only")

	var none withWarnings
	rec = s.do(http.MethodPut, grants, s.adminToken, map[string]interface{}{
		"grants": legacyGrants(map[string]interface{}{"databases": []string{s.aliceDB}}),
	}, &none)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Empty(t, none.databases())

	var all withWarnings
	rec = s.do(http.MethodPut, grants, s.adminToken, map[string]interface{}{
		"grants": legacyGrants(map[string]interface{}{"all_databases": true}),
	}, &all)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Contains(t, all.databases(), s.bobDB)
	assert.NotContains(t, all.databases(), s.aliceDB)

	var renamed withWarnings
	rec = s.do(http.MethodPatch, "/api/v1/server/accounts/"+id, s.adminToken, map[string]interface{}{"name": "BOB"}, &renamed)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Contains(t, renamed.databases(), s.bobDB, "a rename warns too")

	var problem struct {
		Code string `json:"code"`
	}
	rec = s.do(http.MethodPost, "/api/v1/auth/login", "", map[string]string{
		"database": s.bobDB, "username": "bob", "password": "server-bob-1",
	}, &problem)
	assert.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())
	assert.Equal(t, "name_collision", problem.Code)
}

// The same, from the other side: a database account created with the name of
// a server account that reaches the database is created, with a warning.
func TestServerAccountCollisions_WarnedAtDatabaseAccountCreation(t *testing.T) {
	requireServerAccountSignIn(t)
	s := newServerToolsHarness(t, true)
	createServerAccount(t, s, map[string]interface{}{
		"name": "clerk", "password": "clerk-pass-1", "databases": []string{s.aliceDB},
	})

	var warned withWarnings
	rec := s.do(http.MethodPost, "/api/v1/security/users", s.aliceToken,
		map[string]string{"username": "Clerk", "password": "local-pass-1", "role": "user"}, &warned)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	assert.Equal(t, []string{s.aliceDB}, warned.databases())

	var elsewhere withWarnings
	rec = s.do(http.MethodPost, "/api/v1/security/users", s.bobToken,
		map[string]string{"username": "clerk", "password": "local-pass-1", "role": "user"}, &elsewhere)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	assert.Empty(t, elsewhere.Warnings, "the server account does not reach bobDB")
}

// And at import (FileMaker migrations and solution files go through the same
// import): an account of the file with a server account's name is reported,
// and a server account's row is neither exported nor merged with a file's
// account.
func TestServerAccountCollisions_WarnedAtImport(t *testing.T) {
	requireServerAccountSignIn(t)
	s := newServerToolsHarness(t, true)
	// bobDB's file holds the database account bob.
	rec := s.do(http.MethodPost, "/api/v1/solutions/export", s.bobToken, map[string]interface{}{}, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	file := rec.Body.Bytes()

	createServerAccount(t, s, map[string]interface{}{
		"name": "bob", "password": "server-bob-1", "databases": []string{s.aliceDB},
	})
	var report struct {
		Warnings []string `json:"warnings"`
	}
	rec = s.postBytes("/api/v1/solutions/import", s.aliceToken, file, &report)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.True(t, containsWarning(report.Warnings, `"bob"`, "server account"), "%v", report.Warnings)

	// Once the server account has a row in a database, the file's bob is not
	// merged into it, and exporting that database does not carry it.
	createServerAccount(t, s, map[string]interface{}{
		"name": "carol", "password": "server-carol-1", "databases": []string{s.bobDB},
	})
	code, _ := signIn(t, s, s.bobDB, "carol", "server-carol-1")
	require.Equal(t, http.StatusOK, code)
	rec = s.do(http.MethodPost, "/api/v1/solutions/export", s.bobToken, map[string]interface{}{}, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.NotContains(t, rec.Body.String(), "carol", "a server account's row is not part of the solution file")

	// A file with a database account carol, imported into bobDB.
	rec = s.do(http.MethodPost, "/api/v1/security/users", s.aliceToken,
		map[string]string{"username": "carol", "password": "local-carol-1", "role": "owner"}, nil)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	rec = s.do(http.MethodPost, "/api/v1/solutions/export", s.aliceToken, map[string]interface{}{}, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	before := s.mirrorOf(s.bobDB, "carol")
	report.Warnings = nil
	rec = s.postBytes("/api/v1/solutions/import", s.bobToken, rec.Body.Bytes(), &report)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.True(t, containsWarning(report.Warnings, `"carol"`, "not imported"), "%v", report.Warnings)
	assert.Equal(t, before, s.mirrorOf(s.bobDB, "carol"), "the server account's row is untouched")
}

func containsWarning(warnings []string, parts ...string) bool {
	for _, w := range warnings {
		all := true
		for _, p := range parts {
			all = all && strings.Contains(w, p)
		}
		if all {
			return true
		}
	}
	return false
}
