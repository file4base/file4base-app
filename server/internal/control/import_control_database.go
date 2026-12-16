package control

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
)

// 0.23.0 (and 0.24.0) kept the control store in a file4base_control database on the
// database server rather than in this file. A server upgraded
// from it copies that database here once, before it serves anything, so its
// server accounts, grants, schedules and the legacy cutover carry over: an
// account revoked or a cutover completed on 0.23.0 stays so. The copy
// replaces whatever an older file held, since the database is the newer of
// the two. Every 0.23.0 server is stopped first: what one writes after the
// copy is not carried over.
//
// The database is claimed for this file before it is copied: one row
// (control_moved_to) names the file it moved to, and is otherwise left as it
// was. The row is inserted, so of two servers starting at once only one
// copies it. A file that is not the one it moved to, such as a new, empty
// volume or a second server's, does not copy the database again: what it
// holds is a snapshot of 0.23.0, and accounts revoked since would come
// back. Nor does a file that was copied from another database. The server
// refuses to start instead, unless told to copy it again.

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

// ErrControlMismatch is returned when the database and the control file are
// not the pair the copy made: the database was copied into another file,
// or the file was copied from another database, or the database holds both
// a solution and a control store.
var ErrControlMismatch = errors.New("the control store of 0.23.0/0.24.0 and this control file do not match")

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
// table is copied or nothing is. With again, the database is copied whatever
// file it was copied into, and this file becomes the one it moved to.
func (s *Store) ImportControlDatabase(ctx context.Context, src *sql.DB, source string, again bool) (ControlImport, error) {
	if _, err := s.db.ExecContext(ctx, controlImportsTable); err != nil {
		return 0, fmt.Errorf("failed creating control_imports: %w", err)
	}
	kind, err := controlDatabaseKind(ctx, src)
	if err != nil {
		return 0, err
	}
	if kind == notAStore {
		return ControlNotAStore, nil
	}

	// The write lock is taken when the transaction begins (_txlock=immediate),
	// so of two servers starting on one file, the second sees the first's
	// copy, and the database's mark as it left it.
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	movedTo, err := controlMovedTo(ctx, src)
	if err != nil {
		return 0, err
	}
	// A file is copied from one database: the one row of control_imports.
	var storeID, copiedFrom string
	err = tx.QueryRowContext(ctx, `SELECT store_id, source FROM control_imports ORDER BY imported_at DESC LIMIT 1`).Scan(&storeID, &copiedFrom)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, fmt.Errorf("failed reading control_imports: %w", err)
	}
	switch {
	case storeID != "" && copiedFrom == source && movedTo == storeID:
		return ControlAlreadyImported, nil
	case again:
	case movedTo != "":
		return 0, fmt.Errorf("%w: %s was copied into another control file", ErrControlMismatch, source)
	case storeID != "":
		return 0, fmt.Errorf("%w: this control file was copied from another database (%s)", ErrControlMismatch, copiedFrom)
	case kind == mixed:
		return 0, fmt.Errorf("%w: %s holds both a solution and a control store", ErrControlMismatch, source)
	}

	if storeID, err = newStoreID(); err != nil {
		return 0, err
	}
	if err := claimControl(ctx, src, movedTo, storeID); err != nil {
		return 0, err
	}
	copied := false
	defer func() {
		if !copied {
			releaseControl(src, movedTo, storeID)
		}
	}()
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
	// Ended before the claim may be released, which takes a connection.
	if err := read.Rollback(); err != nil {
		return 0, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM control_imports`); err != nil {
		return 0, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO control_imports (source, store_id, imported_at) VALUES (?, ?, ?)`,
		source, storeID, time.Now().UTC().Format(time.RFC3339Nano)); err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	copied = true
	return ControlImported, nil
}

type databaseKind int

const (
	notAStore databaseKind = iota
	aStore
	mixed
)

