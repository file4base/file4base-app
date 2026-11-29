package api_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"
)

// mirrorRow reads the sys_users row a server account has in a database.
type mirrorRow struct {
	ID, Hash, Role string
	SuperOwner     bool
}

func (s *serverToolsHarness) mirrorOf(database, name string) mirrorRow {
	s.t.Helper()
	driver, err := s.mgr.DriverFor(context.Background(), database)
	require.NoError(s.t, err)
	var row mirrorRow
	require.NoError(s.t, driver.DB().QueryRowContext(context.Background(), s.rebind(
		`SELECT id, password_hash, role, COALESCE(super_owner, FALSE) FROM sys_users WHERE LOWER(username) = LOWER($1)`), name).
		Scan(&row.ID, &row.Hash, &row.Role, &row.SuperOwner))
	return row
}

// forgeMirrorPassword writes a real password hash into a mirror row, as any
// write that reached it would (an owner's Manage Security, the account
// itself, a restore of an edited dump).
func (s *serverToolsHarness) forgeMirrorPassword(database, id, password string) {
	s.t.Helper()
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.MinCost)
	require.NoError(s.t, err)
	driver, err := s.mgr.DriverFor(context.Background(), database)
	require.NoError(s.t, err)
	_, err = driver.DB().ExecContext(context.Background(), s.rebind(
		`UPDATE sys_users SET password_hash = $1 WHERE id = $2`), string(hash), id)
	require.NoError(s.t, err)
}

// #190, finding 1: the mirror row of a super-owner server account carries no
// role or super-owner flag, and a password written into it opens nothing
// through the database's own checks: neither /auth/link from another
// solution, nor the credentials that authorize dropping the database, nor the
// database-account sign-in once the server account is gone.
func TestServerAccountMirror_DatabaseOwnerCannotBecomeSuperOwner(t *testing.T) {
	requireServerAccountSignIn(t)
	s := newServerToolsHarness(t, true)
	createServerAccount(t, s, map[string]interface{}{
		"name": "root3", "password": "root3-pass-1", "super_owner": true, "all_databases": true,
	})
	code, reply := signIn(t, s, s.aliceDB, "root3", "root3-pass-1")
	require.Equal(t, http.StatusOK, code)
	require.True(t, reply.User.SuperOwner, "the session takes super-ownership from the control store")

	row := s.mirrorOf(s.aliceDB, "root3")
	assert.Equal(t, "user", row.Role, "the mirror row holds no role of its own")
	assert.False(t, row.SuperOwner, "the mirror row holds no super-owner flag")

	// Mallory, owner of aliceDB, gets a password of her choosing into the row.
	s.forgeMirrorPassword(s.aliceDB, row.ID, "forged-pass-1")

	// /auth/link from a solution that reads aliceDB refuses it.
	rec := s.do(http.MethodPost, "/api/v1/file-references", s.bobToken,
		map[string]interface{}{"name": "Alice", "database": s.aliceDB}, nil)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	var linked struct {
		Token string `json:"token"`
	}
	rec = s.do(http.MethodPost, "/api/v1/auth/link", s.bobToken,
		map[string]string{"database": s.aliceDB, "username": "root3", "password": "forged-pass-1"}, &linked)
	assert.Equal(t, http.StatusUnauthorized, rec.Code, rec.Body.String())
	assert.Empty(t, linked.Token)

	// Nor do the credentials that authorize a drop.
	rec = s.do(http.MethodDelete, "/api/v1/databases/"+s.aliceDB, s.bobToken,
		map[string]string{"username": "root3", "password": "forged-pass-1"}, nil)
	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())

	// The server path checks the control store's password, not the row's.
	code, _ = signIn(t, s, s.aliceDB, "root3", "forged-pass-1")
	assert.Equal(t, http.StatusUnauthorized, code)

	// Once the server account is gone, the name is a database name again,
	// and the leftover row does not take the forged password either.
	createServerAccount(t, s, map[string]interface{}{
		"name": "root4", "password": "root4-pass-1", "super_owner": true, "all_databases": true,
	})
	rec = s.do(http.MethodDelete, "/api/v1/server/accounts/root3", s.adminToken, nil, nil)
	require.Equal(t, http.StatusNoContent, rec.Code, rec.Body.String())
	code, _ = signIn(t, s, s.aliceDB, "root3", "forged-pass-1")
	assert.Equal(t, http.StatusUnauthorized, code)
}
