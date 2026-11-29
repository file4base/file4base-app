package control

import (
	"context"
	"database/sql"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Each account gets a random id with it, kept for its life and never derived
// from its name: deleting an account and creating one of the same name gives
// another id (#190, 3).
func TestServerAccount_IDIsRandomAndImmutable(t *testing.T) {
	ctx := context.Background()
	store := newServerAccountStore(t)
	hex32 := regexp.MustCompile(`^[0-9a-f]{32}$`)

	require.NoError(t, store.CreateServerAccount(ctx, "clerk", "clerk-pass-1", "user", false, true, nil))
	first, err := store.GetServerAccount(ctx, "clerk")
	require.NoError(t, err)
	assert.Regexp(t, hex32, first.ID)

	require.NoError(t, store.SetServerAccountPassword(ctx, "clerk", "clerk-pass-2"))
	require.NoError(t, store.SetServerAccountRole(ctx, "clerk", "admin"))
	same, err := store.GetServerAccount(ctx, "CLERK")
	require.NoError(t, err)
	assert.Equal(t, first.ID, same.ID, "changes keep the id")

	require.NoError(t, store.DeleteServerAccount(ctx, "clerk"))
	require.NoError(t, store.CreateServerAccount(ctx, "Clerk", "clerk-pass-1", "user", false, true, nil))
	again, err := store.GetServerAccount(ctx, "clerk")
	require.NoError(t, err)
	assert.Regexp(t, hex32, again.ID)
	assert.NotEqual(t, first.ID, again.ID, "a new account of an old name is another account")

	_, err = store.ServerAccountSessionStamp(ctx, first.ID, "sales")
	assert.ErrorIs(t, err, ErrServerAccountNotFound, "the old id reaches nothing")
	_, err = store.ServerAccountSessionStamp(ctx, again.ID, "sales")
	assert.NoError(t, err)
}

// A store written before accounts had a role or an id gets both in place, an
// id for each account.
func TestServerAccount_OldStoreGetsIDs(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "old.db")
	db, err := sql.Open("sqlite", path)
	require.NoError(t, err)
	for _, stmt := range []string{
		`CREATE TABLE server_accounts (
			name_key TEXT PRIMARY KEY,
			name TEXT NOT NULL,
			password_hash TEXT NOT NULL,
			is_active INTEGER NOT NULL DEFAULT 1,
			super_owner INTEGER NOT NULL DEFAULT 0,
			all_databases INTEGER NOT NULL DEFAULT 0,
			updated_at TEXT NOT NULL
		)`,
		`INSERT INTO server_accounts (name_key, name, password_hash, all_databases, updated_at)
			VALUES ('ann', 'Ann', 'x', 1, '2026-11-25T00:00:00Z'), ('ben', 'Ben', 'x', 1, '2026-11-25T00:00:00Z')`,
	} {
		_, err := db.ExecContext(ctx, stmt)
		require.NoError(t, err)
	}
	require.NoError(t, db.Close())

	store, err := NewStore(path)
	require.NoError(t, err)
	defer store.Close()
	ann, err := store.GetServerAccount(ctx, "ann")
	require.NoError(t, err)
	ben, err := store.GetServerAccount(ctx, "ben")
	require.NoError(t, err)
	assert.Equal(t, "user", ann.Role)
	assert.Len(t, ann.ID, 32)
	assert.Len(t, ben.ID, 32)
	assert.NotEqual(t, ann.ID, ben.ID)
	require.NoError(t, store.Close())

	// Opening it again keeps them.
	store, err = NewStore(path)
	require.NoError(t, err)
	defer store.Close()
	reopened, err := store.GetServerAccount(ctx, "ann")
	require.NoError(t, err)
	assert.Equal(t, ann.ID, reopened.ID)
}

