package api

import (
	"context"
	"fmt"
	"strings"

	"github.com/file4base/file4base-app/server/internal/control"
	"github.com/file4base/file4base-app/server/internal/dbal"
	"github.com/file4base/file4base-app/server/internal/schema"
)

// nameCollision is a warning a successful response carries when a server
// account and a database account of one database have the same name. Such a
// name is never resolved silently: the database account keeps working
// nowhere the server account reaches (409 name_collision at sign-in), until an
// administrator renames one of them (docs/specs/server_access_model.md, 1.2).
type nameCollision struct {
	Code     string `json:"code"`
	Database string `json:"database"`
	Detail   string `json:"detail"`
}

const codeNameCollision = "name_collision"

func newNameCollision(database, name string) nameCollision {
	return nameCollision{
		Code:     codeNameCollision,
		Database: database,
		Detail: fmt.Sprintf("%q is both a server account and a database account of %q: the database account cannot sign in there "+
			"while the server account reaches it; rename one of them", name, database),
	}
}

// serverAccountCollisions lists the databases a server account reaches where
// a database account has its name. Only PostgreSQL databases count, the only
// ones server accounts sign in to. A database that cannot be read is left
// out: the sign-in still refuses the collision there.
func serverAccountCollisions(ctx context.Context, mgr *dbal.MultiDatabaseManager, store *control.Store, acc *control.ServerAccount) []nameCollision {
	if mgr == nil || store == nil || acc == nil {
		return nil
	}
	projects, err := store.ListProjects(ctx)
	if err != nil {
		return nil
	}
	var out []nameCollision
	for _, p := range projects {
		access, _, err := store.EffectiveAccess(ctx, acc.ID, p.Database)
		if err != nil || control.LevelRank(access.Level) == 0 {
			continue
		}
		driver, err := mgr.DriverFor(ctx, p.Database)
		if err != nil || driver.Dialect().Engine() != dbal.EnginePostgres {
			continue
		}
		svc := schema.NewService(driver)
		if !svc.HasSystemCatalog(ctx) {
			continue
		}
		if taken, err := svc.HasDatabaseAccountNamed(ctx, acc.Name); err == nil && taken {
			out = append(out, newNameCollision(p.Database, acc.Name))
		}
	}
	return out
}

// databaseAccountCollision reports whether a database account name of
// database is also the name of a server account that reaches it, as a
// warning. An unreadable control store gives no warning: the sign-in fails
// closed there anyway.
func databaseAccountCollision(ctx context.Context, store *control.Store, driver dbal.DatabaseDriver, database, name string) *nameCollision {
	if store == nil || driver == nil || driver.Dialect().Engine() != dbal.EnginePostgres || strings.Contains(name, "@") {
		return nil
	}
	reaches, err := store.ServerAccountReaches(ctx, strings.TrimSpace(name), database)
	if err != nil || !reaches {
		return nil
	}
	w := newNameCollision(database, strings.TrimSpace(name))
	return &w
}

// warnImportedServerAccountNames adds a warning to an import's report for
// each account it created whose name is a server account reaching the
// database (FileMaker migrations and solution imports alike).
func warnImportedServerAccountNames(ctx context.Context, mgr *dbal.MultiDatabaseManager, store *control.Store, database string, report *schema.ImportReport) {
	if mgr == nil || store == nil || report == nil || len(report.AccountsPendingPassword) == 0 {
		return
	}
	driver, err := mgr.DriverFor(ctx, database)
	if err != nil {
		return
	}
	for _, name := range report.AccountsPendingPassword {
		if c := databaseAccountCollision(ctx, store, driver, database, name); c != nil {
			report.Warnings = append(report.Warnings, fmt.Sprintf(
				"The account %q has the name of a server account that signs in to this database: it cannot sign in "+
					"while both exist. Rename one of them.", name))
		}
	}
}
