package main

import (
	"context"
	"fmt"
	"log"
	"strings"

	"github.com/file4base/file4base-app/server/internal/control"
	"github.com/file4base/file4base-app/server/internal/dbal"
)

// openControlStore opens the control store at path. A store that cannot be
// opened is an error, never replaced by an empty one held in memory: the
// control store holds the server's accounts, grants, reserved names and
// schedules, so an empty one would make a configured server look like a
// fresh install, open to its first-run setup, and lose whatever was then
// written to it at the next start. Only ":memory:", asked for by name, runs
// without one, and persistent then reports false.
func openControlStore(path string) (store *control.Store, persistent bool, err error) {
	inMemory := strings.TrimSpace(path) == ":memory:"
	store, err = control.NewStore(path)
	if err != nil {
		return nil, false, err
	}
	return store, !inMemory, nil
}

// importControlDatabase copies, once, the control store 0.23.0 kept in the
// file4base_control database of a PostgreSQL or MariaDB server into the
// control file, before the server serves anything (see
// control.ImportControlDatabase). A copy that fails stops the server: it
// would otherwise start without the accounts, grants and cutover of 0.23.0.
func importControlDatabase(ctx context.Context, mgr *dbal.MultiDatabaseManager, store *control.Store) error {
	exists, err := mgr.ControlDatabaseExists(ctx)
	if err != nil || !exists {
		return err
	}
	src, err := dbal.Connect(dbal.DriverConfig{EngineType: mgr.Engine(), DSN: mgr.BuildDSN(dbal.ControlDatabaseName)})
	if err != nil {
		return fmt.Errorf("failed connecting to %s: %w", dbal.ControlDatabaseName, err)
	}
	defer src.Close()
	copied, err := store.ImportControlDatabase(ctx, src.DB(), string(mgr.Engine())+":"+dbal.ControlDatabaseName)
	if err != nil {
		return err
	}
	if copied {
		log.Printf("Copied the control store of 0.23.0 from the %s database into the control file; the database is left as it was", dbal.ControlDatabaseName)
	}
	return nil
}
