package main

import (
	"errors"
	"testing"

	"github.com/file4base/file4base-app/server/internal/dbal"
)

func TestResolveEngine(t *testing.T) {
	cases := []struct {
		name, engine, unset, url, passwords, want string
		fails, mariadb                            bool
	}{
		{name: "nothing set", want: "sqlite"},
		{name: "explicit postgres", engine: "postgres", url: "postgres://u:p@h:5432/postgres", want: "postgres"},
		{name: "explicit sqlite", engine: "sqlite", url: "/data", want: "sqlite"},
		{name: "unset with a postgres URL", url: "postgres://u:p@h:5432/postgres", fails: true},
		{name: "unset with a postgresql URL", url: "postgresql://u:p@h/postgres", fails: true},
		{name: "unset with a mariadb DSN", url: "u:p@tcp(h:3306)/mysql", fails: true, mariadb: true},
		{name: "unset with a directory", url: "./data/solutions", want: "sqlite"},
		{name: "compose default, fresh install", engine: "sqlite", unset: "unset", url: "/app/data/solutions", want: "sqlite"},
		{name: "compose default, postgres .env", engine: "sqlite", unset: "unset", url: "/app/data/solutions", passwords: "postgres", fails: true},
		{name: "compose default, mariadb .env", engine: "sqlite", unset: "unset", url: "/app/data/solutions", passwords: "mariadb", fails: true, mariadb: true},
		{name: "compose sqlite chosen, postgres password left over", engine: "sqlite", unset: "sqlite", url: "/app/data/solutions", passwords: "postgres", want: "sqlite"},
		{name: "compose sqlite chosen, mariadb password left over", engine: "sqlite", unset: "sqlite", url: "/app/data/solutions", passwords: "mariadb", want: "sqlite"},
		// MariaDB is no longer an engine (#296): an install configured for it
		// is refused, never started on an empty server of another engine.
		{name: "explicit mariadb", engine: "mariadb", url: "u:p@tcp(h:3306)/mysql", fails: true, mariadb: true},
		{name: "explicit mysql", engine: "mysql", fails: true, mariadb: true},
		{name: "explicit MariaDB, any case", engine: " MariaDB ", fails: true, mariadb: true},
		{name: "explicit sqlite with a mariadb DSN", engine: "sqlite", url: "u:p@tcp(h:3306)/mysql", fails: true, mariadb: true},
		{name: "explicit postgres with a mysql URL", engine: "postgres", url: "mysql://u:p@h:3306/mysql", fails: true, mariadb: true},
		{name: "unset with a mariadb URL", url: "mariadb://u:p@h:3306/mysql", fails: true, mariadb: true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Setenv("DB_ENGINE", c.engine)
			t.Setenv("FILE4BASE_COMPOSE_DB_ENGINE", c.unset)
			t.Setenv("DATABASE_URL", c.url)
			t.Setenv("FILE4BASE_COMPOSE_SERVER_PASSWORDS", c.passwords)
			got, err := resolveEngine()
			if c.fails {
				if err == nil {
					t.Fatalf("resolveEngine() = %q, want an error", got)
				}
				if c.mariadb && !errors.Is(err, dbal.ErrMariaDBUnsupported) {
					t.Fatalf("resolveEngine() error = %v, want the MariaDB refusal", err)
				}
				return
			}
			if err != nil || got != c.want {
				t.Fatalf("resolveEngine() = %q, %v; want %q", got, err, c.want)
			}
		})
	}
}
