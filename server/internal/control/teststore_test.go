package control

import (
	"context"
	"testing"
	"time"

	"github.com/file4base/file4base-app/server/internal/dbal"
	"github.com/file4base/file4base-app/server/internal/testdb"
	"github.com/stretchr/testify/require"
)

func newTestControlStore(t *testing.T) *Store {
	t.Helper()
	store, _ := newTestControlStoreWithReopen(t)
	return store
}

func newTestControlStoreWithReopen(t *testing.T) (*Store, func(t *testing.T) *Store) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)

	mgr, err := dbal.NewMultiDatabaseManager(testdb.Engine(), testdb.AdminDSN())
	if err != nil {
		testdb.Unavailable(t, "control store manager:", err)
	}
	drv, err := mgr.GetDriver(ctx, mgr.DefaultDatabase())
	if err != nil {
		_ = mgr.Close()
		testdb.Unavailable(t, "control store database unavailable:", err)
	}
	if err := drv.Ping(ctx); err != nil {
		_ = mgr.Close()
		testdb.Unavailable(t, "control store database ping failed:", err)
	}

	prefix := RandomTestPrefix()
	store, err := OpenWithPrefix(ctx, mgr, prefix)
	require.NoError(t, err)

	var current = store
	t.Cleanup(func() {
		cleanCtx, cleanCancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cleanCancel()
		if current != nil {
			_ = current.Close()
		}
		if cleanupStore, err := OpenExisting(cleanCtx, mgr, prefix); err == nil {
			_ = cleanupStore.DropTables(cleanCtx)
			_ = cleanupStore.Close()
		}
		_ = mgr.Close()
	})

	reopen := func(t *testing.T) *Store {
		t.Helper()
		s, err := OpenWithPrefix(ctx, mgr, prefix)
		require.NoError(t, err)
		current = s
		return s
	}
	return store, reopen
}
