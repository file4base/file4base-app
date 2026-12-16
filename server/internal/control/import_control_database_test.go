package control

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const controlSource = "postgres:file4base_control"

// controlDatabase023 is a control store laid out as 0.23.0 kept it on the
// server: with its lock table, and the trigger of a schedule run named
// run_trigger.
func controlDatabase023(t *testing.T, ctx context.Context, path string) (*Store, ServerAccount) {
	t.Helper()
	newer, err := NewStore(path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = newer.Close() })
	admin, err := newer.CreateFirstAdministrator(ctx, "c.dupont", "dupont-pass-1")
	require.NoError(t, err)
	_, _, err = newer.CompleteLegacyCutover(ctx, admin.ID)
	require.NoError(t, err)
	for _, stmt := range []string{
		`CREATE TABLE control_lock (id INTEGER PRIMARY KEY)`,
		`ALTER TABLE server_schedule_runs RENAME COLUMN "trigger" TO run_trigger`,
		`INSERT INTO server_schedules (id, name, name_key, job_type, cron_expr, created_at, updated_at)
			VALUES ('sch-1', 'Nightly', 'nightly', 'backup', '0 2 * * *', '2026-12-01T02:00:00Z', '2026-12-01T02:00:00Z')`,
		`INSERT INTO server_schedule_runs (schedule_id, run_trigger, status, started_at)
			VALUES ('sch-1', 'cron', 'ok', '2026-12-02T02:00:00Z')`,
	} {
		_, err := newer.db.ExecContext(ctx, stmt)
		require.NoError(t, err, stmt)
	}
	return newer, *admin
}

// The control store of 0.23.0 replaces, once, what an older control file
// held: its accounts, its cutover and its schedule runs carry over, and an
// account it no longer had does not come back.
func TestImportControlDatabase_ReplacesTheFileOnce(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	newer, admin := controlDatabase023(t, ctx, filepath.Join(dir, "newer.db"))

	// The file 0.22.0 left: an account removed since.
	file, err := NewStore(filepath.Join(dir, "control.db"))
	require.NoError(t, err)
	defer file.Close()
	_, err = file.CreateFirstAdministrator(ctx, "old.admin", "old-admin-pass-1")
	require.NoError(t, err)

	done, err := file.ImportControlDatabase(ctx, newer.db, controlSource, false)
	require.NoError(t, err)
	assert.Equal(t, ControlImported, done)

	got, err := file.GetServerAccountByName(ctx, "c.dupont")
	require.NoError(t, err)
	assert.Equal(t, admin.ID, got.ID)
	_, err = file.GetServerAccountByName(ctx, "old.admin")
	assert.Error(t, err, "an account 0.23.0 did not have is gone")
	cutover, err := file.GetLegacyCutover(ctx)
	require.NoError(t, err)
	require.NotNil(t, cutover, "the cutover carries over: the legacy super-owners stay retired")
	assert.Equal(t, admin.ID, cutover.AccountID)
	var trigger string
	require.NoError(t, file.db.QueryRowContext(ctx, `SELECT "trigger" FROM server_schedule_runs WHERE schedule_id = 'sch-1'`).Scan(&trigger))
	assert.Equal(t, "cron", trigger, "run_trigger of 0.23.0 is the trigger here")

	// Made once: what is written after it is not replaced at the next start.
	_, err = file.CreateServerAccount(ctx, NewServerAccount{Name: "s.bernard", Password: "bernard-pass-1"})
	require.NoError(t, err)
	done, err = file.ImportControlDatabase(ctx, newer.db, controlSource, false)
	require.NoError(t, err)
	assert.Equal(t, ControlAlreadyImported, done)
	_, err = file.GetServerAccountByName(ctx, "s.bernard")
	assert.NoError(t, err)
}

