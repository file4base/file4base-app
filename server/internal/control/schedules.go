package control

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/file4base/file4base-app/server/internal/dbal"
)

// Server schedules (#188, #204) are the jobs the server runs on its own: a
// backup of some or all of its solutions, or their maintenance. They and
// their runs live here, in the control store, so they survive a restart.

// ErrScheduleNotFound is returned for a schedule id the store does not have.
var ErrScheduleNotFound = errors.New("schedule not found")

// ErrScheduleNameTaken is returned when another schedule has the name.
var ErrScheduleNameTaken = errors.New("another schedule has this name")

// ErrScheduleRunning is returned for a change a running schedule refuses:
// its deletion, or another run of it.
var ErrScheduleRunning = errors.New("this schedule is running")

// ErrScheduleQueued is returned by RequestScheduleRun for a schedule a run
// now already waits for.
var ErrScheduleQueued = errors.New("this schedule is already waiting to run")

// The kinds of server schedule.
const (
	ScheduleBackup      = "backup"
	ScheduleMaintenance = "maintenance"
)

// The outcomes of a schedule run.
const (
	RunRunning = "running"
	RunSuccess = "success"
	RunFailed  = "failed"
	RunSkipped = "skipped"
)

// ServerSchedule is one server job and when it next runs.
type ServerSchedule struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Type string `json:"type"`
	// Databases are the solutions it acts on; none means every solution on
	// the server, those created after it included.
	Databases []string `json:"databases"`
	Cron      string   `json:"cron"`
	// Keep is how many of its backups of each solution are kept (backup).
	Keep int `json:"keep,omitempty"`
	// Operation is what a maintenance schedule does.
	Operation string     `json:"operation,omitempty"`
	Enabled   bool       `json:"enabled"`
	NextRunAt *time.Time `json:"next_run_at"`
	// RunRequestedAt is when a run now was asked for that has not started
	// yet: the scheduler of any process runs it.
	RunRequestedAt *time.Time `json:"-"`
	CreatedBy      string     `json:"created_by"`
	CreatedAt      time.Time  `json:"created_at"`
	UpdatedAt      time.Time  `json:"updated_at"`
}

