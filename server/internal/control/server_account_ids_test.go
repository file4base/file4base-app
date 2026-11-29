package control

import (
	"context"
	"database/sql"
	"path/filepath"
	"regexp"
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
