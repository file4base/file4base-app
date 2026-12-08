package control

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"
)

// 0.23.0 kept the control store in a file4base_control database on the
// PostgreSQL or MariaDB server rather than in this file. A server upgraded
// from it copies that database here once, before it serves anything, so its
// server accounts, grants, schedules and the legacy cutover carry over: an
// account revoked or a cutover completed on 0.23.0 stays so. The copy then
// replaces whatever an older file held, since the database is the newer of
// the two. The database itself is left as it was.

// controlImportsTable records the copies made, so each is made once.
const controlImportsTable = `CREATE TABLE IF NOT EXISTS control_imports (
	source TEXT PRIMARY KEY,
	imported_at TEXT NOT NULL
);`

// importedTables are the tables of the control store that carry state. The
// scheduler lease is held by a running process and is not carried over.
var importedTables = []string{
	"projects",
	"project_users",
	"project_table_permissions",
	"project_layout_permissions",
	"mail_profiles",
	"mail_server_profile_grants",
	"server_accounts",
	"server_account_roles",
	"server_grants",
	"legacy_cutover",
	"server_schedules",
	"server_schedule_runs",
	"host_events",
}

// ImportControlDatabase copies the tables of src, the control database
// 0.23.0 kept on the server, into the store, unless a copy from source was
// already made. It reports whether it copied. Either every table is copied or
// nothing is.
func (s *Store) ImportControlDatabase(ctx context.Context, src *sql.DB, source string) (bool, error) {
	if _, err := s.db.ExecContext(ctx, controlImportsTable); err != nil {
		return false, fmt.Errorf("failed creating control_imports: %w", err)
	}
	var done int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM control_imports WHERE source = ?`, source).Scan(&done)
	if err != nil {
		return false, fmt.Errorf("failed reading control_imports: %w", err)
	}
	if done > 0 {
		return false, nil
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	// The rows of a table may name those of a table copied after it.
	if _, err := tx.ExecContext(ctx, `PRAGMA defer_foreign_keys = ON`); err != nil {
		return false, err
	}
	for _, table := range importedTables {
		if err := copyControlTable(ctx, src, tx, table); err != nil {
			return false, fmt.Errorf("failed copying %s from %s: %w", table, source, err)
		}
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO control_imports (source, imported_at) VALUES (?, ?)`,
		source, time.Now().UTC().Format(time.RFC3339Nano)); err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

// copyControlTable replaces the rows of a table with those of src, in the
// columns both have. A table src does not have is emptied: 0.23.0 had none
// of its rows.
func copyControlTable(ctx context.Context, src *sql.DB, tx *sql.Tx, table string) error {
	local, err := tableColumns(ctx, tx, table)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM `+table); err != nil {
		return err
	}
	rows, err := src.QueryContext(ctx, `SELECT * FROM `+table)
	if err != nil {
		if missingTable(err) {
			return nil
		}
		return err
	}
	defer rows.Close()
	remote, err := rows.Columns()
	if err != nil {
		return err
	}
	var names []string
	var picks []int
	for i, column := range remote {
		if local[strings.ToLower(column)] {
			names = append(names, column)
			picks = append(picks, i)
		}
	}
	if len(names) == 0 {
		return fmt.Errorf("no column in common")
	}
	insert := fmt.Sprintf(`INSERT INTO %s (%s) VALUES (%s)`, table, strings.Join(names, ", "),
		strings.TrimSuffix(strings.Repeat("?, ", len(names)), ", "))
	values := make([]any, len(remote))
	targets := make([]any, len(remote))
	for i := range values {
		targets[i] = &values[i]
	}
	for rows.Next() {
		if err := rows.Scan(targets...); err != nil {
			return err
		}
		args := make([]any, len(picks))
		for j, i := range picks {
			args[j] = controlValue(values[i])
		}
		if _, err := tx.ExecContext(ctx, insert, args...); err != nil {
			return err
		}
	}
	return rows.Err()
}

// tableColumns returns the columns of a table of the store, in lower case.
func tableColumns(ctx context.Context, tx *sql.Tx, table string) (map[string]bool, error) {
	rows, err := tx.QueryContext(ctx, `SELECT name FROM pragma_table_info(?)`, table)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	columns := map[string]bool{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		columns[strings.ToLower(name)] = true
	}
	if len(columns) == 0 {
		return nil, fmt.Errorf("the store has no table %s", table)
	}
	return columns, rows.Err()
}

// controlValue is a value read from PostgreSQL or MariaDB as the store keeps
// it: MariaDB gives text as bytes, and 0.23.0 kept its times as text.
func controlValue(v any) any {
	switch v := v.(type) {
	case []byte:
		return string(v)
	case time.Time:
		return v.UTC().Format(time.RFC3339Nano)
	case bool:
		if v {
			return 1
		}
		return 0
	}
	return v
}

// missingTable reports whether err says a table does not exist, on
// PostgreSQL (42P01), MariaDB (1146) or SQLite.
func missingTable(err error) bool {
	msg := err.Error()
	return strings.Contains(msg, "42P01") || strings.Contains(msg, "1146") ||
		strings.Contains(strings.ToLower(msg), "does not exist") || strings.Contains(msg, "no such table")
}
