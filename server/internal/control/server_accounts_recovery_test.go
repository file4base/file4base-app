package control

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The first administrator is created only while the server has no active
// one; of concurrent calls exactly one succeeds.
func TestCreateFirstAdministrator(t *testing.T) {
	ctx := context.Background()
	store := newServerAccountStore(t)

	n, err := store.CountActiveAdministrators(ctx)
	require.NoError(t, err)
	assert.Zero(t, n)

	var wg sync.WaitGroup
	results := make([]error, 8)
	for i := range results {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, results[i] = store.CreateFirstAdministrator(ctx, "Admin"+string(rune('A'+i)), "first-admin-pass")
		}(i)
	}
	wg.Wait()
	created := 0
	for _, err := range results {
		switch {
		case err == nil:
			created++
		case !errors.Is(err, ErrAlreadySetUp):
			t.Errorf("unexpected error %v", err)
		}
	}
	assert.Equal(t, 1, created, "exactly one first administrator")
	n, err = store.CountActiveAdministrators(ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, n)

	_, err = store.CreateFirstAdministrator(ctx, "Later", "later-pass-1")
	assert.ErrorIs(t, err, ErrAlreadySetUp)
}

// An account that exists without the role, or a disabled administrator,
// does not make the server set up; a taken name is refused, not merged.
func TestCreateFirstAdministratorOnlyCountsActiveAdministrators(t *testing.T) {
	ctx := context.Background()
	store := newServerAccountStore(t)
	mustCreateAccount(t, store, "Clerk", "clerk-pass-1")
	off := false
	_, err := store.CreateServerAccount(ctx, NewServerAccount{Name: "Old", Password: "old-pass-12", Active: &off, Roles: []string{RoleAdministerServer}})
	require.NoError(t, err)

	_, err = store.CreateFirstAdministrator(ctx, "clerk", "first-admin-pass")
	assert.ErrorIs(t, err, ErrServerAccountExists)
	acc, err := store.CreateFirstAdministrator(ctx, "Boss", "first-admin-pass")
	require.NoError(t, err)
	assert.True(t, acc.Active)
	assert.Equal(t, []string{RoleAdministerServer}, acc.Roles)
	_, err = store.AuthenticateServerAccount(ctx, "boss", "first-admin-pass")
	assert.NoError(t, err)
}

// A recovery sets the password, can enable the account and give it
// administer_server, and always raises the revision, so open sessions end.
func TestRecoverServerAccount(t *testing.T) {
	ctx := context.Background()
	store := newServerAccountStore(t)
	acc := mustCreateAccount(t, store, "Ana", "forgotten-pass")
	_, err := store.UpdateServerAccount(ctx, acc.ID, AnyRevision, ServerAccountChanges{Active: ptrBool(false)})
	require.NoError(t, err)
	before, err := store.GetServerAccount(ctx, acc.ID)
	require.NoError(t, err)

	got, err := store.RecoverServerAccount(ctx, "ANA", ServerAccountRecovery{Password: "new-pass-123", Enable: true, GrantAdmin: true})
	require.NoError(t, err)
	assert.True(t, got.Active)
	assert.True(t, got.HasRole(RoleAdministerServer))
	assert.Greater(t, got.Revision, before.Revision)
	_, err = store.AuthenticateServerAccount(ctx, "ana", "forgotten-pass")
	assert.ErrorIs(t, err, ErrInvalidCredentials)
	_, err = store.AuthenticateServerAccount(ctx, "ana", "new-pass-123")
	assert.NoError(t, err)

	// Granting a role it holds, or enabling an active account, changes
	// nothing else but still ends the sessions.
	again, err := store.RecoverServerAccount(ctx, "ana", ServerAccountRecovery{Password: "newer-pass-1", Enable: true, GrantAdmin: true})
	require.NoError(t, err)
	assert.Equal(t, []string{RoleAdministerServer}, again.Roles)
	assert.Greater(t, again.Revision, got.Revision)

	_, err = store.RecoverServerAccount(ctx, "nobody", ServerAccountRecovery{Password: "x-pass-1234"})
	assert.ErrorIs(t, err, ErrServerAccountNotFound)
	_, err = store.RecoverServerAccount(ctx, "ana", ServerAccountRecovery{Password: string(make([]byte, 80))})
	assert.ErrorIs(t, err, ErrInvalidServerAccount)
}

func ptrBool(b bool) *bool { return &b }
