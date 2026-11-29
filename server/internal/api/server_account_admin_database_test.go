package api_test

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The legacy rule makes owners of the server administration database server
// administrators. It is a rule about that database's own accounts: a server
// account that is an owner there, but not a super-owner, gets no server
// authority from it, as its sign-in already gives it no super-owner flag.
func TestServerAccount_OwnerOfTheAdminDatabaseIsNotServerAdmin(t *testing.T) {
	requireServerAccountSignIn(t)
	s := newServerToolsHarness(t, true)
	createServerAccount(t, s, map[string]interface{}{
		"name": "ops", "password": "ops-pass-1", "role": "owner", "databases": []string{s.adminDB},
	})
	code, reply := signIn(t, s, s.adminDB, "ops", "ops-pass-1")
	require.Equal(t, http.StatusOK, code)

	for _, route := range serverWideRoutes {
		rec := s.do(route.method, route.path, reply.Token, nil, nil)
		assert.Equal(t, http.StatusForbidden, rec.Code, "%s %s", route.method, route.path)
	}
}