// #190, finding 3: the stamp follows a revision that never goes back, so a
// change undone does not revive the sessions it ended: disabling then
// enabling the account, removing a database from its scope then adding it
// back, setting the same password or role again.
func TestServerAccount_UndoneChangesDoNotReviveSessions(t *testing.T) {
	ctx := context.Background()
	store := newServerAccountStore(t)
	require.NoError(t, store.CreateServerAccount(ctx, "clerk", "clerk-pass-1", "user", false, false, []string{"sales"}))
	acc, err := store.GetServerAccount(ctx, "clerk")
	require.NoError(t, err)
	stamp := func() string {
		t.Helper()
		got, err := store.ServerAccountSessionStamp(ctx, acc.ID, "sales")
		require.NoError(t, err)
		return got
	}
	seen := map[string]bool{stamp(): true}
	fresh := func(what string) {
		t.Helper()
		now := stamp()
		assert.False(t, seen[now], "%s gave back an earlier stamp", what)
		seen[now] = true
	}

	require.NoError(t, store.SetServerAccountActive(ctx, "clerk", false))
	_, err = store.ServerAccountSessionStamp(ctx, acc.ID, "sales")
	assert.ErrorIs(t, err, ErrServerAccountNotFound, "a disabled account has no session")
	require.NoError(t, store.SetServerAccountActive(ctx, "clerk", true))
	fresh("disable then enable")

	require.NoError(t, store.SetServerAccountScope(ctx, "clerk", false, []string{"hr"}))
	_, err = store.ServerAccountSessionStamp(ctx, acc.ID, "sales")
	assert.ErrorIs(t, err, ErrServerAccountNotFound, "a database out of scope has no session")
	require.NoError(t, store.SetServerAccountScope(ctx, "clerk", false, []string{"sales"}))
	fresh("descope then rescope")

	require.NoError(t, store.SetServerAccountRole(ctx, "clerk", "user"))
	fresh("the same role again")
	require.NoError(t, store.SetServerAccountPassword(ctx, "clerk", "clerk-pass-1"))
	fresh("the same password again")

	after, err := store.GetServerAccount(ctx, "clerk")
	require.NoError(t, err)
	assert.Equal(t, acc.Revision+6, after.Revision)
}

// #190, finding 3 (sign-in race): the stamp a sign-in gets is the state its
// password check read. A change landing after that read is not taken into the
// new session: its stamp no longer matches.
func TestServerAccount_SignInStampIsTheStateItChecked(t *testing.T) {
	ctx := context.Background()
	store := newServerAccountStore(t)
	require.NoError(t, store.CreateServerAccount(ctx, "clerk", "clerk-pass-1", "user", false, true, nil))

	acc, err := store.AuthenticateServerAccount(ctx, "clerk", "clerk-pass-1")
	require.NoError(t, err)
	current, err := store.ServerAccountSessionStamp(ctx, acc.ID, "sales")
	require.NoError(t, err)
	assert.Equal(t, current, acc.SessionStamp(), "nothing changed: the session is valid")

	// A password change and a promotion land after the check.
	require.NoError(t, store.SetServerAccountPassword(ctx, "clerk", "clerk-pass-2"))
	require.NoError(t, store.SetServerAccountRole(ctx, "clerk", "owner"))
	current, err = store.ServerAccountSessionStamp(ctx, acc.ID, "sales")
	require.NoError(t, err)
	assert.NotEqual(t, current, acc.SessionStamp(), "the old check does not open a session with the new state")
}

// #190, finding 3: dropping a database takes it out of every server
// account's scope in the same transaction, so a database created later
// under its name is not reached by the old one's accounts.
func TestServerAccount_DroppedDatabaseLeavesTheScope(t *testing.T) {
	ctx := context.Background()
	store := newServerAccountStore(t)
	require.NoError(t, store.UpsertProject(ctx, ProjectRecord{Database: "sales", Name: "Sales", Engine: "postgres"}))
	require.NoError(t, store.CreateServerAccount(ctx, "clerk", "clerk-pass-1", "owner", false, false, []string{"sales", "hr"}))
	require.NoError(t, store.CreateServerAccount(ctx, "other", "other-pass-1", "user", false, false, []string{"hr"}))
	clerk, err := store.GetServerAccount(ctx, "clerk")
	require.NoError(t, err)
	other, err := store.GetServerAccount(ctx, "other")
	require.NoError(t, err)
	hrStamp, err := store.ServerAccountSessionStamp(ctx, clerk.ID, "hr")
	require.NoError(t, err)

	require.NoError(t, store.DeleteProject(ctx, "sales"))

	after, err := store.GetServerAccount(ctx, "clerk")
	require.NoError(t, err)
	assert.Equal(t, []string{"hr"}, after.Databases)
	_, err = store.ServerAccountSessionStamp(ctx, clerk.ID, "sales")
	assert.ErrorIs(t, err, ErrServerAccountNotFound, "a new sales is not reached")
	now, err := store.ServerAccountSessionStamp(ctx, clerk.ID, "hr")
	require.NoError(t, err)
	assert.NotEqual(t, hrStamp, now, "the account's sessions are signed out")

	untouched, err := store.GetServerAccount(ctx, "other")
	require.NoError(t, err)
	assert.Equal(t, other.Revision, untouched.Revision, "accounts that did not reach it are left alone")
}

