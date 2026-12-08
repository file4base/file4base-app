package main

import "testing"

func TestResolveEngine(t *testing.T) {
	cases := []struct {
		name, engine, unset, url, passwords, want string
		fails                                     bool
	}{
		{name: "nothing set", want: "sqlite"},
		{name: "explicit postgres", engine: "postgres", url: "postgres://u:p@h:5432/postgres", want: "postgres"},
		{name: "explicit sqlite", engine: "sqlite", url: "/data", want: "sqlite"},
		{name: "unset with a postgres URL", url: "postgres://u:p@h:5432/postgres", fails: true},
		{name: "unset with a postgresql URL", url: "postgresql://u:p@h/postgres", fails: true},
		{name: "unset with a mariadb DSN", url: "u:p@tcp(h:3306)/mysql", fails: true},
		{name: "unset with a directory", url: "./data/solutions", want: "sqlite"},
		{name: "compose default, fresh install", engine: "sqlite", unset: "unset", url: "/app/data/solutions", want: "sqlite"},
		{name: "compose default, postgres .env", engine: "sqlite", unset: "unset", url: "/app/data/solutions", passwords: "postgres", fails: true},
		{name: "compose default, mariadb .env", engine: "sqlite", unset: "unset", url: "/app/data/solutions", passwords: "mariadb", fails: true},
		{name: "compose sqlite chosen, postgres password left over", engine: "sqlite", unset: "sqlite", url: "/app/data/solutions", passwords: "postgres", want: "sqlite"},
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
				return
			}
			if err != nil || got != c.want {
				t.Fatalf("resolveEngine() = %q, %v; want %q", got, err, c.want)
			}
		})
	}
}
