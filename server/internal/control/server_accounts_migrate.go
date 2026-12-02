package control

import (
	"context"
	"database/sql"
	"fmt"
	"log"
)

// serverAccessSchema is the control-store schema of server accounts, roles
// and grants (docs/specs/server_access_model.md, section 2). It runs after
// migrateLegacyServerAccounts, which may already have created the tables.
var serverAccessSchema = []string{
	// Roles are independent flags; none gives access to records.
	`CREATE TABLE IF NOT EXISTS server_account_roles (
		account_id TEXT NOT NULL REFERENCES server_accounts(id) ON DELETE CASCADE,
		role TEXT NOT NULL,
		PRIMARY KEY (account_id, role)
	);`,
	// One principal's access to one database, or to every database ('*').
	// Only the enforced fields are stored: the reserved ones are refused on
	// write, so their value is always the default.
	`CREATE TABLE IF NOT EXISTS server_grants (
		principal_type TEXT NOT NULL,
		principal_id TEXT NOT NULL,
		database_name TEXT NOT NULL,
		level TEXT NOT NULL DEFAULT 'none',
		path_client INTEGER NOT NULL DEFAULT 0,
		can_export INTEGER NOT NULL DEFAULT 0,
		can_import INTEGER NOT NULL DEFAULT 0,
		design INTEGER NOT NULL DEFAULT 0,
		updated_at TEXT NOT NULL,
		PRIMARY KEY (principal_type, principal_id, database_name)
	);`,
	`CREATE INDEX IF NOT EXISTS server_grants_database ON server_grants(database_name);`,
	// The audit of the host's recovery commands (host_events.go).
	hostEventsTable,
}

// serverAccountsTable is the current shape of server_accounts: the random id
// is the key, the lowercase name a unique index.
const serverAccountsTable = `(
		id TEXT PRIMARY KEY,
		name_key TEXT NOT NULL UNIQUE,
		name TEXT NOT NULL,
		password_hash TEXT NOT NULL,
		is_active INTEGER NOT NULL DEFAULT 1,
		revision INTEGER NOT NULL DEFAULT 0,
		updated_at TEXT NOT NULL,
		must_change_password INTEGER NOT NULL DEFAULT 0
	)`

// legacyGrantFor maps the role of an unreleased #189/#190 account to the
// grant it becomes (spec 5). Export and import are granted because database
// roles held every capability by default. A role the legacy versions never
// wrote gives no grant (deny by default).
func legacyGrantFor(role string) (level string, design bool, ok bool) {
	switch role {
	case "owner":
		return LevelFull, true, true
	case "admin":
		return LevelReadWrite, true, true
	case "user":
		return LevelReadWrite, false, true
	default:
		return "", false, false
	}
}

