package control

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The cutover (spec section 5) is recorded once, only for an active
// administer_server account, and survives a restart.
func TestLegacyCutover_RecordedOnceForAnAdministrator(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "control.db")
	s, err := NewStore(path)
	require.NoError(t, err)

	rec, err := s.GetLegacyCutover(ctx)
	require.NoError(t, err)
	assert.Nil(t, rec, "a new store has no cutover")

	plain, err := s.CreateServerAccount(ctx, NewServerAccount{Name: "s.bernard", Password: "bernard-pass-1"})
	require.NoError(t, err)
	_, _, err = s.CompleteLegacyCutover(ctx, plain.ID)
	assert.ErrorIs(t, err, ErrCutoverNotAdministrator, "an account without administer_server cannot complete it")
	_, _, err = s.CompleteLegacyCutover(ctx, "missing")
	assert.ErrorIs(t, err, ErrCutoverNotAdministrator)

	admin, err := s.CreateFirstAdministrator(ctx, "c.dupont", "dupont-pass-1")
	require.NoError(t, err)
	rec, created, err := s.CompleteLegacyCutover(ctx, admin.ID)
	require.NoError(t, err)
	assert.True(t, created)
	assert.Equal(t, admin.ID, rec.AccountID)
	assert.Equal(t, "c.dupont", rec.AccountName)
	assert.False(t, rec.CompletedAt.IsZero())

	again, created, err := s.CompleteLegacyCutover(ctx, admin.ID)
	require.NoError(t, err)
	assert.False(t, created, "the second call finds the first record")
	assert.Equal(t, rec.CompletedAt, again.CompletedAt)

	require.NoError(t, s.Close())
	s, err = NewStore(path)
	require.NoError(t, err)
	defer s.Close()
	rec, err = s.GetLegacyCutover(ctx)
	require.NoError(t, err)
	require.NotNil(t, rec, "the cutover survives a restart")
	assert.Equal(t, admin.ID, rec.AccountID)
}

// A store that cannot be read is an error, never "no cutover".
func TestLegacyCutover_UnreadableStoreIsAnError(t *testing.T) {
	s, err := NewStore(filepath.Join(t.TempDir(), "control.db"))
	require.NoError(t, err)
	require.NoError(t, s.Close())
	_, err = s.GetLegacyCutover(context.Background())
	assert.Error(t, err)
}
