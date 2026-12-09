package main

import (
	"context"
	"errors"
	"fmt"
	"log"

	"github.com/file4base/file4base-app/server/internal/control"
	"github.com/file4base/file4base-app/server/internal/dbal"
)

// openControlStore opens the control store at path. A store that cannot be
// opened is an error, never replaced by an empty one held in memory: the
// control store holds the server's accounts, grants, reserved names and
// schedules, so an empty one would make a configured server look like a
// fresh install, open to its first-run setup, and lose whatever was then
// written to it at the next start. Only a store held in memory, asked for by
// name (":memory:", or a URI with mode=memory), runs without one, and
// persistent then reports false.
func openControlStore(path string) (store *control.Store, persistent bool, err error) {
	file, _, err := control.FilePath(path)
	if err != nil {
		return nil, false, err
	}
	store, err = control.NewStore(path)
	if err != nil {
		return nil, false, err
	}
	return store, file != "", nil
}

// importControlDatabase copies, once, the control store 0.23.0 kept in the
// file4base_control database of a PostgreSQL or MariaDB server into the
// control file, before the server serves anything (see
// control.ImportControlDatabase). A copy that fails stops the server: it
// would otherwise start without the accounts, grants and cutover of 0.23.0.
// So does a database and a file the copy did not pair, unless again is set
// (FILE4BASE_CONTROL_REIMPORT=1).
func importControlDatabase(ctx context.Context, mgr *dbal.MultiDatabaseManager, store *control.Store, again bool) error {
	exists, err := mgr.ControlDatabaseExists(ctx)
	if err != nil || !exists {
		return err
	}
	src, err := dbal.Connect(dbal.DriverConfig{EngineType: mgr.Engine(), DSN: mgr.BuildDSN(dbal.ControlDatabaseName)})
	if err != nil {
		return fmt.Errorf("failed connecting to %s: %w", dbal.ControlDatabaseName, err)
	}
	defer src.Close()
	done, err := store.ImportControlDatabase(ctx, src.DB(), string(mgr.Engine())+":"+dbal.ControlDatabaseName, again)
	if errors.Is(err, control.ErrControlMismatch) {
		return fmt.Errorf("%w. A control file is copied from the database of 0.23.0/0.24.0 once, and that file is kept: "+
			"point CONTROL_DB_PATH at it (the data volume). To copy that database into this file instead, "+
			"which replaces its accounts, grants and schedules with those of that database, stop every other server and "+
			"start this one once with FILE4BASE_CONTROL_REIMPORT=1", err)
	}
	if err != nil {
		return err
	}
	switch done {
	case control.ControlImported:
		log.Printf("Copied the control store of 0.23.0/0.24.0 from the %s database into the control file; the database is marked as moved to it and otherwise left as it was", dbal.ControlDatabaseName)
	case control.ControlNotAStore:
		log.Printf("Warning: the %s database is not a control store of 0.23.0/0.24.0 and was not read; it is left as it was", dbal.ControlDatabaseName)
	}
	return nil
}
