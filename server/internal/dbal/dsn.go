package dbal

import (
	"fmt"
	"net/url"
	"strings"
)

// dsnTemplate is a parsed base DSN that can be re-pointed at another database
// on the same server: a PostgreSQL URL, or the directory of SQLite's files.
type dsnTemplate interface {
	// database is the database named in the base DSN ("" when it names none).
	database() string
	// forDatabase returns the DSN of another database on the same server.
	forDatabase(name string) string
}

// parseDSN reads a base DSN for an engine.
func parseDSN(engine EngineType, dsn string) (dsnTemplate, error) {
	if engine == EngineSQLite {
		dir, err := SQLiteDataDir(dsn)
		if err != nil {
			return nil, err
		}
		return &sqliteDir{dir: dir}, nil
	}
	u, err := url.Parse(dsn)
	if err != nil {
		return nil, fmt.Errorf("invalid base DSN: %w", err)
	}
	if u.Scheme == "" {
		return nil, fmt.Errorf("invalid base DSN: missing scheme (expected postgres://user:password@host:5432/database)")
	}
	return &urlDSN{u: u}, nil
}

type urlDSN struct{ u *url.URL }

func (d *urlDSN) database() string { return strings.TrimPrefix(d.u.Path, "/") }

func (d *urlDSN) forDatabase(name string) string {
	c := *d.u
	c.Path = "/" + name
	return c.String()
}