// controlDatabaseKind says whether src holds the control store of 0.23.0/0.24.0
// (its lock table and its accounts), a solution (its catalog), or both: a
// solution of 0.22.0 named file4base_control, which 0.23.0 then used as its
// control store.
func controlDatabaseKind(ctx context.Context, src *sql.DB) (databaseKind, error) {
	has := map[string]bool{}
	for _, table := range []string{"control_lock", "server_accounts", "sys_tables"} {
		found, err := hasTable(ctx, src, table)
		if err != nil {
			return 0, err
		}
		has[table] = found
	}
	switch {
	case !has["control_lock"] || !has["server_accounts"]:
		return notAStore, nil
	case has["sys_tables"]:
		return mixed, nil
	}
	return aStore, nil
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
	err := src.QueryRowContext(ctx, `SELECT store_id FROM control_moved_to WHERE id = 1`).Scan(&id)
	switch {
	case err == nil:
		// Written by claimControl, and then written into its statements:
		// anything else is not that mark.
		if !storeIDFormat.MatchString(id) {
			return "", fmt.Errorf("%w: control_moved_to holds no mark of a copy", ErrControlMismatch)
		}
		return id, nil
	case errors.Is(err, sql.ErrNoRows) || missingTable(err):
		return "", nil
	}
	return "", fmt.Errorf("failed reading control_moved_to: %w", err)
}

// claimControl records in the database that it moves to the control file
// storeID, in place of previous ("" when it moved nowhere). Inserting the one
// row, or replacing the id it holds, fails when another server claimed it
// first. The ids and the time are generated here, never given, so they are
// written as literals, so the statements need no engine's placeholders.
func claimControl(ctx context.Context, src *sql.DB, previous, storeID string) error {
	if _, err := src.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS control_moved_to (
		id INTEGER PRIMARY KEY, store_id VARCHAR(64) NOT NULL, moved_at VARCHAR(64) NOT NULL)`); err != nil {
		return fmt.Errorf("failed claiming the control store of 0.23.0/0.24.0: %w", err)
	}
	at := time.Now().UTC().Format(time.RFC3339)
	if previous == "" {
		if _, err := src.ExecContext(ctx, fmt.Sprintf(
			`INSERT INTO control_moved_to (id, store_id, moved_at) VALUES (1, '%s', '%s')`, storeID, at)); err != nil {
			return fmt.Errorf("%w: another server claimed it first (%v)", ErrControlMismatch, err)
		}
		return nil
	}
	res, err := src.ExecContext(ctx, fmt.Sprintf(
		`UPDATE control_moved_to SET store_id = '%s', moved_at = '%s' WHERE id = 1 AND store_id = '%s'`, storeID, at, previous))
	if err != nil {
		return fmt.Errorf("failed claiming the control store of 0.23.0/0.24.0: %w", err)
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return fmt.Errorf("%w: another server claimed it first", ErrControlMismatch)
	}
	return nil
}

// releaseControl gives back a claim whose copy failed, so that the next start
// copies again.
func releaseControl(src *sql.DB, previous, storeID string) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	stmt := fmt.Sprintf(`DELETE FROM control_moved_to WHERE id = 1 AND store_id = '%s'`, storeID)
	if previous != "" {
		stmt = fmt.Sprintf(`UPDATE control_moved_to SET store_id = '%s' WHERE id = 1 AND store_id = '%s'`, previous, storeID)
	}
	_, _ = src.ExecContext(ctx, stmt)
}

// storeIDFormat is the id newStoreID makes.
var storeIDFormat = regexp.MustCompile(`^[0-9a-f]{32}$`)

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
	// Wrap the probe in a savepoint so a missing optional table on PostgreSQL
	// (42P01) rolls back only this probe rather than aborting the whole read tx
	// with 25P02 (#300).
	if _, err := src.ExecContext(ctx, `SAVEPOINT f4b_copy_table`); err != nil {
		return err
	}
	rows, err := src.QueryContext(ctx, `SELECT * FROM `+table)
	if err != nil {
		if missingTable(err) {
			if _, rbErr := src.ExecContext(ctx, `ROLLBACK TO SAVEPOINT f4b_copy_table`); rbErr != nil {
				return rbErr
			}
			_, _ = src.ExecContext(ctx, `RELEASE SAVEPOINT f4b_copy_table`)
			return nil
		}
		return err
	}
	defer func() {
		_ = rows.Close()
		_, _ = src.ExecContext(ctx, `RELEASE SAVEPOINT f4b_copy_table`)
	}()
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

// controlValue is a value read from the source database as the store keeps
// it: a driver may give text as bytes, and 0.23.0 kept its times as text.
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
// PostgreSQL (42P01) or SQLite.
func missingTable(err error) bool {
	msg := err.Error()
	return strings.Contains(msg, "42P01") ||
		strings.Contains(strings.ToLower(msg), "does not exist") || strings.Contains(msg, "no such table")
}
