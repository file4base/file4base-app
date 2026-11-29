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

	// /auth/link from a solution that reads aliceDB refuses it: root3 is a
	// server account there, which cannot link yet.
	rec := s.do(http.MethodPost, "/api/v1/file-references", s.bobToken,
		map[string]interface{}{"name": "Alice", "database": s.aliceDB}, nil)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	var linked struct {
		Token string `json:"token"`
	}
	rec = s.do(http.MethodPost, "/api/v1/auth/link", s.bobToken,
		map[string]string{"database": s.aliceDB, "username": "root3", "password": "forged-pass-1"}, &linked)
	assert.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())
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

// #190, finding 2 (and the MFA point of finding 3): nothing in a database
// changes a server account's row, neither the account itself nor an owner of
// the database. The account cannot set itself a password the control store
// knows nothing of, so deleting it leaves nothing that signs in.
func TestServerAccountMirror_SecurityChangesAreRefused(t *testing.T) {
	requireServerAccountSignIn(t)
	s := newServerToolsHarness(t, true)
	createServerAccount(t, s, map[string]interface{}{
		"name": "clerk", "password": "clerk-pass-1", "databases": []string{s.aliceDB},
	})
	code, reply := signIn(t, s, s.aliceDB, "clerk", "clerk-pass-1")
	require.Equal(t, http.StatusOK, code)
	id := s.mirrorOf(s.aliceDB, "clerk").ID
	users := "/api/v1/security/users/" + id

	refused := func(method, path, token string, body interface{}) {
		t.Helper()
		var problem struct {
			Code string `json:"code"`
		}
		rec := s.do(method, path, token, body, &problem)
		assert.Equal(t, http.StatusConflict, rec.Code, "%s %s: %s", method, path, rec.Body.String())
		assert.Equal(t, "server_account_managed", problem.Code, "%s %s", method, path)
	}

	// The account itself: no password of its own, no second factor.
	refused(http.MethodPut, users, reply.Token, map[string]string{"password": "self-pass-1", "current_password": "clerk-pass-1"})
	refused(http.MethodPost, users+"/mfa/setup", reply.Token, nil)

	// The owner of the database: none of the account's security.
	refused(http.MethodPut, users, s.aliceToken, map[string]string{"password": "owner-pass-1"})
	refused(http.MethodPut, users, s.aliceToken, map[string]string{"role": "owner"})
	refused(http.MethodPut, users, s.aliceToken, map[string]interface{}{"is_active": false})
	refused(http.MethodPut, users+"/permissions", s.aliceToken, map[string]interface{}{"permissions": []interface{}{}})
	refused(http.MethodPut, users+"/table-permissions", s.aliceToken, map[string]interface{}{"permissions": []interface{}{}})
	refused(http.MethodPost, users+"/mfa/setup", s.aliceToken, nil)
	refused(http.MethodPost, users+"/mfa/enable", s.aliceToken, map[string]string{"code": "000000"})
	refused(http.MethodPost, users+"/mfa/disable", s.aliceToken, nil)
	refused(http.MethodDelete, users, s.aliceToken, nil)

	// A server super-owner signed in to the database cannot flag it either.
	createServerAccount(t, s, map[string]interface{}{
		"name": "root3", "password": "root3-pass-1", "super_owner": true, "all_databases": true,
	})
	_, root := signIn(t, s, s.aliceDB, "root3", "root3-pass-1")
	require.NotEmpty(t, root.Token)
	refused(http.MethodPut, users+"/super-owner", root.Token, map[string]bool{"super_owner": true})

	// Reading the row is still allowed, and the session still works.
	rec := s.do(http.MethodGet, users+"/permissions", s.aliceToken, nil, nil)
	assert.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	rec = s.do(http.MethodGet, "/api/v1/auth/session", reply.Token, nil, nil)
	assert.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	// Deleted, the account leaves a row that takes no password, the old one
	// or the one it tried to set.
	rec = s.do(http.MethodDelete, "/api/v1/server/accounts/clerk", s.adminToken, nil, nil)
	require.Equal(t, http.StatusNoContent, rec.Code, rec.Body.String())
	for _, password := range []string{"clerk-pass-1", "self-pass-1", "owner-pass-1"} {
		code, _ = signIn(t, s, s.aliceDB, "clerk", password)
		assert.Equal(t, http.StatusUnauthorized, code, password)
	}
}

// #190, finding 3: an account deleted then created again under the same name
// is another account in each database: another row, so none of the old
// row's per-database objects.
func TestServerAccountMirror_RecreatedAccountIsAnotherIdentity(t *testing.T) {
	requireServerAccountSignIn(t)
	s := newServerToolsHarness(t, true)
	body := map[string]interface{}{"name": "clerk", "password": "clerk-pass-1", "databases": []string{s.aliceDB}}
	createServerAccount(t, s, body)
	_, first := signIn(t, s, s.aliceDB, "clerk", "clerk-pass-1")
	require.NotEmpty(t, first.Token)
	old := s.mirrorOf(s.aliceDB, "clerk").ID

	rec := s.do(http.MethodDelete, "/api/v1/server/accounts/clerk", s.adminToken, nil, nil)
	require.Equal(t, http.StatusNoContent, rec.Code, rec.Body.String())
	createServerAccount(t, s, body)
	_, second := signIn(t, s, s.aliceDB, "clerk", "clerk-pass-1")
	require.NotEmpty(t, second.Token)

	var current struct {
		User struct {
			ID string `json:"id"`
		} `json:"user"`
	}
	rec = s.do(http.MethodGet, "/api/v1/auth/session", second.Token, nil, &current)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.NotEqual(t, old, current.User.ID)
	assert.Equal(t, current.User.ID, s.mirrorOf(s.aliceDB, "clerk").ID)
	assert.Equal(t, http.StatusUnauthorized, s.do(http.MethodGet, "/api/v1/auth/session", first.Token, nil, nil).Code,
		"the old account's session does not come back with the name")
}