func TestImportControlDatabase_SkipsMissingOptionalMidTableWithSavepoint(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	newer, admin := controlDatabase023(t, ctx, filepath.Join(dir, "newer_missing_mid.db"))

	// Drop an optional mid-list table so copyControlTable must roll back its
	// probe savepoint and continue importing later tables (e.g. server_schedules).
	_, err := newer.db.ExecContext(ctx, `DROP TABLE mail_server_profile_grants`)
	require.NoError(t, err)

	file, err := NewStore(filepath.Join(dir, "control.db"))
	require.NoError(t, err)
	defer file.Close()

	done, err := file.ImportControlDatabase(ctx, newer.db, controlSource, false)
	require.NoError(t, err)
	assert.Equal(t, ControlImported, done)

	got, err := file.GetServerAccountByName(ctx, "c.dupont")
	require.NoError(t, err)
	assert.Equal(t, admin.ID, got.ID)
	var schedCount int
	require.NoError(t, file.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM server_schedules WHERE id = 'sch-1'`).Scan(&schedCount))
	assert.Equal(t, 1, schedCount)
}

// A control file the database was not copied into, such as a new volume,
// does not copy that snapshot of 0.23.0 again unless told to, and the file
// it was copied into then is no longer the one.
func TestImportControlDatabase_RefusesAnotherFile(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	newer, _ := controlDatabase023(t, ctx, filepath.Join(dir, "newer.db"))

	first, err := NewStore(filepath.Join(dir, "first.db"))
	require.NoError(t, err)
	defer first.Close()
	_, err = first.ImportControlDatabase(ctx, newer.db, controlSource, false)
	require.NoError(t, err)

	fresh, err := NewStore(filepath.Join(dir, "fresh.db"))
	require.NoError(t, err)
	defer fresh.Close()
	_, err = fresh.ImportControlDatabase(ctx, newer.db, controlSource, false)
	require.ErrorIs(t, err, ErrControlMismatch)
	_, err = fresh.GetServerAccountByName(ctx, "c.dupont")
	assert.Error(t, err, "nothing was copied")

	done, err := fresh.ImportControlDatabase(ctx, newer.db, controlSource, true)
	require.NoError(t, err)
	assert.Equal(t, ControlImported, done)
	_, err = fresh.GetServerAccountByName(ctx, "c.dupont")
	assert.NoError(t, err)

	_, err = first.ImportControlDatabase(ctx, newer.db, controlSource, false)
	assert.ErrorIs(t, err, ErrControlMismatch, "the database moved to the fresh file")
}

// A solution of 0.22.0 named file4base_control is not a control store: it
// is not read, and the control file keeps what it held.
func TestImportControlDatabase_LeavesASolutionOfThatName(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	solution, err := NewStore(filepath.Join(dir, "solution.db"))
	require.NoError(t, err)
	defer solution.Close()
	_, err = solution.db.ExecContext(ctx, `CREATE TABLE sys_tables (id TEXT PRIMARY KEY)`)
	require.NoError(t, err)

	file, err := NewStore(filepath.Join(dir, "control.db"))
	require.NoError(t, err)
	defer file.Close()
	_, err = file.CreateFirstAdministrator(ctx, "old.admin", "old-admin-pass-1")
	require.NoError(t, err)

	done, err := file.ImportControlDatabase(ctx, solution.db, controlSource, false)
	require.NoError(t, err)
	assert.Equal(t, ControlNotAStore, done)
	_, err = file.GetServerAccountByName(ctx, "old.admin")
	assert.NoError(t, err)
	assert.False(t, mustHaveTable(t, ctx, solution, "control_moved_to"), "the solution is not written to")
}

// A solution of 0.22.0 that 0.23.0 then used as its control store holds
// both: the server does not guess, unless told to copy it.
func TestImportControlDatabase_RefusesASolutionUsedAsTheStore(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	both, _ := controlDatabase023(t, ctx, filepath.Join(dir, "both.db"))
	_, err := both.db.ExecContext(ctx, `CREATE TABLE sys_tables (id TEXT PRIMARY KEY)`)
	require.NoError(t, err)

	file, err := NewStore(filepath.Join(dir, "control.db"))
	require.NoError(t, err)
	defer file.Close()
	_, err = file.ImportControlDatabase(ctx, both.db, controlSource, false)
	require.ErrorIs(t, err, ErrControlMismatch)
	done, err := file.ImportControlDatabase(ctx, both.db, controlSource, true)
	require.NoError(t, err)
	assert.Equal(t, ControlImported, done)
}

// A file copied from a database that no longer names it, such as the volume
// of one server given to another, is not taken as that database's copy.
func TestImportControlDatabase_RefusesAFileOfAnotherDatabase(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	serverA, _ := controlDatabase023(t, ctx, filepath.Join(dir, "a.db"))
	serverB, _ := controlDatabase023(t, ctx, filepath.Join(dir, "b.db"))

	file, err := NewStore(filepath.Join(dir, "control.db"))
	require.NoError(t, err)
	defer file.Close()
	_, err = file.ImportControlDatabase(ctx, serverA.db, controlSource, false)
	require.NoError(t, err)
	_, err = file.ImportControlDatabase(ctx, serverB.db, controlSource, false)
	require.ErrorIs(t, err, ErrControlMismatch)
	assert.False(t, mustHaveTable(t, ctx, serverB, "control_moved_to"), "B is not claimed")
}

// A copy that fails gives its claim back: the next start copies again.
func TestImportControlDatabase_FailedCopyReleasesTheClaim(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	newer, _ := controlDatabase023(t, ctx, filepath.Join(dir, "newer.db"))
	_, err := newer.db.ExecContext(ctx, `ALTER TABLE server_grants ADD COLUMN broken TEXT`)
	require.NoError(t, err)

	file, err := NewStore(filepath.Join(dir, "control.db"))
	require.NoError(t, err)
	defer file.Close()
	_, err = file.db.ExecContext(ctx, `DROP TABLE server_grants`)
	require.NoError(t, err)
	_, err = file.ImportControlDatabase(ctx, newer.db, controlSource, false)
	require.Error(t, err)
	movedTo, err := controlMovedTo(ctx, newer.db)
	require.NoError(t, err)
	assert.Empty(t, movedTo)
}

func mustHaveTable(t *testing.T, ctx context.Context, s *Store, table string) bool {
	t.Helper()
	has, err := hasTable(ctx, s.db, table)
	require.NoError(t, err)
	return has
}

// A file copied from one server's database is not taken as the copy of
// another's: a file is copied from one database.
func TestImportControlDatabase_OneSourcePerFile(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	onPostgres, _ := controlDatabase023(t, ctx, filepath.Join(dir, "pg.db"))
	onOther, _ := controlDatabase023(t, ctx, filepath.Join(dir, "other.db"))

	file, err := NewStore(filepath.Join(dir, "control.db"))
	require.NoError(t, err)
	defer file.Close()
	_, err = file.ImportControlDatabase(ctx, onPostgres.db, "postgres:file4base_control", false)
	require.NoError(t, err)
	_, err = file.ImportControlDatabase(ctx, onOther.db, "other:file4base_control", false)
	require.ErrorIs(t, err, ErrControlMismatch)
	done, err := file.ImportControlDatabase(ctx, onOther.db, "other:file4base_control", true)
	require.NoError(t, err)
	assert.Equal(t, ControlImported, done)
	_, err = file.ImportControlDatabase(ctx, onPostgres.db, "postgres:file4base_control", false)
	assert.ErrorIs(t, err, ErrControlMismatch, "the file is the other database's copy now")
}

// Once copied with the switch, a database holding both a solution and a
// control store starts without it.
func TestImportControlDatabase_MixedStartsOnceCopied(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	both, _ := controlDatabase023(t, ctx, filepath.Join(dir, "both.db"))
	_, err := both.db.ExecContext(ctx, `CREATE TABLE sys_tables (id TEXT PRIMARY KEY)`)
	require.NoError(t, err)
	file, err := NewStore(filepath.Join(dir, "control.db"))
	require.NoError(t, err)
	defer file.Close()
	_, err = file.ImportControlDatabase(ctx, both.db, controlSource, true)
	require.NoError(t, err)
	done, err := file.ImportControlDatabase(ctx, both.db, controlSource, false)
	require.NoError(t, err)
	assert.Equal(t, ControlAlreadyImported, done)
}

// A mark the copy did not write is not written into a statement.
func TestImportControlDatabase_RefusesAForeignMark(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	newer, _ := controlDatabase023(t, ctx, filepath.Join(dir, "newer.db"))
	_, err := newer.db.ExecContext(ctx, `CREATE TABLE control_moved_to (id INTEGER PRIMARY KEY, store_id TEXT, moved_at TEXT)`)
	require.NoError(t, err)
	_, err = newer.db.ExecContext(ctx, `INSERT INTO control_moved_to VALUES (1, 'x'' OR ''1''=''1', '')`)
	require.NoError(t, err)
	file, err := NewStore(filepath.Join(dir, "control.db"))
	require.NoError(t, err)
	defer file.Close()
	_, err = file.ImportControlDatabase(ctx, newer.db, controlSource, true)
	assert.ErrorIs(t, err, ErrControlMismatch)
}

// Host events copied from 0.23.0 keep their place among the newest, though
// their ids lie below the next one SQLite gives.
func TestRecordHostEvent_KeepsCopiedEvents(t *testing.T) {
	ctx := context.Background()
	s, err := NewStore(filepath.Join(t.TempDir(), "control.db"))
	require.NoError(t, err)
	defer s.Close()
	for _, stmt := range []string{
		`INSERT INTO host_events (id, at, action, account_id, account_name, details) VALUES (250, 'x', 'a', 'i', 'n', '')`,
		`DELETE FROM host_events`,
		`INSERT INTO host_events (id, at, action, account_id, account_name, details) VALUES (1, 'x', 'a', 'i', 'n', ''), (2, 'x', 'a', 'i', 'n', '')`,
	} {
		_, err := s.db.ExecContext(ctx, stmt)
		require.NoError(t, err, stmt)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	require.NoError(t, err)
	require.NoError(t, recordHostEvent(ctx, tx, "reset-password", &ServerAccount{ID: "i", Name: "n"}, nil))
	require.NoError(t, tx.Commit())
	events, err := s.ListHostEvents(ctx)
	require.NoError(t, err)
	assert.Len(t, events, 3)
}