// ScheduleRun is one run of a schedule, or an occurrence it did not run.
type ScheduleRun struct {
	ID         int64      `json:"id"`
	ScheduleID string     `json:"schedule_id"`
	Trigger    string     `json:"trigger"` // "schedule" or "manual"
	Status     string     `json:"status"`
	StartedAt  time.Time  `json:"started_at"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
	DurationMs int64      `json:"duration_ms"`
	SizeBytes  int64      `json:"size_bytes"`
	Error      string     `json:"error,omitempty"`
	// Details says what the run did with each solution, as JSON.
	Details json.RawMessage `json:"details,omitempty"`
}

// keptRuns is how many runs of a schedule its history keeps.
const keptRuns = 50

func (s *Store) initScheduleSchema(ctx context.Context) error {
	runsIDCol := "id BIGSERIAL PRIMARY KEY"
	if s.engine == dbal.EngineMariaDB {
		runsIDCol = "id BIGINT AUTO_INCREMENT PRIMARY KEY"
	}
	for _, stmt := range []string{
		`CREATE TABLE IF NOT EXISTS server_schedules (
			id VARCHAR(64) PRIMARY KEY,
			name TEXT NOT NULL,
			name_key VARCHAR(255) NOT NULL UNIQUE,
			job_type VARCHAR(32) NOT NULL,
			databases_json TEXT NOT NULL,
			cron_expr VARCHAR(128) NOT NULL,
			keep_count INTEGER NOT NULL DEFAULT 0,
			operation VARCHAR(64) NOT NULL DEFAULT '',
			enabled INTEGER NOT NULL DEFAULT 1,
			next_run_at VARCHAR(64),
			run_requested_at VARCHAR(64),
			created_by VARCHAR(128) NOT NULL DEFAULT '',
			created_at VARCHAR(64) NOT NULL,
			updated_at VARCHAR(64) NOT NULL
		);`,
		`CREATE TABLE IF NOT EXISTS server_schedule_runs (
			` + runsIDCol + `,
			schedule_id VARCHAR(64) NOT NULL REFERENCES server_schedules(id) ON DELETE CASCADE,
			run_trigger VARCHAR(32) NOT NULL,
			status VARCHAR(32) NOT NULL,
			started_at VARCHAR(64) NOT NULL,
			finished_at VARCHAR(64),
			duration_ms BIGINT NOT NULL DEFAULT 0,
			size_bytes BIGINT NOT NULL DEFAULT 0,
			error TEXT NOT NULL,
			details_json TEXT NOT NULL
		);`,
		`CREATE INDEX IF NOT EXISTS server_schedule_runs_by_schedule ON server_schedule_runs (schedule_id, id);`,
		// The one row of the lease the process running the schedules holds.
		`CREATE TABLE IF NOT EXISTS server_scheduler_lease (
			id INTEGER PRIMARY KEY CHECK (id = 1),
			holder VARCHAR(128) NOT NULL,
			expires_at VARCHAR(64) NOT NULL
		);`,
	} {
		if _, err := s.exec(ctx, stmt); err != nil {
			return fmt.Errorf("failed initializing the schedules of the control store: %w", err)
		}
	}
	return nil
}

// storeTime is how the store writes a time: UTC, to the nanosecond, so that
// a time read back compares equal to the one written.
func storeTime(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }

func storeTimePtr(t *time.Time) interface{} {
	if t == nil {
		return nil
	}
	return storeTime(*t)
}

func readTime(raw string) time.Time {
	t, _ := time.Parse(time.RFC3339Nano, raw)
	return t
}

func readTimePtr(raw sql.NullString) *time.Time {
	if !raw.Valid || raw.String == "" {
		return nil
	}
	t := readTime(raw.String)
	return &t
}

func scheduleNameKey(name string) string { return strings.ToLower(strings.TrimSpace(name)) }

// CreateSchedule stores a new schedule.
func (s *Store) CreateSchedule(ctx context.Context, sc ServerSchedule) error {
	if s == nil || s.db == nil {
		return errors.New("no control store")
	}
	dbs, _ := json.Marshal(nonNilStrings(sc.Databases))
	now := time.Now().UTC()
	_, err := s.exec(ctx, `
		INSERT INTO server_schedules (id, name, name_key, job_type, databases_json, cron_expr, keep_count,
			operation, enabled, next_run_at, created_by, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, sc.ID, strings.TrimSpace(sc.Name), scheduleNameKey(sc.Name), sc.Type, string(dbs), sc.Cron, sc.Keep,
		sc.Operation, boolToInt(sc.Enabled), storeTimePtr(sc.NextRunAt), sc.CreatedBy, storeTime(now), storeTime(now))
	if isUniqueViolation(err) {
		return ErrScheduleNameTaken
	}
	return err
}

// ErrScheduleChanged is returned by UpdateSchedule when the schedule's next
// run moved since it was read: it ran meanwhile.
var ErrScheduleChanged = errors.New("the schedule ran or changed meanwhile")

// UpdateSchedule replaces a schedule's settings. Its next run is replaced
// only when timing is true (its cron or enabled state changed), and then
// only if it is still prevNext, the one the caller read: a run claimed in
// between is never moved back to its occurrence and run again.
func (s *Store) UpdateSchedule(ctx context.Context, sc ServerSchedule, timing bool, prevNext *time.Time) error {
	if s == nil || s.db == nil {
		return errors.New("no control store")
	}
	dbs, _ := json.Marshal(nonNilStrings(sc.Databases))
	query := `UPDATE server_schedules SET name = ?, name_key = ?, job_type = ?, databases_json = ?, cron_expr = ?,
			keep_count = ?, operation = ?, enabled = ?, updated_at = ? WHERE id = ?`
	args := []interface{}{strings.TrimSpace(sc.Name), scheduleNameKey(sc.Name), sc.Type, string(dbs), sc.Cron,
		sc.Keep, sc.Operation, boolToInt(sc.Enabled), storeTime(time.Now()), sc.ID}
	if timing {
		if prevNext == nil {
			query = `UPDATE server_schedules SET name = ?, name_key = ?, job_type = ?, databases_json = ?, cron_expr = ?,
				keep_count = ?, operation = ?, enabled = ?, updated_at = ?, next_run_at = ?
				WHERE id = ? AND next_run_at IS NULL`
			args = append(args[:9], storeTimePtr(sc.NextRunAt), sc.ID)
		} else {
			query = `UPDATE server_schedules SET name = ?, name_key = ?, job_type = ?, databases_json = ?, cron_expr = ?,
				keep_count = ?, operation = ?, enabled = ?, updated_at = ?, next_run_at = ?
				WHERE id = ? AND next_run_at = ?`
			args = append(args[:9], storeTimePtr(sc.NextRunAt), sc.ID, storeTime(*prevNext))
		}
	}
	res, err := s.exec(ctx, query, args...)
	if isUniqueViolation(err) {
		return ErrScheduleNameTaken
	}
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		if _, err := s.GetSchedule(ctx, sc.ID); err != nil {
			return err
		}
		return ErrScheduleChanged
	}
	return nil
}

