package control

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The control store of 0.23.0 replaces, once, what an older control file
// held: its accounts and its cutover carry over, and an account it no longer
// had does not come back.
func TestImportControlDatabase_ReplacesTheFileOnce(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()

	// What 0.23.0 kept: an administrator who completed the cutover.
	newer, err := NewStore(filepath.Join(dir, "newer.db"))
	require.NoError(t, err)
	defer newer.Close()
	admin, err := newer.CreateFirstAdministrator(ctx, "c.dupont", "dupont-pass-1")
	require.NoError(t, err)
	_, _, err = newer.CompleteLegacyCutover(ctx, admin.ID)
	require.NoError(t, err)

	// The file 0.22.0 left: an account removed since.
	file, err := NewStore(filepath.Join(dir, "control.db"))
	require.NoError(t, err)
	defer file.Close()
	_, err = file.CreateFirstAdministrator(ctx, "old.admin", "old-admin-pass-1")
	require.NoError(t, err)

	copied, err := file.ImportControlDatabase(ctx, newer.db, "postgres:file4base_control")
	require.NoError(t, err)
	assert.True(t, copied)

	got, err := file.GetServerAccountByName(ctx, "c.dupont")
	require.NoError(t, err)
	assert.Equal(t, admin.ID, got.ID)
	_, err = file.GetServerAccountByName(ctx, "old.admin")
	assert.Error(t, err, "an account 0.23.0 did not have is gone")
	cutover, err := file.GetLegacyCutover(ctx)
	require.NoError(t, err)
	require.NotNil(t, cutover, "the cutover carries over: the legacy super-owners stay retired")
	assert.Equal(t, admin.ID, cutover.AccountID)

	// Made once: what is written after it is not replaced at the next start.
	_, err = file.CreateServerAccount(ctx, NewServerAccount{Name: "s.bernard", Password: "bernard-pass-1"})
	require.NoError(t, err)
	copied, err = file.ImportControlDatabase(ctx, newer.db, "postgres:file4base_control")
	require.NoError(t, err)
	assert.False(t, copied)
	_, err = file.GetServerAccountByName(ctx, "s.bernard")
	assert.NoError(t, err)
}
