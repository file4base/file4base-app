package api_test

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A refused sign-in on the server account path reads exactly as one on the
// database's own path, so that the reply does not tell which names are
// server accounts reaching the database.
func TestServerAccountLogin_RefusalReadsAsTheDatabaseOne(t *testing.T) {
	requireServerAccountSignIn(t)
	s := newServerToolsHarness(t, true)
	createServerAccount(t, s, map[string]interface{}{
		"name": "clerk", "password": "clerk-pass-1", "databases": []string{s.aliceDB},
	})
	refusal := func(username, password string) (int, string) {
		var problem struct {
			Title  string `json:"title"`
			Detail string `json:"detail"`
		}
		rec := s.do(http.MethodPost, "/api/v1/auth/login", "", map[string]string{
			"database": s.aliceDB, "username": username, "password": password,
		}, &problem)
		return rec.Code, problem.Title + ": " + problem.Detail
	}
	for _, password := range []string{"wrong-pass-1", ""} {
		serverCode, server := refusal("clerk", password)
		databaseCode, database := refusal("nobody", password)
		require.Equal(t, http.StatusUnauthorized, databaseCode)
		assert.Equal(t, databaseCode, serverCode, "password %q", password)
		assert.Equal(t, database, server, "password %q", password)
	}
}