// DeleteSchedule deletes a schedule and its history, unless it is running
// (ErrScheduleRunning): it has a run recorded as running while the
// scheduler lease is held at now. The check and the deletion are one
// transaction, and a run is recorded as started in one with its claim, so
// no process deletes a schedule another is running.
func (s *Store) DeleteSchedule(ctx context.Context, id string, now time.Time) error {
	return s.inTx(ctx, func(tx *controlTx) error {
		var running int
		if err := tx.queryRow(ctx, `SELECT COUNT(*) FROM server_schedule_runs WHERE schedule_id = ? AND status = ?
			AND EXISTS (SELECT 1 FROM server_scheduler_lease WHERE expires_at > ?)`, id, RunRunning, storeTime(now)).Scan(&running); err != nil {
			return err
		}
		if running > 0 {
			return ErrScheduleRunning
		}
		if _, err := tx.exec(ctx, `DELETE FROM server_schedule_runs WHERE schedule_id = ?`, id); err != nil {
			return err
		}
		res, err := tx.exec(ctx, `DELETE FROM server_schedules WHERE id = ?`, id)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrScheduleNotFound
		}
		return nil
	})
}

const scheduleColumns = `id, name, job_type, databases_json, cron_expr, keep_count, operation, enabled,
	next_run_at, run_requested_at, created_by, created_at, updated_at`

func scanServerSchedule(row interface{ Scan(...interface{}) error }) (*ServerSchedule, error) {
	var sc ServerSchedule
	var dbs, created, updated string
	var enabled int
	var next, requested sql.NullString
	if err := row.Scan(&sc.ID, &sc.Name, &sc.Type, &dbs, &sc.Cron, &sc.Keep, &sc.Operation, &enabled,
		&next, &requested, &sc.CreatedBy, &created, &updated); err != nil {
		return nil, err
	}
	sc.RunRequestedAt = readTimePtr(requested)
	_ = json.Unmarshal([]byte(dbs), &sc.Databases)
	sc.Databases = nonNilStrings(sc.Databases)
	sc.Enabled = enabled != 0
	sc.NextRunAt = readTimePtr(next)
	sc.CreatedAt, sc.UpdatedAt = readTime(created), readTime(updated)
	return &sc, nil
}

