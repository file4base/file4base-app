package control

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newServerAccountStore(t *testing.T) *Store {
	t.Helper()
	store, err := NewStore(filepath.Join(t.TempDir(), "server_accounts_test.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = store.Close() })
	return store
}

func mustCreateAccount(t *testing.T, store *Store, name, password string, roles ...string) *ServerAccount {
	t.Helper()
	acc, err := store.CreateServerAccount(context.Background(), NewServerAccount{Name: name, Password: password, Roles: roles})
	require.NoError(t, err)
	return acc
}

func TestServerAccount_NewAccountHasNoRolesAndNoGrants(t *testing.T) {
	ctx := context.Background()
	store := newServerAccountStore(t)
	acc := mustCreateAccount(t, store, "Clerk", "clerk-pass-1")

	assert.Len(t, acc.ID, 32, "a random 128-bit id")
	assert.Equal(t, "Clerk", acc.Name)
	assert.True(t, acc.Active)
	assert.Equal(t, AuthMethodPassword, acc.AuthMethod)
	assert.Empty(t, acc.Roles)
	grants, err := store.ListAccountGrants(ctx, acc.ID)
	require.NoError(t, err)
	assert.Empty(t, grants)

	byName, err := store.GetServerAccountByName(ctx, "CLERK")
	require.NoError(t, err)
	assert.Equal(t, acc.ID, byName.ID)
}

func TestServerAccount_NamesAreUniqueIgnoringCase(t *testing.T) {
	ctx := context.Background()
	store := newServerAccountStore(t)
	mustCreateAccount(t, store, "Clerk", "clerk-pass-1")
	_, err := store.CreateServerAccount(ctx, NewServerAccount{Name: "clerk", Password: "other-pass-1"})
	assert.ErrorIs(t, err, ErrServerAccountExists)

	other := mustCreateAccount(t, store, "Other", "other-pass-1")
	name := "CLERK"
	_, err = store.UpdateServerAccount(ctx, other.ID, AnyRevision, ServerAccountChanges{Name: &name})
	assert.ErrorIs(t, err, ErrServerAccountExists, "a rename cannot take another account's name")
}

func TestServerAccount_NameRules(t *testing.T) {
	store := newServerAccountStore(t)
	for _, name := range []string{"", "  ", "bob@example.org", "two words", strings.Repeat("a", 65)} {
		_, err := store.CreateServerAccount(context.Background(), NewServerAccount{Name: name, Password: "pass-1"})
		assert.ErrorIs(t, err, ErrInvalidServerAccountName, "name %q", name)
	}
	mustCreateAccount(t, store, strings.Repeat("a", 64), "pass-1")
}

func TestServerAccount_PasswordRules(t *testing.T) {
	store := newServerAccountStore(t)
	_, err := store.CreateServerAccount(context.Background(), NewServerAccount{Name: "a", Password: ""})
	assert.ErrorIs(t, err, ErrInvalidServerAccount)
	_, err = store.CreateServerAccount(context.Background(), NewServerAccount{Name: "a", Password: strings.Repeat("p", 73)})
	assert.ErrorIs(t, err, ErrInvalidServerAccount)
}

func TestServerAccount_ReservedRolesAreRefused(t *testing.T) {
	ctx := context.Background()
	store := newServerAccountStore(t)
	_, err := store.CreateServerAccount(ctx, NewServerAccount{Name: "a", Password: "pass-1", Roles: []string{RoleManageAccounts}})
	var reserved *ReservedError
	require.ErrorAs(t, err, &reserved)
	assert.Equal(t, []string{"roles.manage_accounts"}, reserved.Fields)
	_, err = store.GetServerAccountByName(ctx, "a")
	assert.ErrorIs(t, err, ErrServerAccountNotFound, "nothing of a refused request is stored")

	_, err = store.CreateServerAccount(ctx, NewServerAccount{Name: "a", Password: "pass-1", Roles: []string{"owner"}})
	assert.ErrorIs(t, err, ErrInvalidServerAccount, "an unknown role is invalid")
}

func TestServerAccount_AuthenticateRefusesEveryFailureTheSameWay(t *testing.T) {
	ctx := context.Background()
	store := newServerAccountStore(t)
	acc := mustCreateAccount(t, store, "clerk", "clerk-pass-1")

	_, err := store.AuthenticateServerAccount(ctx, "nobody", "clerk-pass-1")
	assert.ErrorIs(t, err, ErrInvalidCredentials)
	_, err = store.AuthenticateServerAccount(ctx, "clerk", "wrong")
	assert.ErrorIs(t, err, ErrInvalidCredentials)
	off := false
	_, err = store.UpdateServerAccount(ctx, acc.ID, AnyRevision, ServerAccountChanges{Active: &off})
	require.NoError(t, err)
	_, err = store.AuthenticateServerAccount(ctx, "clerk", "clerk-pass-1")
	assert.ErrorIs(t, err, ErrInvalidCredentials, "a disabled account fails like a wrong password")
}

func TestServerAccount_PasswordIsNeverStoredInClear(t *testing.T) {
	store := newServerAccountStore(t)
	mustCreateAccount(t, store, "clerk", "clerk-pass-1")
	var hash string
	require.NoError(t, store.db.QueryRow(`SELECT password_hash FROM server_accounts`).Scan(&hash))
	assert.NotContains(t, hash, "clerk-pass-1")
	assert.True(t, strings.HasPrefix(hash, "$2"))
}

func TestServerAccount_EverySecurityChangeRaisesTheRevision(t *testing.T) {
	ctx := context.Background()
	store := newServerAccountStore(t)
	mustCreateAccount(t, store, "root", "root-pass-1", RoleAdministerServer)
	acc := mustCreateAccount(t, store, "clerk", "clerk-pass-1")
	rev := acc.Revision
	next := func(a *ServerAccount, err error) {
		t.Helper()
		require.NoError(t, err)
		assert.Greater(t, a.Revision, rev)
		rev = a.Revision
	}
	name, off, on := "clerk2", false, true
	next(store.UpdateServerAccount(ctx, acc.ID, rev, ServerAccountChanges{Name: &name}))
	next(store.UpdateServerAccount(ctx, acc.ID, rev, ServerAccountChanges{Active: &off}))
	next(store.UpdateServerAccount(ctx, acc.ID, rev, ServerAccountChanges{Active: &on}))
	next(store.SetServerAccountPassword(ctx, acc.ID, rev, "clerk-pass-2", false))
	next(store.SetServerAccountRoles(ctx, acc.ID, rev, []string{RoleAdministerServer}))
	require.NoError(t, store.PutAccountGrant(ctx, acc.ID, rev, Grant{Database: AllDatabases, Level: LevelReadOnly}))
	next(store.GetServerAccount(ctx, acc.ID))
	require.NoError(t, store.DeleteAccountGrant(ctx, acc.ID, rev, AllDatabases))
	next(store.GetServerAccount(ctx, acc.ID))

	// A stale revision is refused and changes nothing.
	_, err := store.SetServerAccountPassword(ctx, acc.ID, rev-1, "clerk-pass-3", false)
	assert.ErrorIs(t, err, ErrRevisionMismatch)
	err = store.PutAccountGrant(ctx, acc.ID, rev-1, Grant{Database: AllDatabases, Level: LevelReadOnly})
	assert.ErrorIs(t, err, ErrRevisionMismatch)
	current, err := store.GetServerAccount(ctx, acc.ID)
	require.NoError(t, err)
	assert.Equal(t, rev, current.Revision)
}

func TestServerAccount_LastAdministratorIsProtected(t *testing.T) {
	ctx := context.Background()
	store := newServerAccountStore(t)
	root := mustCreateAccount(t, store, "root", "root-pass-1", RoleAdministerServer)
	off := false

	_, err := store.UpdateServerAccount(ctx, root.ID, AnyRevision, ServerAccountChanges{Active: &off})
	assert.ErrorIs(t, err, ErrLastAdministrator)
	_, err = store.SetServerAccountRoles(ctx, root.ID, AnyRevision, nil)
	assert.ErrorIs(t, err, ErrLastAdministrator)
	assert.ErrorIs(t, store.DeleteServerAccount(ctx, root.ID, AnyRevision), ErrLastAdministrator)

	// A disabled administrator does not count as the other one.
	second := mustCreateAccount(t, store, "second", "second-pass-1", RoleAdministerServer)
	_, err = store.UpdateServerAccount(ctx, second.ID, AnyRevision, ServerAccountChanges{Active: &off})
	require.NoError(t, err)
	assert.ErrorIs(t, store.DeleteServerAccount(ctx, root.ID, AnyRevision), ErrLastAdministrator)

	on := true
	_, err = store.UpdateServerAccount(ctx, second.ID, AnyRevision, ServerAccountChanges{Active: &on})
	require.NoError(t, err)
	require.NoError(t, store.DeleteServerAccount(ctx, root.ID, AnyRevision))
}

func TestServerAccount_DeleteRemovesRolesAndGrants(t *testing.T) {
	ctx := context.Background()
	store := newServerAccountStore(t)
	mustCreateAccount(t, store, "root", "root-pass-1", RoleAdministerServer)
	acc := mustCreateAccount(t, store, "clerk", "clerk-pass-1", RoleAdministerServer)
	require.NoError(t, store.PutAccountGrant(ctx, acc.ID, AnyRevision, Grant{Database: AllDatabases, Level: LevelFull}))
	require.NoError(t, store.DeleteServerAccount(ctx, acc.ID, AnyRevision))

	var n int
	require.NoError(t, store.db.QueryRow(`SELECT COUNT(1) FROM server_grants WHERE principal_id = ?`, acc.ID).Scan(&n))
	assert.Zero(t, n)
	require.NoError(t, store.db.QueryRow(`SELECT COUNT(1) FROM server_account_roles WHERE account_id = ?`, acc.ID).Scan(&n))
	assert.Zero(t, n)

	again := mustCreateAccount(t, store, "clerk", "clerk-pass-1")
	assert.NotEqual(t, acc.ID, again.ID, "a re-created account is another account")
	access, _, err := store.EffectiveAccess(ctx, again.ID, "sales")
	require.NoError(t, err)
	assert.Equal(t, LevelNone, access.Level, "nothing of the deleted account is revived")
}

func TestServerAccount_ListFiltersAndPages(t *testing.T) {
	ctx := context.Background()
	store := newServerAccountStore(t)
	for _, n := range []string{"carol", "alice", "bob", "dave"} {
		mustCreateAccount(t, store, n, "pass-1")
	}
	root := mustCreateAccount(t, store, "root", "root-pass-1", RoleAdministerServer)

	page, total, err := store.ListServerAccounts(ctx, ServerAccountQuery{Page: 2, PageSize: 2})
	require.NoError(t, err)
	assert.Equal(t, 5, total)
	require.Len(t, page, 2)
	assert.Equal(t, "carol", page[0].Name)

	admins, total, err := store.ListServerAccounts(ctx, ServerAccountQuery{Role: RoleAdministerServer})
	require.NoError(t, err)
	assert.Equal(t, 1, total)
	assert.Equal(t, root.ID, admins[0].ID)

	found, _, err := store.ListServerAccounts(ctx, ServerAccountQuery{Q: "A", Sort: "-name"})
	require.NoError(t, err)
	require.Len(t, found, 3)
	assert.Equal(t, []string{"dave", "carol", "alice"}, []string{found[0].Name, found[1].Name, found[2].Name})

	exact, _, err := store.ListServerAccounts(ctx, ServerAccountQuery{Name: "BOB"})
	require.NoError(t, err)
	require.Len(t, exact, 1)
	assert.Equal(t, "bob", exact[0].Name)
}

// The revision read with the password hash is the session's: a change after
// the check gives the session an old stamp.
func TestServerAccount_SignInStampIsTheStateItChecked(t *testing.T) {
	ctx := context.Background()
	store := newServerAccountStore(t)
	acc := mustCreateAccount(t, store, "clerk", "clerk-pass-1")
	require.NoError(t, store.PutAccountGrant(ctx, acc.ID, AnyRevision, Grant{Database: AllDatabases, Level: LevelReadWrite, Paths: GrantPaths{Client: true}}))

	signedIn, err := store.AuthenticateServerAccount(ctx, "clerk", "clerk-pass-1")
	require.NoError(t, err)
	now, err := store.ServerAccountSession(ctx, signedIn.ID, "sales")
	require.NoError(t, err)
	assert.Equal(t, now.Stamp, signedIn.SessionStamp())

	_, err = store.SetServerAccountPassword(ctx, acc.ID, AnyRevision, "clerk-pass-2", false)
	require.NoError(t, err)
	now, err = store.ServerAccountSession(ctx, signedIn.ID, "sales")
	require.NoError(t, err)
	assert.NotEqual(t, now.Stamp, signedIn.SessionStamp())
}

func TestServerAccount_SignInIsTheAccountWhosePasswordWasChecked(t *testing.T) {
	ctx := context.Background()
	store := newServerAccountStore(t)
	old := mustCreateAccount(t, store, "clerk", "old-pass-1")

	afterServerAccountPasswordCheck = func() {
		afterServerAccountPasswordCheck = nil
		require.NoError(t, store.DeleteServerAccount(ctx, old.ID, AnyRevision))
		mustCreateAccount(t, store, "clerk", "new-pass-1", RoleAdministerServer)
	}
	t.Cleanup(func() { afterServerAccountPasswordCheck = nil })

	_, err := store.AuthenticateServerAccount(ctx, "clerk", "old-pass-1")
	require.ErrorIs(t, err, ErrInvalidCredentials)
	acc, err := store.AuthenticateServerAccount(ctx, "clerk", "new-pass-1")
	require.NoError(t, err)
	assert.True(t, acc.HasRole(RoleAdministerServer))
}