func (s *Store) hasTable(ctx context.Context, table string) (bool, error) {
	var n int
	if err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(1) FROM sqlite_master WHERE type = 'table' AND name = ?`, table).Scan(&n); err != nil {
		return false, err
	}
	return n > 0, nil
}

// migrateLegacyServerAccounts rewrites, in place and in one transaction, a
// store written by the unreleased #187/#189/#190 versions: accounts keyed
// by name_key with a role, a super_owner flag, an all_databases flag and a
// list of databases. Each account keeps its id, name, password hash and
// active state; super_owner becomes the administer_server role,
// all_databases one "*" grant and each listed database one grant, at the
// level its role maps to (spec 5). A store already in the current shape is
// left as it is.
func (s *Store) migrateLegacyServerAccounts(ctx context.Context) error {
	legacy, err := s.hasColumn(ctx, "server_accounts", "super_owner")
	if err != nil || !legacy {
		return err
	}
	if err := s.ensureLegacyServerAccountColumns(ctx); err != nil {
		return err
	}
	type legacyAccount struct {
		id, role      string
		super, allDBs bool
		databases     []string
	}
	rows, err := s.db.QueryContext(ctx, `SELECT name_key, id, role, super_owner, all_databases FROM server_accounts`)
	if err != nil {
		return fmt.Errorf("failed reading server accounts to migrate: %w", err)
	}
	byKey := map[string]*legacyAccount{}
	var keys []string
	for rows.Next() {
		var key string
		var a legacyAccount
		var super, all int
		if err := rows.Scan(&key, &a.id, &a.role, &super, &all); err != nil {
			_ = rows.Close()
			return err
		}
		a.super, a.allDBs = super != 0, all != 0
		byKey[key] = &a
		keys = append(keys, key)
	}
	if err := rows.Close(); err != nil {
		return err
	}
	hasScope, err := s.hasTable(ctx, "server_account_databases")
	if err != nil {
		return err
	}
	if hasScope {
		rows, err := s.db.QueryContext(ctx, `SELECT name_key, database_name FROM server_account_databases ORDER BY database_name`)
		if err != nil {
			return fmt.Errorf("failed reading server account databases to migrate: %w", err)
		}
		for rows.Next() {
			var key, db string
			if err := rows.Scan(&key, &db); err != nil {
				_ = rows.Close()
				return err
			}
			if a := byKey[key]; a != nil {
				a.databases = append(a.databases, db)
			}
		}
		if err := rows.Close(); err != nil {
			return err
		}
	}

	skipped := 0
	err = s.inTx(ctx, func(tx *sql.Tx) error {
		stmts := []string{
			`CREATE TABLE server_accounts_v2 ` + serverAccountsTable,
			`INSERT INTO server_accounts_v2 (id, name_key, name, password_hash, is_active, revision, updated_at)
				SELECT id, name_key, name, password_hash, is_active, revision + 1, updated_at FROM server_accounts`,
			`DROP TABLE IF EXISTS server_account_databases`,
			`DROP TABLE server_accounts`,
			`ALTER TABLE server_accounts_v2 RENAME TO server_accounts`,
		}
		stmts = append(stmts, serverAccessSchema...)
		for _, stmt := range stmts {
			if _, err := tx.ExecContext(ctx, stmt); err != nil {
				return fmt.Errorf("failed migrating server accounts: %w", err)
			}
		}
		now := serverAccountNowText()
		for _, key := range keys {
			a := byKey[key]
			if a.super {
				if err := writeServerRoles(ctx, tx, a.id, []string{RoleAdministerServer}); err != nil {
					return err
				}
			}
			level, design, ok := legacyGrantFor(a.role)
			if !ok {
				skipped++
				continue
			}
			var targets []string
			if a.allDBs {
				targets = append(targets, AllDatabases)
			}
			for _, db := range a.databases {
				// Only a registered database: a listed "*" or a name no
				// database has any more must not become a live grant.
				if db == AllDatabases || checkGrantDatabase(ctx, tx, db) != nil {
					skipped++
					continue
				}
				targets = append(targets, db)
			}
			for _, db := range targets {
				if _, err := tx.ExecContext(ctx, `
					INSERT OR IGNORE INTO server_grants (`+grantColumns+`, updated_at) VALUES ('account', ?, ?, ?, 1, 1, 1, ?, ?)`,
					a.id, db, level, boolToInt(design), now); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	if len(keys) > 0 {
		log.Printf("control store: %d server account(s) moved to server roles and grants (super-owner became administer_server; "+
			"the role became a grant with export and import, which a database's role privileges no longer restrict); "+
			"%d entr(ies) with an unknown role or an unregistered database were not migrated", len(keys), skipped)
	}
	return nil
}

// ensureServerAccountColumns adds to a store in the current shape the
// columns added since: must_change_password, false for existing accounts.
func (s *Store) ensureServerAccountColumns(ctx context.Context) error {
	has, err := s.hasColumn(ctx, "server_accounts", "must_change_password")
	if err != nil || has {
		return err
	}
	if _, err := s.db.ExecContext(ctx,
		`ALTER TABLE server_accounts ADD COLUMN must_change_password INTEGER NOT NULL DEFAULT 0`); err != nil {
		return fmt.Errorf("failed adding server account must_change_password: %w", err)
	}
	return nil
}

// ensureLegacyServerAccountColumns brings a legacy server_accounts table up
// to the last legacy shape before it is migrated: the role column (existing
// accounts are users), the revision, and the immutable id, which every
// account gets once and keeps.
func (s *Store) ensureLegacyServerAccountColumns(ctx context.Context) error {
	for _, col := range []struct{ name, ddl string }{
		{"role", `ALTER TABLE server_accounts ADD COLUMN role TEXT NOT NULL DEFAULT 'user'`},
		{"id", `ALTER TABLE server_accounts ADD COLUMN id TEXT`},
		{"revision", `ALTER TABLE server_accounts ADD COLUMN revision INTEGER NOT NULL DEFAULT 0`},
	} {
		has, err := s.hasColumn(ctx, "server_accounts", col.name)
		if err != nil {
			return err
		}
		if has {
			continue
		}
		if _, err := s.db.ExecContext(ctx, col.ddl); err != nil {
			return fmt.Errorf("failed adding server account %s: %w", col.name, err)
		}
	}
	keys, err := scanStrings(ctx, s.db, `SELECT name_key FROM server_accounts WHERE id IS NULL OR id = ''`)
	if err != nil {
		return fmt.Errorf("failed reading server accounts: %w", err)
	}
	for _, key := range keys {
		id, err := newServerAccountID()
		if err != nil {
			return err
		}
		if _, err := s.db.ExecContext(ctx,
			`UPDATE server_accounts SET id = ? WHERE name_key = ? AND (id IS NULL OR id = '')`, id, key); err != nil {
			return fmt.Errorf("failed assigning a server account id: %w", err)
		}
	}
	return nil
}