// GetSchedule reads one schedule.
func (s *Store) GetSchedule(ctx context.Context, id string) (*ServerSchedule, error) {
	if s == nil || s.db == nil {
		return nil, ErrScheduleNotFound
	}
	sc, err := scanServerSchedule(s.queryRow(ctx,
		`SELECT `+scheduleColumns+` FROM server_schedules WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrScheduleNotFound
	}
	return sc, err
}

// ListSchedules reads every schedule, by name.
func (s *Store) ListSchedules(ctx context.Context) ([]ServerSchedule, error) {
	if s == nil || s.db == nil {
		return nil, nil
	}
	rows, err := s.queryRows(ctx, `SELECT `+scheduleColumns+` FROM server_schedules ORDER BY name_key`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []ServerSchedule{}
	for rows.Next() {
		sc, err := scanServerSchedule(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, *sc)
	}
	return list, rows.Err()
}

// ClaimScheduleRun moves an enabled schedule's next run from due to next,
// and records run for that occurrence, in one transaction: as running, or,
// when run.Status is RunSkipped, as skipped. The update applies only while
// the schedule still has the next run the caller read, so one occurrence is
// claimed once, and a claimed occurrence always has its run recorded. It
// gives the schedule as it is now, and the run's id; nil when the
// occurrence was not claimed. A run (not a skip) also answers a run now
// waiting for the schedule: it is not run a second time.
func (s *Store) ClaimScheduleRun(ctx context.Context, id string, due time.Time, next *time.Time, run ScheduleRun) (*ServerSchedule, int64, error) {
	query := `UPDATE server_schedules SET next_run_at = ?, run_requested_at = NULL WHERE id = ? AND enabled = 1 AND next_run_at = ?`
	if run.Status == RunSkipped {
		query = `UPDATE server_schedules SET next_run_at = ? WHERE id = ? AND enabled = 1 AND next_run_at = ?`
	}
	return s.claimRun(ctx, id, run, query, storeTimePtr(next), id, storeTime(due))
}

// ClaimRequestedRun starts the run now asked for at requested, and records
// it as running, in one transaction: once, even with several processes.
// It gives the schedule and the run's id; nil when the request is gone
// (run, or the schedule deleted, meanwhile).
func (s *Store) ClaimRequestedRun(ctx context.Context, id string, requested time.Time, run ScheduleRun) (*ServerSchedule, int64, error) {
	return s.claimRun(ctx, id, run,
		`UPDATE server_schedules SET run_requested_at = NULL WHERE id = ? AND run_requested_at = ?`, id, storeTime(requested))
}

// claimRun applies update, which must change the one row of schedule id,
// and records run, in one transaction.
func (s *Store) claimRun(ctx context.Context, id string, run ScheduleRun, update string, args ...interface{}) (*ServerSchedule, int64, error) {
	var (
		sc    *ServerSchedule
		runID int64
	)
	err := s.inTx(ctx, func(tx *controlTx) error {
		res, err := tx.exec(ctx, update, args...)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return nil
		}
		sc, err = scanServerSchedule(tx.queryRow(ctx, `SELECT `+scheduleColumns+` FROM server_schedules WHERE id = ?`, id))
		if err != nil {
			return err
		}
		status, finished := RunRunning, interface{}(nil)
		if run.Status == RunSkipped {
			status, finished = RunSkipped, storeTime(run.StartedAt)
		}
		runID, err = insertScheduleRun(ctx, tx, ScheduleRun{
			ScheduleID: id,
			Trigger:    run.Trigger,
			Status:     status,
			StartedAt:  run.StartedAt,
			Error:      run.Error,
		}, finished)
		if err != nil {
			return err
		}
		return trimScheduleRuns(ctx, tx, id)
	})
	if err != nil || sc == nil {
		return nil, 0, err
	}
	return sc, runID, nil
}

// StartScheduleRun records a run as started, outside any claim, and gives
// its id. Tests use it to leave a run as running.
func (s *Store) StartScheduleRun(ctx context.Context, run ScheduleRun) (int64, error) {
	var runID int64
	err := s.inTx(ctx, func(tx *controlTx) error {
		var err error
		runID, err = insertScheduleRun(ctx, tx, ScheduleRun{
			ScheduleID: run.ScheduleID,
			Trigger:    run.Trigger,
			Status:     RunRunning,
			StartedAt:  run.StartedAt,
		}, nil)
		return err
	})
	return runID, err
}

func insertScheduleRun(ctx context.Context, tx *controlTx, run ScheduleRun, finished interface{}) (int64, error) {
	details := string(run.Details)
	args := []any{
		run.ScheduleID,
		run.Trigger,
		run.Status,
		storeTime(run.StartedAt),
		finished,
		run.DurationMs,
		run.SizeBytes,
		run.Error,
		details,
	}
	const cols = `schedule_id, run_trigger, status, started_at, finished_at, duration_ms, size_bytes, error, details_json`
	if tx.store.engine == dbal.EnginePostgres {
		var id int64
		err := tx.queryRow(ctx, `INSERT INTO server_schedule_runs (`+cols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?) RETURNING id`, args...).Scan(&id)
		return id, err
	}
	res, err := tx.exec(ctx, `INSERT INTO server_schedule_runs (`+cols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`, args...)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// RequestScheduleRun asks for a run now of schedule id, which the process
// holding the scheduler lease starts once it is free. It is refused while
// the schedule is running (ErrScheduleRunning) or already waiting to run
// (ErrScheduleQueued).
func (s *Store) RequestScheduleRun(ctx context.Context, id string, now time.Time) error {
	return s.inTx(ctx, func(tx *controlTx) error {
		var requested sql.NullString
		if err := tx.queryRow(ctx, `SELECT run_requested_at FROM server_schedules WHERE id = ?`, id).Scan(&requested); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ErrScheduleNotFound
			}
			return err
		}
		if requested.Valid {
			return ErrScheduleQueued
		}
		var running int
		if err := tx.queryRow(ctx, `SELECT COUNT(*) FROM server_schedule_runs WHERE schedule_id = ? AND status = ?`,
			id, RunRunning).Scan(&running); err != nil {
			return err
		}
		if running > 0 {
			return ErrScheduleRunning
		}
		_, err := tx.exec(ctx, `UPDATE server_schedules SET run_requested_at = ? WHERE id = ?`, storeTime(now), id)
		return err
	})
}

// RunningSchedules gives the schedules with a run recorded as running.
func (s *Store) RunningSchedules(ctx context.Context) (map[string]bool, error) {
	if s == nil || s.db == nil {
		return nil, nil
	}
	rows, err := s.queryRows(ctx, `SELECT DISTINCT schedule_id FROM server_schedule_runs WHERE status = ?`, RunRunning)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	running := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		running[id] = true
	}
	return running, rows.Err()
}

// AcquireSchedulerLease takes the scheduler lease for holder until now +
// ttl, or extends it if holder has it: only the process holding it runs the
// server schedules. It is refused (false) while another holder's lease has
// not expired at now. fresh says that holder did not hold it a moment ago
// (it was free, expired, or another's): the runs then recorded as running
// are those of a process that stopped or lost it.
func (s *Store) AcquireSchedulerLease(ctx context.Context, holder string, now time.Time, ttl time.Duration) (held, fresh bool, err error) {
	err = s.inTx(ctx, func(tx *controlTx) error {
		var current, expires string
		switch err := tx.queryRow(ctx, `SELECT holder, expires_at FROM server_scheduler_lease WHERE id = 1`).Scan(&current, &expires); {
		case errors.Is(err, sql.ErrNoRows):
			fresh = true
		case err != nil:
			return err
		default:
			alive := readTime(expires).After(now)
			if alive && current != holder {
				return nil
			}
			fresh = !alive || current != holder
		}
		q := `INSERT INTO server_scheduler_lease (id, holder, expires_at) VALUES (1, ?, ?)
			ON CONFLICT (id) DO UPDATE SET holder = excluded.holder, expires_at = excluded.expires_at`
		if tx.store.engine == dbal.EngineMariaDB {
			q = `INSERT INTO server_scheduler_lease (id, holder, expires_at) VALUES (1, ?, ?)
				ON DUPLICATE KEY UPDATE holder = VALUES(holder), expires_at = VALUES(expires_at)`
		}
		if _, err := tx.exec(ctx, q, holder, storeTime(now.Add(ttl))); err != nil {
			return err
		}
		held = true
		return nil
	})
	if err != nil {
		return false, false, err
	}
	return held, fresh, nil
}

// ReleaseSchedulerLease gives up holder's lease, so that another process
// can run the schedules at once.
func (s *Store) ReleaseSchedulerLease(ctx context.Context, holder string) error {
	if s == nil || s.db == nil {
		return nil
	}
	_, err := s.exec(ctx, `DELETE FROM server_scheduler_lease WHERE id = 1 AND holder = ?`, holder)
	return err
}

// SchedulerLeaseHeld says whether a process holds the scheduler lease at
// now, and so runs the schedules.
func (s *Store) SchedulerLeaseHeld(ctx context.Context, now time.Time) (bool, error) {
	if s == nil || s.db == nil {
		return false, nil
	}
	var n int
	err := s.queryRow(ctx, `SELECT COUNT(*) FROM server_scheduler_lease WHERE id = 1 AND expires_at > ?`,
		storeTime(now)).Scan(&n)
	return n > 0, err
}

// FinishScheduleRun records the outcome of a started run, or of an
// occurrence that was not run (id 0), and keeps only the latest runs of its
// schedule.
func (s *Store) FinishScheduleRun(ctx context.Context, run ScheduleRun) error {
	finished := time.Now().UTC()
	if run.FinishedAt != nil {
		finished = *run.FinishedAt
	}
	details := string(run.Details)
	return s.inTx(ctx, func(tx *controlTx) error {
		if run.ID == 0 {
			if _, err := insertScheduleRun(ctx, tx, run, storeTime(finished)); err != nil {
				return err
			}
		} else {
			if _, err := tx.exec(ctx, `
				UPDATE server_schedule_runs SET status = ?, finished_at = ?, duration_ms = ?, size_bytes = ?,
					error = ?, details_json = ?
				WHERE id = ?
			`, run.Status, storeTime(finished), run.DurationMs, run.SizeBytes, run.Error, details, run.ID); err != nil {
				return err
			}
		}
		return trimScheduleRuns(ctx, tx, run.ScheduleID)
	})
}

func trimScheduleRuns(ctx context.Context, tx *controlTx, scheduleID string) error {
	var cutoff int64
	err := tx.queryRow(ctx, `SELECT id FROM server_schedule_runs WHERE schedule_id = ? ORDER BY id DESC LIMIT 1 OFFSET ?`,
		scheduleID, keptRuns).Scan(&cutoff)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	_, err = tx.exec(ctx, `DELETE FROM server_schedule_runs WHERE schedule_id = ? AND id <= ?`, scheduleID, cutoff)
	return err
}

// InterruptScheduleRuns records every run still marked running as failed.
// The process that has just taken the scheduler lease (fresh), before it
// starts any run, calls it: the runs still marked running are those of a
// process that stopped, or lost the lease, in their middle.
func (s *Store) InterruptScheduleRuns(ctx context.Context) (int64, error) {
	if s == nil || s.db == nil {
		return 0, nil
	}
	res, err := s.exec(ctx, `
		UPDATE server_schedule_runs SET status = ?, finished_at = ?, error = ? WHERE status = ?
	`, RunFailed, storeTime(time.Now()), "the server stopped during this run", RunRunning)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

const runColumns = `id, schedule_id, run_trigger, status, started_at, finished_at, duration_ms, size_bytes,
	error, details_json`

func scanScheduleRun(row interface{ Scan(...interface{}) error }) (*ScheduleRun, error) {
	var run ScheduleRun
	var started, details string
	var finished sql.NullString
	if err := row.Scan(&run.ID, &run.ScheduleID, &run.Trigger, &run.Status, &started, &finished,
		&run.DurationMs, &run.SizeBytes, &run.Error, &details); err != nil {
		return nil, err
	}
	run.StartedAt = readTime(started)
	run.FinishedAt = readTimePtr(finished)
	if details != "" {
		run.Details = json.RawMessage(details)
	}
	return &run, nil
}

// ListScheduleRuns reads the latest runs of a schedule, the latest first.
func (s *Store) ListScheduleRuns(ctx context.Context, scheduleID string, limit int) ([]ScheduleRun, error) {
	if s == nil || s.db == nil {
		return nil, nil
	}
	if limit <= 0 || limit > keptRuns {
		limit = keptRuns
	}
	rows, err := s.queryRows(ctx, `SELECT `+runColumns+` FROM server_schedule_runs
		WHERE schedule_id = ? ORDER BY id DESC LIMIT ?`, scheduleID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []ScheduleRun{}
	for rows.Next() {
		run, err := scanScheduleRun(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, *run)
	}
	return list, rows.Err()
}

// LastScheduleRuns reads the latest run of every schedule that has one, a
// skipped occurrence aside (it hides no failure that came before it), and
// the latest skipped occurrence that came after it, if any.
func (s *Store) LastScheduleRuns(ctx context.Context) (last, skippedSince map[string]ScheduleRun, err error) {
	if s == nil || s.db == nil {
		return nil, nil, nil
	}
	read := func(query string, args ...interface{}) (map[string]ScheduleRun, error) {
		rows, err := s.queryRows(ctx, query, args...)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		out := map[string]ScheduleRun{}
		for rows.Next() {
			run, err := scanScheduleRun(rows)
			if err != nil {
				return nil, err
			}
			out[run.ScheduleID] = *run
		}
		return out, rows.Err()
	}
	if last, err = read(`SELECT `+runColumns+` FROM server_schedule_runs WHERE id IN (
		SELECT MAX(id) FROM server_schedule_runs WHERE status <> ? GROUP BY schedule_id)`, RunSkipped); err != nil {
		return nil, nil, err
	}
	skipped, err := read(`SELECT `+runColumns+` FROM server_schedule_runs WHERE id IN (
		SELECT MAX(id) FROM server_schedule_runs WHERE status = ? GROUP BY schedule_id)`, RunSkipped)
	if err != nil {
		return nil, nil, err
	}
	skippedSince = map[string]ScheduleRun{}
	for id, skip := range skipped {
		if run, ok := last[id]; !ok {
			last[id] = skip // only skipped occurrences so far
		} else if skip.ID > run.ID {
			skippedSince[id] = skip
		}
	}
	return last, skippedSince, nil
}

func nonNilStrings(v []string) []string {
	if v == nil {
		return []string{}
	}
	return v
}
