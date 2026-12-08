package main

import (
	"fmt"
	"os"
	"strings"

	"github.com/file4base/file4base-app/server/internal/dbal"
)

// serverEngineHint names the server engine an install already uses when
// DB_ENGINE is not set, so that the change of default engine to SQLite (#296)
// never starts an existing PostgreSQL or MariaDB install on an empty SQLite
// server instead. It looks at DATABASE_URL and, under docker compose, at the
// database passwords the SQLite overlay reports
// (FILE4BASE_COMPOSE_SERVER_PASSWORDS). It returns "" when nothing points to
// a server engine.
func serverEngineHint(databaseURL, composePasswords string) string {
	u := strings.ToLower(strings.TrimSpace(databaseURL))
	switch {
	case strings.HasPrefix(u, "postgres://"), strings.HasPrefix(u, "postgresql://"):
		return string(dbal.EnginePostgres)
	case strings.Contains(u, "@tcp("), strings.HasPrefix(u, "mysql://"), strings.HasPrefix(u, "mariadb://"):
		return string(dbal.EngineMariaDB)
	}
	p := strings.ToLower(composePasswords)
	switch {
	case strings.Contains(p, "postgres"):
		return string(dbal.EnginePostgres)
	case strings.Contains(p, "mariadb"):
		return string(dbal.EngineMariaDB)
	}
	return ""
}

// resolveEngine returns the engine to run: DB_ENGINE when it is set,
// otherwise the default engine, unless the environment shows an install of a
// server engine, which must then say so explicitly.
func resolveEngine() (string, error) {
	if e := strings.TrimSpace(os.Getenv("DB_ENGINE")); e != "" {
		// The compose SQLite overlay always sets DB_ENGINE=sqlite; it also
		// reports DB_ENGINE as .env sets it, "unset" when it does not.
		if e != string(dbal.EngineSQLite) || os.Getenv("FILE4BASE_COMPOSE_DB_ENGINE") != "unset" {
			return e, nil
		}
	}
	if hint := serverEngineHint(os.Getenv("DATABASE_URL"), os.Getenv("FILE4BASE_COMPOSE_SERVER_PASSWORDS")); hint != "" {
		return "", fmt.Errorf("DB_ENGINE is not set, and SQLite is now the default engine, but this install is configured for %s. "+
			"Set DB_ENGINE=%s (in .env with docker compose) to keep using it, or DB_ENGINE=sqlite to start a new SQLite server", hint, hint)
	}
	return string(dbal.DefaultEngine), nil
}