// #190, point 4: database names are compared exactly everywhere a server
// account's scope is read, at sign-in and on every request alike, so a
// database that differs only in case is another database.
func TestServerAccount_DatabaseNamesCompareExactly(t *testing.T) {
	ctx := context.Background()
	store := newServerAccountStore(t)
	require.NoError(t, store.CreateServerAccount(ctx, "clerk", "clerk-pass-1", "user", false, false, []string{"sales"}))
	acc, err := store.GetServerAccount(ctx, "clerk")
	require.NoError(t, err)

	reaches, err := store.ServerAccountReaches(ctx, "CLERK", "sales")
	require.NoError(t, err)
	assert.True(t, reaches, "account names ignore case")
	reaches, err = store.ServerAccountReaches(ctx, "clerk", "Sales")
	require.NoError(t, err)
	assert.False(t, reaches, "database names do not")
	_, err = store.ServerAccountSessionStamp(ctx, acc.ID, "Sales")
	assert.ErrorIs(t, err, ErrServerAccountNotFound)
	_, err = store.ServerAccountSessionStamp(ctx, acc.ID, "sales")
	assert.NoError(t, err)

	reaches, err = store.ServerAccountReaches(ctx, "nobody", "sales")
	require.NoError(t, err)
	assert.False(t, reaches)
}

// #190, point 4: a name fits the sys_users.username column (64), where each
// database keeps the account's row.
func TestServerAccount_NameFitsTheDatabaseRow(t *testing.T) {
	ctx := context.Background()
	store := newServerAccountStore(t)
	require.NoError(t, store.CreateServerAccount(ctx, strings.Repeat("a", 64), "pw-1", "user", false, true, nil))
	assert.ErrorIs(t, store.CreateServerAccount(ctx, strings.Repeat("b", 65), "pw-1", "user", false, true, nil),
		ErrInvalidServerAccountName)
	// Bytes, not characters: 33 two-byte letters are 66 bytes.
	assert.ErrorIs(t, store.CreateServerAccount(ctx, strings.Repeat("é", 33), "pw-1", "user", false, true, nil),
		ErrInvalidServerAccountName)
}

// Fable review: an account deleted and created again under its name between
// the password check and the read of the account is another account. The
// sign-in fails, rather than open a session of the new account (whose
// revision may equal the old one's) with the old account's password.
func TestServerAccount_SignInIsTheAccountWhosePasswordWasChecked(t *testing.T) {
	ctx := context.Background()
	store := newServerAccountStore(t)
	require.NoError(t, store.CreateServerAccount(ctx, "clerk", "old-pass-1", "user", false, true, nil))

	afterServerAccountPasswordCheck = func() {
		afterServerAccountPasswordCheck = nil
		require.NoError(t, store.DeleteServerAccount(ctx, "clerk"))
		require.NoError(t, store.CreateServerAccount(ctx, "clerk", "new-pass-1", "owner", false, true, nil))
	}
	t.Cleanup(func() { afterServerAccountPasswordCheck = nil })

	_, err := store.AuthenticateServerAccount(ctx, "clerk", "old-pass-1")
	require.ErrorIs(t, err, ErrInvalidCredentials)

	acc, err := store.AuthenticateServerAccount(ctx, "clerk", "new-pass-1")
	require.NoError(t, err)
	assert.Equal(t, "owner", acc.Role)
}
