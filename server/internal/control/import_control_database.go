package control

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"
)

// 0.23.0 kept the control store in a file4base_control database on the
// PostgreSQL or MariaDB server rather than in this file. A server upgraded
// from it copies that database here once, before it serves anything, so its
// server accounts, grants, schedules and the legacy cutover carry over: an
// account revoked or a cutover completed on 0.23.0 stays so. The copy
// replaces whatever an older file held, since the database is the newer of
// the two.
//
// The database is then marked with the id of the file it moved to
// (control_moved_to), and is otherwise left as it was. A file that is not
// that one, such as a new, empty volume or a second server's, does not copy
// the database again: what it holds is a snapshot of 0.23.0, and accounts
// revoked since would come back. The server refuses to start instead, unless
// told to copy it again.

// ControlImport is what ImportControlDatabase did.
type ControlImport int

const (
	// ControlImported means the database was copied into the store.
	ControlImported ControlImport = iota
	// ControlAlreadyImported means it had been copied into this store.
	ControlAlreadyImported
	// ControlNotAStore means the database is not a 0.23.0 control store,
	// such as a solution of 0.22.0 given that name, and was not read.
	ControlNotAStore
)

// ErrControlMovedElsewhere is returned when the database was copied into
// another control file than this one.
var ErrControlMovedElsewhere = errors.New("the control store of 0.23.0 was already copied into another control file")

// controlImportsTable records the copies made into the store.
const controlImportsTable = `CREATE TABLE IF NOT EXISTS control_imports (
	source TEXT PRIMARY KEY,
	store_id TEXT NOT NULL,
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

// renamedColumns are the columns 0.23.0 named otherwise, by table: the
// name in 0.23.0, then the name here.
var renamedColumns = map[string]map[string]string{
	"server_schedule_runs": {"run_trigger": "trigger"},
}

// ImportControlDatabase copies the tables of src, the control database
// 0.23.0 kept on the server, into the store, once (see above). Either every
// table is copied or nothing is. With again, a database already copied into
// another file is copied into this one, which becomes the one it moved to.
func (s *Store) ImportControlDatabase(ctx context.Context, src *sql.DB, source string, again bool) (ControlImport, error) {
	if _, err := s.db.ExecContext(ctx, controlImportsTable); err != nil {
		return 0, fmt.Errorf("failed creating control_imports: %w", err)
	}
	isStore, err := isControlDatabase(ctx, src)
	if err != nil {
		return 0, err
	}
	if !isStore {
		return ControlNotAStore, nil
	}
	movedTo, err := controlMovedTo(ctx, src)
	if err != nil {
		return 0, err
	}

	// The write lock is taken when the transaction begins (_txlock=immediate),
	// so of two servers starting on one file, the second sees the first's copy.
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	var storeID string
	err = tx.QueryRowContext(ctx, `SELECT store_id FROM control_imports WHERE source = ?`, source).Scan(&storeID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, fmt.Errorf("failed reading control_imports: %w", err)
	}
	copied := storeID != ""
	switch {
	case copied && movedTo == storeID:
		return ControlAlreadyImported, nil
	case copied && movedTo == "":
		// Copied, but the mark was not written: it is now.
		if err := tx.Rollback(); err != nil {
			return 0, err
		}
		return ControlAlreadyImported, markControlMoved(ctx, src, storeID)
	case movedTo != "" && !again:
		return 0, ErrControlMovedElsewhere
	}

	if storeID, err = newStoreID(); err != nil {
		return 0, err
	}
	// The rows of a table may name those of a table copied after it.
	if _, err := tx.ExecContext(ctx, `PRAGMA defer_foreign_keys = ON`); err != nil {
		return 0, err
	}
	// One snapshot of the database, so that an account and its roles are
	// read as they were at one moment.
	read, err := src.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return 0, fmt.Errorf("failed reading %s: %w", source, err)
	}
	defer func() { _ = read.Rollback() }()
	for _, table := range importedTables {
		if err := copyControlTable(ctx, read, tx, table); err != nil {
			return 0, fmt.Errorf("failed copying %s from %s: %w", table, source, err)
		}
	}
	// Ended before the database is marked, which takes a connection of its own.
	if err := read.Rollback(); err != nil {
		return 0, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO control_imports (source, store_id, imported_at) VALUES (?, ?, ?)`,
		source, storeID, time.Now().UTC().Format(time.RFC3339Nano)); err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return ControlImported, markControlMoved(ctx, src, storeID)
}

// isControlDatabase reports whether src holds the control store of 0.23.0:
// its lock table and its accounts, and no solution catalog.
func isControlDatabase(ctx context.Context, src *sql.DB) (bool, error) {
	for table, want := range map[string]bool{"control_lock": true, "server_accounts": true, "sys_tables": false} {
		has, err := hasTable(ctx, src, table)
		if err != nil {
			return false, err
		}
		if has != want {
			return false, nil
		}
	}
	return true, nil
}

func hasTable(ctx context.Context, q interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}, table string) (bool, error) {
	rows, err := q.QueryContext(ctx, `SELECT 1 FROM `+table+` WHERE 1 = 0`)
	if err != nil {
		if missingTable(err) {
			return false, nil
		}
		return false, err
	}
	return true, rows.Close()
}

// controlMovedTo returns the id of the control file the database was copied
// into, or "" when it was not.
func controlMovedTo(ctx context.Context, src *sql.DB) (string, error) {
	var id string
	err := src.QueryRowContext(ctx, `SELECT store_id FROM control_moved_to`).Scan(&id)
	switch {
	case err == nil:
		return id, nil
	case errors.Is(err, sql.ErrNoRows) || missingTable(err):
		return "", nil
	}
	return "", fmt.Errorf("failed reading control_moved_to: %w", err)
}

// markControlMoved records in the database the id of the control file it
// was copied into. The id and the time are generated here, never given, so
// they are written as literals: the statement is the same on PostgreSQL and
// MariaDB.
func markControlMoved(ctx context.Context, src *sql.DB, storeID string) error {
	at := time.Now().UTC().Format(time.RFC3339)
	for _, stmt := range []string{
		`CREATE TABLE IF NOT EXISTS control_moved_to (store_id VARCHAR(64) NOT NULL, moved_at VARCHAR(64) NOT NULL)`,
		`DELETE FROM control_moved_to`,
		fmt.Sprintf(`INSERT INTO control_moved_to (store_id, moved_at) VALUES ('%s', '%s')`, storeID, at),
	} {
		if _, err := src.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("failed marking the control store of 0.23.0 as copied: %w", err)
		}
	}
	return nil
}

func newStoreID() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// copyControlTable replaces the rows of a table with those of src, in the
// columns both have. A table src does not have is emptied: 0.23.0 had none
// of its rows.
func copyControlTable(ctx context.Context, src *sql.Tx, tx *sql.Tx, table string) error {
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
		name := strings.ToLower(column)
		if renamed, ok := renamedColumns[table][name]; ok {
			name = renamed
		}
		if local[name] {
			names = append(names, `"`+name+`"`)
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
