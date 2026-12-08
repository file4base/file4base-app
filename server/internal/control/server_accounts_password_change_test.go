package control

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A holder changes their own password with the current one, at any time; a
// change clears a requirement an administrator set and raises the revision.
func TestServerAccount_PasswordChangeAtNextSignIn(t *testing.T) {
	ctx := context.Background()
	store := newServerAccountStore(t)
	acc := mustCreateAccount(t, store, "s.bernard", "first-pass-1")
	assert.False(t, acc.MustChangePassword, "a new account has nothing to change")

	own, err := store.ChangeServerAccountPassword(ctx, "s.bernard", "first-pass-1", "chosen-pass-1")
	require.NoError(t, err, "a holder changes their password with no requirement")
	assert.False(t, own.MustChangePassword)
	assert.Greater(t, own.Revision, acc.Revision, "the change ends the account's sessions")
	acc = own

	reset, err := store.SetServerAccountPassword(ctx, acc.ID, AnyRevision, "temporary-pass-1", true)
	require.NoError(t, err)
	assert.True(t, reset.MustChangePassword)
	assert.Greater(t, reset.Revision, acc.Revision)
	signedIn, err := store.AuthenticateServerAccount(ctx, "s.bernard", "temporary-pass-1")
	require.NoError(t, err)
	assert.True(t, signedIn.MustChangePassword, "read with the password it checked")

	_, err = store.ChangeServerAccountPassword(ctx, "s.bernard", "wrong-pass-1", "second-pass-1")
	assert.ErrorIs(t, err, ErrInvalidCredentials)
	_, err = store.ChangeServerAccountPassword(ctx, "s.bernard", "temporary-pass-1", "temporary-pass-1")
	assert.ErrorIs(t, err, ErrInvalidServerAccount, "the new password must differ")
	_, err = store.ChangeServerAccountPassword(ctx, "s.bernard", "temporary-pass-1", "")
	assert.ErrorIs(t, err, ErrInvalidServerAccount)

	changed, err := store.ChangeServerAccountPassword(ctx, "S.Bernard", "temporary-pass-1", "second-pass-1")
	require.NoError(t, err)
	assert.False(t, changed.MustChangePassword)
	assert.Greater(t, changed.Revision, reset.Revision, "the change ends the account's sessions")
	_, err = store.AuthenticateServerAccount(ctx, "s.bernard", "temporary-pass-1")
	assert.ErrorIs(t, err, ErrInvalidCredentials)
	again, err := store.ChangeServerAccountPassword(ctx, "s.bernard", "second-pass-1", "third-pass-1")
	require.NoError(t, err, "and again, with nothing required")
	assert.False(t, again.MustChangePassword)

	// A disabled account cannot change it either: it reads as a wrong password.
	_, err = store.SetServerAccountPassword(ctx, acc.ID, AnyRevision, "temporary-pass-2", true)
	require.NoError(t, err)
	_, err = store.UpdateServerAccount(ctx, acc.ID, AnyRevision, ServerAccountChanges{Active: ptrBool(false)})
	require.NoError(t, err)
	_, err = store.ChangeServerAccountPassword(ctx, "s.bernard", "temporary-pass-2", "second-pass-2")
	assert.ErrorIs(t, err, ErrInvalidCredentials)
}

// The host's recovery sets the requirement for a generated password and
// clears it for one the person at the host chose.
func TestRecoverServerAccount_MustChangePassword(t *testing.T) {
	ctx := context.Background()
	store := newServerAccountStore(t)
	mustCreateAccount(t, store, "c.dupont", "forgotten-pass", RoleAdministerServer)

	got, err := store.RecoverServerAccount(ctx, "c.dupont", ServerAccountRecovery{Password: "generated-pass-1", MustChangePassword: true})
	require.NoError(t, err)
	assert.True(t, got.MustChangePassword)
	got, err = store.RecoverServerAccount(ctx, "c.dupont", ServerAccountRecovery{Password: "chosen-pass-1"})
	require.NoError(t, err)
	assert.False(t, got.MustChangePassword)
	// Without a password, the requirement is left as it is.
	_, err = store.RecoverServerAccount(ctx, "c.dupont", ServerAccountRecovery{Password: "generated-pass-2", MustChangePassword: true})
	require.NoError(t, err)
	got, err = store.RecoverServerAccount(ctx, "c.dupont", ServerAccountRecovery{Enable: true})
	require.NoError(t, err)
	assert.True(t, got.MustChangePassword)
}

// A store written before must_change_password gets the column, false for
// its accounts, when it is opened.
func TestServerAccount_MustChangePasswordColumnIsAdded(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "control.db")
	store, err := NewStore(path)
	require.NoError(t, err)
	acc := mustCreateAccount(t, store, "s.bernard", "first-pass-1")
	require.NoError(t, store.Close())

	db, err := sql.Open("sqlite", path)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `ALTER TABLE server_accounts DROP COLUMN must_change_password`)
	require.NoError(t, err)
	require.NoError(t, db.Close())

	store, err = NewStore(path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = store.Close() })
	got, err := store.GetServerAccount(ctx, acc.ID)
	require.NoError(t, err)
	assert.False(t, got.MustChangePassword)
	_, err = store.SetServerAccountPassword(ctx, acc.ID, AnyRevision, "temporary-pass-1", true)
	require.NoError(t, err)
}
