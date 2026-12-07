package api_test

import (
	"context"
	"testing"
	"time"

	"github.com/file4base/file4base-app/server/internal/control"
	"github.com/file4base/file4base-app/server/internal/dbal"
	"github.com/file4base/file4base-app/server/internal/testdb"
	"github.com/stretchr/testify/require"
)

func newTestControlStore(t *testing.T, existingMgr ...*dbal.MultiDatabaseManager) *control.Store {
	t.Helper()
	store, _ := newTestControlStoreWithReopen(t, existingMgr...)
	return store
}

func newTestControlStoreWithReopen(t *testing.T, existingMgr ...*dbal.MultiDatabaseManager) (*control.Store, func(t *testing.T) *control.Store) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)

	var (
		mgr     *dbal.MultiDatabaseManager
		ownsMgr bool
		err     error
	)
	if len(existingMgr) > 0 && existingMgr[0] != nil {
		mgr = existingMgr[0]
	} else {
		mgr, err = dbal.NewMultiDatabaseManager(testdb.Engine(), testdb.AdminDSN())
		if err != nil {
			testdb.Unavailable(t, "control store manager:", err)
		}
		ownsMgr = true
	}

	drv, err := mgr.GetDriver(ctx, mgr.DefaultDatabase())
	if err != nil {
		if ownsMgr {
			_ = mgr.Close()
		}
		testdb.Unavailable(t, "control store database unavailable:", err)
	}
	if err := drv.Ping(ctx); err != nil {
		if ownsMgr {
			_ = mgr.Close()
		}
		testdb.Unavailable(t, "control store database ping failed:", err)
	}

	prefix := control.RandomTestPrefix()
	store, err := control.OpenWithPrefix(ctx, mgr, prefix)
	require.NoError(t, err)

	current := store
	t.Cleanup(func() {
		cleanCtx, cleanCancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cleanCancel()
		if current != nil {
			_ = current.Close()
		}
		if cleanupStore, err := control.OpenExisting(cleanCtx, mgr, prefix); err == nil {
			_ = cleanupStore.DropTables(cleanCtx)
			_ = cleanupStore.Close()
		}
		if ownsMgr {
			_ = mgr.Close()
		}
	})

	reopen := func(t *testing.T) *control.Store {
		t.Helper()
		s, err := control.OpenWithPrefix(ctx, mgr, prefix)
		require.NoError(t, err)
		current = s
		return s
	}
	return store, reopen
}
