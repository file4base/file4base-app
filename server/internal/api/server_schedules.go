package api

import (
	"context"
	"database/sql"
	sqldriver "database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/file4base/file4base-app/server/internal/control"
	"github.com/file4base/file4base-app/server/internal/cronexpr"
	"github.com/file4base/file4base-app/server/internal/dbal"
	"github.com/file4base/file4base-app/server/internal/telemetry"
)

// Server schedules (#188, #204), FileMaker Server's Schedules: backups of
// some or all of the server's solutions, kept to a number of copies, and
// their maintenance, run by one goroutine of the server, one job at a time.
//
// One server process runs them: the one holding the scheduler lease in the
// control store, which it renews while it runs. Others over the same store
// run none, and take the lease over once it lapses. Run-now requests are
// kept in the store, so any process can ask for one.
//
// A schedule's next run is stored with it, in the control store, and is
// moved to the following occurrence before the run starts, so a run is
// never repeated, not even when the server stops during it. An occurrence
// that cannot start within missedAfter of its time (the server was down or
// suspended, or another run was going) is recorded as skipped and not run
// late: a server started after a weekend off runs nothing it missed, and a
// long backup does not push a night's maintenance into the morning. An
// occurrence that came while the schedule itself was running is skipped
// too, if that run succeeded. Each run is bounded (RunTimeout), so a run
// that hangs holds the others back for that long at most.

// ScheduleOptions starts the server schedules.
type ScheduleOptions struct {
	// Context runs them until it ends.
	Context context.Context
	// Interval is how often due schedules are looked for (default 20 s).
	Interval time.Duration
	// Location is the time zone their times are read in (default the
	// server's, TZ).
	Location *time.Location
	// RunTimeout bounds each run (default DefaultScheduleRunTimeout): a run
	// still going then is stopped and recorded as failed.
	RunTimeout time.Duration
	// LockTimeout bounds how long a maintenance waits for a lock on a table
	// (default DefaultScheduleLockTimeout): PostgreSQL's lock_timeout,
	// MariaDB's lock_wait_timeout; on SQLite, the time PRAGMA optimize
	// may take, which it spends waiting for the writer lock.
	LockTimeout time.Duration
	// LeaseTTL is how long the scheduler lease lasts unless renewed
	// (default 2 min); it is renewed every quarter of it. Tests shorten it.
	LeaseTTL time.Duration
	// Now is the clock the schedules are read with. Tests set it; the
	// lease always runs on the real clock.
	Now func() time.Time
	// Stopped, if set, is closed once the scheduler has stopped and its
	// last run is recorded.
	Stopped chan struct{}
}

// The default bounds of a scheduled run, and of a maintenance's wait for a
// lock.
const (
	DefaultScheduleRunTimeout  = 6 * time.Hour
	DefaultScheduleLockTimeout = time.Minute
	defaultSchedulerLeaseTTL   = 2 * time.Minute
)

// missedAfter is how late a run can start: an occurrence older than that
// was missed (the server was down or suspended, or busy with another run)
// and is skipped. A server restarted within it (an upgrade) still runs the
// occurrence.
const missedAfter = 5 * time.Minute

// The maintenance operations.
const (
	maintenanceVacuumAnalyze = "vacuum_analyze"
	maintenanceAnalyze       = "analyze"
)

var errScheduleBusy = errors.New("this schedule is running; delete it once its run ends")

// errLeaseLost stops a run whose process can no longer renew the scheduler
// lease: another process may be about to take it over.
var errLeaseLost = errors.New("the server could not renew its scheduler lease, so another server process may run the schedules: the run was stopped")

type serverScheduler struct {
	h           *ServerAdminHandler
	interval    time.Duration
	runTimeout  time.Duration
	lockTimeout time.Duration
	leaseTTL    time.Duration
	loc         *time.Location
	now         func() time.Time
	wake        chan struct{}
	holder      string // this process, as the lease names it

	// mu guards what follows.
	mu      sync.Mutex
	started bool
	// leaseUntil is when the lease this process holds lapses (real clock);
	// fresh, that it was just taken, and that what the process before it
	// left is still to be recorded.
	leaseUntil time.Time
	fresh      bool
	// The run going on: when it began (real clock), and how to stop it.
	runStarted time.Time
	cancelRun  context.CancelCauseFunc
	// pending are run outcomes the store could not record yet.
	pending []control.ScheduleRun
}

func newServerScheduler(h *ServerAdminHandler) *serverScheduler {
	return &serverScheduler{
		h: h, interval: 20 * time.Second, loc: time.Local,
		runTimeout: DefaultScheduleRunTimeout, lockTimeout: DefaultScheduleLockTimeout, leaseTTL: defaultSchedulerLeaseTTL,
		now:    func() time.Time { return time.Now().UTC() },
		wake:   make(chan struct{}, 1),
		holder: uuid.NewString(),
	}
}

// StartSchedules runs the server schedules until opts.Context ends, while
// this process holds the scheduler lease. It starts them once: a second
// call does nothing.
func (h *ServerAdminHandler) StartSchedules(opts ScheduleOptions) {
	s := h.scheduler
	s.mu.Lock()
	if s.started {
		s.mu.Unlock()
		return
	}
	if opts.Interval > 0 {
		s.interval = opts.Interval
	}
	if opts.Location != nil {
		s.loc = opts.Location
	}
	if opts.RunTimeout > 0 {
		s.runTimeout = opts.RunTimeout
	}
	if opts.LockTimeout > 0 {
		s.lockTimeout = opts.LockTimeout
	}
	if opts.LeaseTTL > 0 {
		s.leaseTTL = opts.LeaseTTL
	}
	if opts.Now != nil {
		s.now = opts.Now
	}
	s.started = true
	s.mu.Unlock()
	// The lease is taken before the server answers, so that a process
	// that runs the schedules says so from its first request.
	s.renewLease(opts.Context)
	go s.run(opts.Context, opts.Stopped)
}

func (s *serverScheduler) logf(format string, args ...interface{}) {
	log.Printf("server schedules: "+format, args...)
}

func (s *serverScheduler) run(ctx context.Context, stopped chan struct{}) {
	defer func() {
		// The lease is given up, so that another process can take over at
		// once.
		endCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		s.flushPending(endCtx)
		if err := s.h.controlStore.ReleaseSchedulerLease(endCtx, s.holder); err != nil {
			s.logf("the scheduler lease could not be released; another process takes it once it lapses: %v", err)
		}
		s.mu.Lock()
		s.started, s.leaseUntil = false, time.Time{}
		s.mu.Unlock()
		if stopped != nil {
			close(stopped)
		}
	}()
	beats := make(chan struct{})
	go func() {
		defer close(beats)
		s.heartbeat(ctx)
	}()
	defer func() { <-beats }()

	ticker := time.NewTicker(s.interval)
	defer ticker.Stop()
	for {
		s.cycle(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-s.wake:
		}
	}
}

// heartbeat renews the lease every quarter of its life, runs or not.
func (s *serverScheduler) heartbeat(ctx context.Context) {
	ticker := time.NewTicker(s.leaseTTL / 4)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.renewLease(ctx)
		}
	}
}

// renewLease takes or renews the scheduler lease. A run goes on only while
// the lease is safely held, and a run that outlives its bound by the life
// of the lease, as one that ignores being stopped would, lets the lease
// lapse: the schedules then show as not running, and another process can
// take them over.
func (s *serverScheduler) renewLease(ctx context.Context) {
	s.mu.Lock()
	stuck := !s.runStarted.IsZero() && time.Since(s.runStarted) > s.runTimeout+s.leaseTTL
	s.mu.Unlock()
	if stuck {
		s.logf("a run has gone on %s past its bound and does not stop: the scheduler lease is let go", s.leaseTTL)
	} else {
		now := time.Now()
		held, fresh, err := s.h.controlStore.AcquireSchedulerLease(ctx, s.holder, now, s.leaseTTL)
		s.mu.Lock()
		switch {
		case err != nil:
			if ctx.Err() == nil {
				s.logf("the scheduler lease could not be renewed: %v", err)
			}
		case !held:
			s.leaseUntil = time.Time{}
		default:
			if fresh {
				s.fresh = true
			}
			s.leaseUntil = now.Add(s.leaseTTL)
		}
		s.mu.Unlock()
	}
	s.mu.Lock()
	if s.cancelRun != nil && !s.holdsLeaseLocked() {
		s.cancelRun(errLeaseLost)
	}
	s.mu.Unlock()
}

// holdsLeaseLocked says whether the lease is held with a quarter of its
// life to spare, which is when another process may soon take it.
func (s *serverScheduler) holdsLeaseLocked() bool {
	return time.Now().Add(s.leaseTTL / 4).Before(s.leaseUntil)
}

func (s *serverScheduler) holdsLease() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.holdsLeaseLocked()
}

// cycle runs, while this process holds the lease, what is due and what was
// asked for, one after the other, until nothing is left.
func (s *serverScheduler) cycle(ctx context.Context) {
	s.flushPending(ctx)
	if !s.holdsLease() {
		return
	}
	s.mu.Lock()
	fresh := s.fresh
	s.fresh = false
	s.mu.Unlock()
	if fresh {
		store := s.h.controlStore
		n, err := store.InterruptScheduleRuns(ctx)
		if err != nil {
			s.logf("the runs the server stopped during could not be recorded: %v", err)
			s.mu.Lock()
			s.fresh = true // tried again before anything runs
			s.mu.Unlock()
			return
		}
		if n > 0 {
			s.logf("%d run(s) were stopped by the last shutdown, or by the loss of the scheduler lease", n)
		}
		s.skipMissed(ctx)
	}
	busy := false
	for ctx.Err() == nil && s.holdsLease() && s.step(ctx, busy) {
		busy = true
	}
}

// flushPending records the run outcomes the store could not record when
// their runs ended.
func (s *serverScheduler) flushPending(ctx context.Context) {
	s.mu.Lock()
	pending := s.pending
	s.pending = nil
	s.mu.Unlock()
	var left []control.ScheduleRun
	for _, run := range pending {
		if err := s.h.controlStore.FinishScheduleRun(ctx, run); err != nil {
			left = append(left, run)
		}
	}
	if len(left) > 0 {
		s.mu.Lock()
		s.pending = append(left, s.pending...)
		s.mu.Unlock()
	}
}

// skipMissed records the occurrences that passed while no process ran the
// schedules and moves their schedules on, without running them: one
// skipped run per schedule, from the first occurrence missed.
func (s *serverScheduler) skipMissed(ctx context.Context) {
	list, err := s.h.controlStore.ListSchedules(ctx)
	if err != nil {
		s.logf("the schedules could not be read: %v", err)
		return
	}
	now := s.now()
	for _, sc := range list {
		// A Run Now asked for before the server stopped is not run when it
		// starts again, hours later perhaps, as an occurrence is not.
		if r := sc.RunRequestedAt; r != nil && now.Sub(*r) > missedAfter {
			why := fmt.Sprintf("its Run Now, asked for at %s, was still waiting when the server stopped", s.format(*r))
			if _, _, err := s.h.controlStore.ClaimRequestedRun(ctx, sc.ID, *r,
				control.ScheduleRun{ScheduleID: sc.ID, Trigger: scheduleTriggerManual, Status: control.RunSkipped,
					StartedAt: *r, Error: why}); err != nil {
				s.logf("%s: its skipped Run Now could not be recorded: %v", sc.Name, err)
			}
		}
		if !sc.Enabled || sc.NextRunAt == nil || now.Sub(*sc.NextRunAt) <= missedAfter {
			continue
		}
		s.skip(ctx, sc, *sc.NextRunAt, now, fmt.Sprintf("the server was not running at %s",
			s.format(*sc.NextRunAt)))
	}
}

func (s *serverScheduler) format(t time.Time) string {
	return t.In(s.loc).Format("2006-01-02 15:04 MST")
}

// skip records that sc's occurrence due was not run, and moves sc to its
// next one after now.
func (s *serverScheduler) skip(ctx context.Context, sc control.ServerSchedule, due, now time.Time, why string) {
	claimed, _, err := s.h.controlStore.ClaimScheduleRun(ctx, sc.ID, due, s.nextAfter(sc.Cron, now),
		control.ScheduleRun{ScheduleID: sc.ID, Trigger: scheduleTriggerSchedule, Status: control.RunSkipped,
			StartedAt: due, Error: why})
	if err != nil {
		s.logf("%s: its skipped occurrence could not be recorded: %v", sc.Name, err)
		return
	}
	if claimed != nil {
		s.h.recordAudit("schedule", "Skip Scheduled Job", "scheduler", "", sc.Name, "warning", why)
	}
}

func (s *serverScheduler) nextAfter(expr string, t time.Time) *time.Time {
	cron, err := cronexpr.Parse(expr)
	if err != nil {
		return nil
	}
	n := cron.NextIn(t, s.loc)
	if n.IsZero() {
		return nil
	}
	return &n
}

const (
	scheduleTriggerSchedule = "schedule"
	scheduleTriggerManual   = "manual"
)

// step runs one thing: the first schedule due, else the oldest run now
// asked for. An occurrence too late to run is skipped on the way: busy
// says whether a run of this cycle kept it from starting. It says whether
// it ran something (or found the store changed under it), and so whether
// to look again.
func (s *serverScheduler) step(ctx context.Context, busy bool) bool {
	store := s.h.controlStore
	list, err := store.ListSchedules(ctx)
	if err != nil {
		s.logf("the schedules could not be read: %v", err)
		return false
	}
	now := s.now()
	for _, sc := range list {
		if ctx.Err() != nil {
			return false
		}
		if !sc.Enabled || sc.NextRunAt == nil || sc.NextRunAt.After(now) {
			continue
		}
		due := *sc.NextRunAt
		if now.Sub(due) > missedAfter {
			why := fmt.Sprintf("it was due at %s, and the server could not start it until %s (it was stopped or suspended); it is not run late",
				s.format(due), s.format(now))
			if busy {
				why = fmt.Sprintf("it was due at %s, while another run went on until %s; it is not run late",
					s.format(due), s.format(now))
			}
			s.skip(ctx, sc, due, now, why)
			continue
		}
		// The claim gives the schedule as it is now: a change saved since
		// the list was read (its retention) applies to this run.
		claimed, runID, err := store.ClaimScheduleRun(ctx, sc.ID, due, s.nextAfter(sc.Cron, now),
			control.ScheduleRun{ScheduleID: sc.ID, Trigger: scheduleTriggerSchedule, StartedAt: now})
		if err != nil {
			s.logf("%s could not be claimed: %v", sc.Name, err)
			continue
		}
		if claimed == nil {
			continue // claimed, changed or deleted meanwhile
		}
		s.runOne(ctx, *claimed, scheduleTriggerSchedule, runID, now)
		return true
	}

	var asked *control.ServerSchedule
	for i := range list {
		if r := list[i].RunRequestedAt; r != nil && (asked == nil || r.Before(*asked.RunRequestedAt)) {
			asked = &list[i]
		}
	}
	if asked == nil || ctx.Err() != nil {
		return false
	}
	claimed, runID, err := store.ClaimRequestedRun(ctx, asked.ID, *asked.RunRequestedAt,
		control.ScheduleRun{ScheduleID: asked.ID, Trigger: scheduleTriggerManual, StartedAt: now})
	if err != nil {
		// The request stays in the store, and is tried again.
		s.logf("%s: its run now could not be started, and is tried again: %v", asked.Name, err)
		return false
	}
	if claimed != nil {
		s.runOne(ctx, *claimed, scheduleTriggerManual, runID, now)
	}
	return true
}

// skipOverlap skips the occurrence of id that came while its run, begun at
// started, was going, and succeeded: it is not run again so soon.
func (s *serverScheduler) skipOverlap(ctx context.Context, id string, started time.Time) {
	after, err := s.h.controlStore.GetSchedule(ctx, id)
	now := s.now()
	if err != nil || !after.Enabled || after.NextRunAt == nil || after.NextRunAt.After(now) || !after.NextRunAt.After(started) {
		return
	}
	s.skip(ctx, *after, *after.NextRunAt, now, "its previous run was still running")
}

// scheduleTarget is what one run did with one solution.
type scheduleTarget struct {
	Database  string   `json:"database"`
	Status    string   `json:"status"`
	BackupID  string   `json:"backup_id,omitempty"`
	SizeBytes int64    `json:"size_bytes,omitempty"`
	Removed   []string `json:"removed,omitempty"`
	Error     string   `json:"error,omitempty"`
}

// runOne runs sc, begun at started, and records the outcome of its run
// runID. It is stopped after the run bound, or once the lease is lost.
func (s *serverScheduler) runOne(ctx context.Context, sc control.ServerSchedule, trigger string, runID int64, started time.Time) {
	store := s.h.controlStore
	began := time.Now()
	run := control.ScheduleRun{ID: runID, ScheduleID: sc.ID, Trigger: trigger}

	timed, stopTimer := context.WithTimeoutCause(ctx, s.runTimeout, fmt.Errorf(
		"the run was stopped after %s, the longest a run may take (FILE4BASE_SERVER_SCHEDULE_TIMEOUT)", s.runTimeout))
	runCtx, stop := context.WithCancelCause(timed)
	s.mu.Lock()
	s.runStarted, s.cancelRun = began, stop
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.runStarted, s.cancelRun = time.Time{}, nil
		s.mu.Unlock()
		stop(nil)
		stopTimer()
	}()

	targets, unreadable, err := s.targets(runCtx, sc)
	results := unreadable
	if err == nil {
		for _, db := range targets {
			if runCtx.Err() != nil {
				break
			}
			results = append(results, s.runFor(runCtx, sc, db, started))
		}
	}

	// The run is recorded even if the server is stopping.
	recordCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	run.Status = control.RunSuccess
	var failures []string
	for _, r := range results {
		run.SizeBytes += r.SizeBytes
		if r.Status != control.RunSuccess {
			failures = append(failures, r.Database+": "+r.Error)
		}
	}
	switch {
	case ctx.Err() != nil:
		run.Status, run.Error = control.RunFailed, "the server stopped during this run"
	case runCtx.Err() != nil:
		run.Status, run.Error = control.RunFailed, context.Cause(runCtx).Error()
		if len(failures) > 0 {
			run.Error += "; " + strings.Join(failures, "; ")
		}
	case err != nil:
		run.Status, run.Error = control.RunFailed, err.Error()
	case len(results) == 0:
		run.Status, run.Error = control.RunSkipped, "there is no solution to act on"
	case len(failures) > 0:
		run.Status = control.RunFailed
		run.Error = fmt.Sprintf("%d of %d solutions failed: %s", len(failures), len(results), strings.Join(failures, "; "))
	}
	run.Details, _ = json.Marshal(results)
	finished := s.now()
	run.FinishedAt = &finished
	run.DurationMs = time.Since(began).Milliseconds()
	if err := store.FinishScheduleRun(recordCtx, run); err != nil {
		// Kept, and recorded once the store answers: the run is not left
		// as running.
		s.logf("%s: the outcome of its run could not be recorded yet: %v", sc.Name, err)
		s.mu.Lock()
		s.pending = append(s.pending, run)
		s.mu.Unlock()
	}
	status := "success"
	if run.Status != control.RunSuccess {
		status = "failure"
		s.logf("%s %s: %s", sc.Name, run.Status, run.Error)
	}
	s.h.recordAudit("schedule", "Run Scheduled Job", "scheduler", "", sc.Name, status,
		fmt.Sprintf("%s run of %s %q: %s %s", trigger, sc.Type, sc.Name, run.Status, run.Error))
	if run.Status == control.RunSuccess && ctx.Err() == nil {
		s.skipOverlap(ctx, sc.ID, started)
	}
}

// targets are the solutions sc acts on: those it names, or every solution
// on the server. A database that could not be checked is not left out: it
// is given as a failure of the run.
func (s *serverScheduler) targets(ctx context.Context, sc control.ServerSchedule) ([]string, []scheduleTarget, error) {
	if len(sc.Databases) > 0 {
		return sc.Databases, nil, nil
	}
	all, err := s.h.dbMgr.ListDatabases(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("the solutions of the server could not be listed: %w", err)
	}
	var out []string
	var unreadable []scheduleTarget
	for _, db := range all {
		if dbal.IsProtectedDatabase(db) {
			continue
		}
		solution, err := s.h.isSolution(ctx, db)
		if err != nil {
			unreadable = append(unreadable, scheduleTarget{Database: db, Status: control.RunFailed,
				Error: "it could not be checked: " + err.Error()})
			continue
		}
		if solution {
			out = append(out, db)
		}
	}
	sort.Strings(out)
	return out, unreadable, nil
}

// isSolution says whether db has a File4Base catalog. An error is a
// database that could not be checked, not one without a catalog.
func (h *ServerAdminHandler) isSolution(ctx context.Context, db string) (bool, error) {
	driver, err := h.dbMgr.DriverFor(ctx, db)
	if err != nil {
		return false, err
	}
	q := `SELECT COUNT(*) FROM information_schema.tables WHERE table_schema = current_schema() AND table_name = 'sys_users'`
	switch h.dbMgr.Engine() {
	case dbal.EngineMariaDB:
		q = `SELECT COUNT(*) FROM information_schema.tables WHERE table_schema = DATABASE() AND table_name = 'sys_users'`
	case dbal.EngineSQLite:
		q = `SELECT COUNT(*) FROM sqlite_schema WHERE type = 'table' AND name = 'sys_users'`
	}
	var n int
	if err := driver.DB().QueryRowContext(ctx, q).Scan(&n); err != nil {
		return false, err
	}
	return n > 0, nil
}

// runFor runs sc, begun at started, on db.
func (s *serverScheduler) runFor(ctx context.Context, sc control.ServerSchedule, db string, started time.Time) scheduleTarget {
	res := scheduleTarget{Database: db, Status: control.RunSuccess}
	fail := func(err error) scheduleTarget {
		res.Status, res.Error = control.RunFailed, err.Error()
		return res
	}
	solution, err := s.h.isSolution(ctx, db)
	if err != nil {
		return fail(fmt.Errorf("it could not be reached: %w", err))
	}
	if !solution {
		return fail(errors.New("it is not a File4Base solution"))
	}
	switch sc.Type {
	case control.ScheduleBackup:
		done, ok := s.h.beginBackup(db)
		if !ok {
			return fail(errors.New("a restore of it was running"))
		}
		defer done()
		rec, err := s.h.writeSnapshotFor(ctx, db, "scheduled", "scheduler",
			"Scheduled backup "+sc.Name, "scheduled", sc.ID, s.now())
		if err != nil {
			return fail(err)
		}
		res.BackupID, res.SizeBytes = rec.ID, rec.SizeBytes
		removed, err := s.h.pruneScheduledBackups(sc, db, rec.ID, started)
		res.Removed = removed
		if err != nil {
			return fail(fmt.Errorf("backed up as %s, but the older backups could not be removed: %w", rec.ID, err))
		}
	case control.ScheduleMaintenance:
		// As a backup does, a maintenance holds a restore of db off.
		done, ok := s.h.beginBackup(db)
		if !ok {
			return fail(errors.New("a restore of it was running"))
		}
		defer done()
		if err := s.h.optimizeDatabase(ctx, db, sc.Operation, s.lockTimeout); err != nil {
			return fail(err)
		}
	default:
		return fail(fmt.Errorf("a %s schedule cannot run", sc.Type))
	}
	return res
}

// pruneScheduledBackups keeps the sc.Keep latest backups sc made of db,
// written the latest, and deletes the others. Only regular files named as
// that schedule's backups are read, and only backups of that schedule and
// of that very database are counted or deleted: manual, pre-update,
// pre-restore and uploaded backups never are. A backup made since the run
// began at started, the second it began included, is never deleted: it is
// another run's, one that may still be going.
func (h *ServerAdminHandler) pruneScheduledBackups(sc control.ServerSchedule, db, latest string, started time.Time) ([]string, error) {
	if sc.Keep <= 0 {
		return nil, nil
	}
	entries, err := os.ReadDir(h.backupsDir)
	if err != nil {
		return nil, err
	}
	prefix := "bkp_" + db + "_"
	type found struct{ id, created string }
	var mine []found
	for _, e := range entries {
		name := e.Name()
		id := strings.TrimSuffix(name, ".f4b.json")
		if !e.Type().IsRegular() || id == name || id == latest || !strings.HasPrefix(id, prefix) || !strings.Contains(id, "_scheduled") {
			continue
		}
		hdr, err := readBackupHeader(filepath.Join(h.backupsDir, name))
		if err != nil || hdr.Type != "scheduled" || hdr.ScheduleID != sc.ID || hdr.Database != db {
			continue
		}
		created, err := time.Parse(time.RFC3339, hdr.CreatedAt)
		if err != nil || !created.Before(started.Truncate(time.Second)) {
			continue
		}
		mine = append(mine, found{id, hdr.CreatedAt})
	}
	sort.Slice(mine, func(i, j int) bool {
		if mine[i].created != mine[j].created {
			return mine[i].created > mine[j].created
		}
		return mine[i].id > mine[j].id
	})
	// The backup just written is the first kept.
	var removed []string
	for i := sc.Keep - 1; i < len(mine); i++ {
		if err := os.Remove(filepath.Join(h.backupsDir, mine[i].id+".f4b.json")); err != nil && !errors.Is(err, os.ErrNotExist) {
			return removed, err
		}
		removed = append(removed, mine[i].id)
	}
	return removed, nil
}

// optimizeDatabase refreshes the planner statistics of db: VACUUM ANALYZE
// or ANALYZE on PostgreSQL, ANALYZE TABLE of every table on MariaDB (which
// has no VACUUM; OPTIMIZE TABLE rebuilds tables and is not run), PRAGMA
// optimize on SQLite. With
// lockWait, a table whose lock it waits for longer than that fails it
// rather than holding it for as long as the lock is held.
func (h *ServerAdminHandler) optimizeDatabase(ctx context.Context, db, op string, lockWait time.Duration) error {
	driver, err := h.dbMgr.DriverFor(ctx, db)
	if err != nil {
		return fmt.Errorf("the database is not reachable: %w", err)
	}
	postgres := h.dbMgr.Engine() == dbal.EnginePostgres
	if h.dbMgr.Engine() == dbal.EngineSQLite {
		// VACUUM would rewrite the whole file holding the writer lock;
		// optimize refreshes the statistics the planner needs, bounded by
		// analysis_limit, so that what lockWait bounds is in practice its
		// wait for the database's writer lock.
		runCtx := ctx
		if lockWait > 0 {
			var cancel context.CancelFunc
			runCtx, cancel = context.WithTimeout(ctx, lockWait)
			defer cancel()
		}
		if _, err := driver.DB().ExecContext(runCtx, "PRAGMA analysis_limit = 1000; PRAGMA optimize = 0x10002"); err != nil {
			if ctx.Err() == nil && errors.Is(runCtx.Err(), context.DeadlineExceeded) {
				return fmt.Errorf("PRAGMA optimize failed: lock wait timeout exceeded (%s)", lockWait)
			}
			return fmt.Errorf("PRAGMA optimize failed: %w", err)
		}
		return nil
	}
	// One connection, so that the lock wait limit set on it applies to the
	// statements, and is put back before the pool has it again.
	conn, err := driver.DB().Conn(ctx)
	if err != nil {
		return fmt.Errorf("the database is not reachable: %w", err)
	}
	defer conn.Close()
	if lockWait > 0 {
		set := fmt.Sprintf("SET lock_timeout = %d", max(lockWait.Milliseconds(), 1))
		reset := "RESET lock_timeout"
		if !postgres {
			set = fmt.Sprintf("SET SESSION lock_wait_timeout = %d", max(int64(lockWait/time.Second), 1))
			reset = "SET SESSION lock_wait_timeout = DEFAULT"
		}
		if _, err := conn.ExecContext(ctx, set); err != nil {
			return fmt.Errorf("the lock wait limit could not be set: %w", err)
		}
		defer func() {
			resetCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			if _, err := conn.ExecContext(resetCtx, reset); err != nil {
				// The connection is dropped rather than pooled with the limit.
				_ = conn.Raw(func(interface{}) error { return sqldriver.ErrBadConn })
			}
		}()
	}
	if postgres {
		stmt := "ANALYZE"
		if op != maintenanceAnalyze {
			stmt = "VACUUM ANALYZE"
		}
		if _, err := conn.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("%s failed: %w", stmt, err)
		}
		return nil
	}
	rows, err := conn.QueryContext(ctx, `SELECT table_name FROM information_schema.tables
		WHERE table_schema = DATABASE() AND table_type = 'BASE TABLE' ORDER BY table_name`)
	if err != nil {
		return fmt.Errorf("the tables could not be listed: %w", err)
	}
	var tables []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			rows.Close()
			return err
		}
		tables = append(tables, "`"+strings.ReplaceAll(name, "`", "``")+"`")
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for start := 0; start < len(tables); start += 50 {
		end := start + 50
		if end > len(tables) {
			end = len(tables)
		}
		if err := analyzeTables(ctx, conn, tables[start:end]); err != nil {
			return err
		}
	}
	return nil
}

// analyzeTables runs ANALYZE TABLE, which reports a table it could not
// analyze as a row of its result rather than as an error.
func analyzeTables(ctx context.Context, conn *sql.Conn, tables []string) error {
	rows, err := conn.QueryContext(ctx, "ANALYZE TABLE "+strings.Join(tables, ", "))
	if err != nil {
		return fmt.Errorf("ANALYZE TABLE failed: %w", err)
	}
	defer rows.Close()
	cols, _ := rows.Columns()
	for rows.Next() {
		vals := make([]interface{}, len(cols))
		texts := make([]*string, len(cols))
		for i := range vals {
			texts[i] = new(string)
			vals[i] = &nullableText{dst: texts[i]}
		}
		if err := rows.Scan(vals...); err != nil {
			return err
		}
		// Table, Op, Msg_type, Msg_text. A table that could not be
		// analyzed has an error row, or a status other than OK and
		// "Table is already up to date" ("Operation failed").
		if len(cols) >= 4 {
			kind, text := strings.ToLower(*texts[2]), *texts[3]
			failed := kind == "error" ||
				(kind == "status" && !strings.EqualFold(text, "OK") && !strings.Contains(strings.ToLower(text), "up to date"))
			if failed {
				return fmt.Errorf("ANALYZE TABLE %s: %s", *texts[0], text)
			}
		}
	}
	return rows.Err()
}

// nullableText scans any value as text, NULL as "".
type nullableText struct{ dst *string }

func (n *nullableText) Scan(v interface{}) error {
	switch t := v.(type) {
	case nil:
		*n.dst = ""
	case []byte:
		*n.dst = string(t)
	default:
		*n.dst = fmt.Sprint(t)
	}
	return nil
}

// ---- HTTP ------------------------------------------------------------------

// scheduleView is a schedule as the API answers it.
type scheduleView struct {
	control.ServerSchedule
	Running bool                 `json:"running"`
	Queued  bool                 `json:"queued"`
	LastRun *control.ScheduleRun `json:"last_run"`
	// LastSkip is an occurrence skipped since LastRun, which it does not
	// hide.
	LastSkip *control.ScheduleRun `json:"last_skip,omitempty"`
}

// scheduleState is what the views of the schedules are made with.
type scheduleState struct {
	last, skipped map[string]control.ScheduleRun
	running       map[string]bool
	leaseHeld     bool
}

// readScheduleState reads it. A run counts as going only while a process
// holds the scheduler lease: one left as running by a process that stopped
// is recorded as failed when the next one takes the lease.
func (h *ServerAdminHandler) readScheduleState(ctx context.Context) (scheduleState, error) {
	var st scheduleState
	var err error
	if st.last, st.skipped, err = h.controlStore.LastScheduleRuns(ctx); err != nil {
		return st, err
	}
	if st.running, err = h.controlStore.RunningSchedules(ctx); err != nil {
		return st, err
	}
	st.leaseHeld, err = h.controlStore.SchedulerLeaseHeld(ctx, time.Now())
	return st, err
}

func (st scheduleState) view(sc control.ServerSchedule) scheduleView {
	v := scheduleView{ServerSchedule: sc, Running: st.leaseHeld && st.running[sc.ID], Queued: sc.RunRequestedAt != nil}
	if run, ok := st.last[sc.ID]; ok {
		v.LastRun = &run
	}
	if skip, ok := st.skipped[sc.ID]; ok {
		v.LastSkip = &skip
	}
	return v
}

// writeScheduleView answers sc as it is now.
func (h *ServerAdminHandler) writeScheduleView(w http.ResponseWriter, r *http.Request, status int, id string) {
	saved, err := h.controlStore.GetSchedule(r.Context(), id)
	if err != nil {
		h.writeScheduleError(w, r, err)
		return
	}
	st, err := h.readScheduleState(r.Context())
	if err != nil {
		telemetry.WriteProblem(w, r, http.StatusInternalServerError, "Schedules Unavailable", err.Error())
		return
	}
	writeJSON(w, status, st.view(*saved))
}

// ListSchedules lists the server schedules with their next and last runs.
func (h *ServerAdminHandler) ListSchedules(w http.ResponseWriter, r *http.Request) {
	list, err := h.controlStore.ListSchedules(r.Context())
	if err != nil {
		telemetry.WriteProblem(w, r, http.StatusInternalServerError, "Schedules Unavailable", err.Error())
		return
	}
	st, err := h.readScheduleState(r.Context())
	if err != nil {
		telemetry.WriteProblem(w, r, http.StatusInternalServerError, "Schedules Unavailable", err.Error())
		return
	}
	views := make([]scheduleView, 0, len(list))
	for _, sc := range list {
		views = append(views, st.view(sc))
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"schedules": views, "time_zone": TimeZoneName(h.scheduler.loc), "scheduler_running": st.leaseHeld,
	})
}

// TimeZoneName names loc for an administrator: its IANA name, also for the
// server's own zone, which Go names "Local" when TZ is unset (the target of
// /etc/localtime, or /etc/timezone), else its offset from UTC now.
func TimeZoneName(loc *time.Location) string {
	if loc == nil {
		return "UTC"
	}
	if name := loc.String(); name != "Local" {
		return name
	}
	valid := func(name string) bool {
		if name == "" {
			return false
		}
		z, err := time.LoadLocation(name)
		if err != nil {
			return false
		}
		// The same rules as loc's, now and in six months.
		now := time.Now()
		for _, t := range []time.Time{now, now.AddDate(0, 6, 0)} {
			_, a := t.In(z).Zone()
			_, b := t.In(loc).Zone()
			if a != b {
				return false
			}
		}
		return true
	}
	if target, err := filepath.EvalSymlinks("/etc/localtime"); err == nil {
		if i := strings.LastIndex(target, "zoneinfo/"); i >= 0 && valid(target[i+len("zoneinfo/"):]) {
			return target[i+len("zoneinfo/"):]
		}
	}
	if raw, err := os.ReadFile("/etc/timezone"); err == nil && valid(strings.TrimSpace(string(raw))) {
		return strings.TrimSpace(string(raw))
	}
	_, offset := time.Now().In(loc).Zone()
	sign := "+"
	if offset < 0 {
		sign, offset = "-", -offset
	}
	return fmt.Sprintf("UTC%s%02d:%02d", sign, offset/3600, offset%3600/60)
}

// scheduleInput is what creating or changing a schedule sends; a change
// leaves out what it keeps.
type scheduleInput struct {
	Name      *string   `json:"name"`
	Type      *string   `json:"type"`
	Databases *[]string `json:"databases"`
	Cron      *string   `json:"cron"`
	Keep      *int      `json:"keep"`
	Operation *string   `json:"operation"`
	Enabled   *bool     `json:"enabled"`
}

// applyScheduleInput checks in and applies it to sc, a schedule being
// created when creating is true. It says whether sc's timing (its cron or
// whether it is enabled) changed, and so its next run.
func (h *ServerAdminHandler) applyScheduleInput(ctx context.Context, sc *control.ServerSchedule, in scheduleInput, creating bool) (bool, error) {
	prevCron, prevEnabled := sc.Cron, sc.Enabled
	if in.Name != nil {
		sc.Name = strings.TrimSpace(*in.Name)
	}
	if sc.Name == "" {
		return false, errors.New("a schedule needs a name")
	}
	if in.Type != nil {
		sc.Type = strings.TrimSpace(*in.Type)
	}
	switch sc.Type {
	case control.ScheduleBackup, control.ScheduleMaintenance:
	case "script":
		return false, errors.New("script schedules need the server-side script engine, which File4Base does not have yet (#204)")
	default:
		return false, fmt.Errorf("a schedule is a backup or a maintenance, not %q", sc.Type)
	}
	if in.Cron != nil {
		cron, err := cronexpr.Parse(*in.Cron)
		if err != nil {
			return false, err
		}
		sc.Cron = cron.String()
	}
	if sc.Cron == "" {
		return false, errors.New("a schedule needs a cron expression")
	}
	if in.Databases != nil {
		known, err := h.dbMgr.ListDatabases(ctx)
		if err != nil {
			return false, fmt.Errorf("the solutions of the server could not be listed: %w", err)
		}
		seen := map[string]bool{}
		sc.Databases = []string{}
		for _, db := range *in.Databases {
			db = strings.TrimSpace(db)
			if db == "" {
				continue
			}
			name, ok := matchDatabase(known, db)
			if !ok || dbal.IsProtectedDatabase(name) {
				return false, fmt.Errorf("there is no solution %q on this server", db)
			}
			if !seen[name] {
				// Saved, a database that is not a solution would fail
				// every run.
				solution, err := h.isSolution(ctx, name)
				if err != nil {
					return false, fmt.Errorf("%q could not be checked: %w", name, err)
				}
				if !solution {
					return false, fmt.Errorf("%q is not a File4Base solution", name)
				}
				seen[name] = true
				sc.Databases = append(sc.Databases, name)
			}
		}
	}
	if in.Keep != nil {
		sc.Keep = *in.Keep
	} else if creating && sc.Type == control.ScheduleBackup {
		sc.Keep = 7
	}
	if in.Operation != nil {
		sc.Operation = strings.TrimSpace(*in.Operation)
	}
	switch sc.Type {
	case control.ScheduleBackup:
		// A count given is never replaced by a default: a backup schedule
		// deletes the backups it does not keep.
		if sc.Keep < 1 || sc.Keep > 1000 {
			return false, errors.New("a backup schedule keeps from 1 to 1000 backups of each solution")
		}
		sc.Operation = ""
	case control.ScheduleMaintenance:
		sc.Keep = 0
		if sc.Operation == "" {
			sc.Operation = maintenanceVacuumAnalyze
		}
		if sc.Operation != maintenanceVacuumAnalyze && sc.Operation != maintenanceAnalyze {
			return false, fmt.Errorf("a maintenance schedule runs %q or %q, not %q",
				maintenanceVacuumAnalyze, maintenanceAnalyze, sc.Operation)
		}
	}
	if in.Enabled != nil {
		sc.Enabled = *in.Enabled
	}
	if !creating && sc.Cron == prevCron && sc.Enabled == prevEnabled {
		return false, nil // its next run stays as it is
	}
	next := h.scheduler.nextAfter(sc.Cron, h.scheduler.now())
	if next == nil {
		return false, fmt.Errorf("%q never comes round: no date matches it", sc.Cron)
	}
	sc.NextRunAt = nil
	if sc.Enabled {
		sc.NextRunAt = next
	}
	return true, nil
}

// matchDatabase finds name among known: the database of that very name,
// or else the only one of that name in another case.
func matchDatabase(known []string, name string) (string, bool) {
	var folded []string
	for _, db := range known {
		if db == name {
			return db, true
		}
		if strings.EqualFold(db, name) {
			folded = append(folded, db)
		}
	}
	if len(folded) == 1 {
		return folded[0], true
	}
	return "", false
}

func (h *ServerAdminHandler) writeScheduleError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, control.ErrScheduleNotFound):
		telemetry.WriteProblem(w, r, http.StatusNotFound, "Schedule Not Found", "no schedule has this id")
	case errors.Is(err, control.ErrScheduleNameTaken):
		telemetry.WriteProblem(w, r, http.StatusConflict, "Name Taken", err.Error())
	case errors.Is(err, control.ErrScheduleChanged):
		telemetry.WriteProblem(w, r, http.StatusConflict, "Schedule Changed", "the schedule ran or changed meanwhile; read it again and retry")
	case errors.Is(err, control.ErrScheduleRunning):
		telemetry.WriteProblem(w, r, http.StatusConflict, "Schedule Running", errScheduleBusy.Error())
	default:
		telemetry.WriteProblem(w, r, http.StatusInternalServerError, "Schedule Not Saved", err.Error())
	}
}

// CreateSchedule creates a server schedule.
func (h *ServerAdminHandler) CreateSchedule(w http.ResponseWriter, r *http.Request) {
	sess := currentSession(r)
	var in scheduleInput
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		telemetry.WriteProblem(w, r, http.StatusBadRequest, "Invalid JSON", err.Error())
		return
	}
	sc := control.ServerSchedule{ID: uuid.NewString(), Enabled: true, CreatedBy: sess.Username}
	if _, err := h.applyScheduleInput(r.Context(), &sc, in, true); err != nil {
		telemetry.WriteProblem(w, r, http.StatusBadRequest, "Validation Failed", err.Error())
		return
	}
	if err := h.controlStore.CreateSchedule(r.Context(), sc); err != nil {
		h.writeScheduleError(w, r, err)
		return
	}
	h.recordAudit("schedule", "Create Scheduled Job", sess.Username, sess.Database, sc.Name, "success",
		fmt.Sprintf("Created the %s schedule %q (%s)", sc.Type, sc.Name, sc.Cron))
	h.writeScheduleView(w, r, http.StatusCreated, sc.ID)
}

// UpdateSchedule changes a schedule: its settings, or whether it is enabled.
func (h *ServerAdminHandler) UpdateSchedule(w http.ResponseWriter, r *http.Request) {
	sess := currentSession(r)
	sc, err := h.controlStore.GetSchedule(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		h.writeScheduleError(w, r, err)
		return
	}
	var in scheduleInput
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		telemetry.WriteProblem(w, r, http.StatusBadRequest, "Invalid JSON", err.Error())
		return
	}
	prevNext := sc.NextRunAt
	timing, err := h.applyScheduleInput(r.Context(), sc, in, false)
	if err != nil {
		telemetry.WriteProblem(w, r, http.StatusBadRequest, "Validation Failed", err.Error())
		return
	}
	if err := h.controlStore.UpdateSchedule(r.Context(), *sc, timing, prevNext); err != nil {
		h.writeScheduleError(w, r, err)
		return
	}
	state := "enabled"
	if !sc.Enabled {
		state = "disabled"
	}
	h.recordAudit("schedule", "Update Scheduled Job", sess.Username, sess.Database, sc.Name, "success",
		fmt.Sprintf("The %s schedule %q is %s (%s)", sc.Type, sc.Name, state, sc.Cron))
	h.writeScheduleView(w, r, http.StatusOK, sc.ID)
}

// RunScheduleNow runs a schedule as soon as the scheduler is free, whether
// it is enabled or not, and answers at once: its outcome is its last run.
// The request is kept in the control store, so the process running the
// schedules runs it, whichever process was asked.
func (h *ServerAdminHandler) RunScheduleNow(w http.ResponseWriter, r *http.Request) {
	sess := currentSession(r)
	sc, err := h.controlStore.GetSchedule(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		h.writeScheduleError(w, r, err)
		return
	}
	held, err := h.controlStore.SchedulerLeaseHeld(r.Context(), time.Now())
	if err != nil {
		telemetry.WriteProblem(w, r, http.StatusInternalServerError, "Not Run", err.Error())
		return
	}
	if !held {
		// Never accepted to wait for ever.
		telemetry.WriteProblem(w, r, http.StatusConflict, "Not Run",
			"no server process runs the schedules now: they are off (FILE4BASE_SERVER_SCHEDULER=false, or no persistent control store), or the process running them is stopped or stuck")
		return
	}
	switch err := h.controlStore.RequestScheduleRun(r.Context(), sc.ID, h.scheduler.now()); {
	case errors.Is(err, control.ErrScheduleRunning), errors.Is(err, control.ErrScheduleQueued):
		telemetry.WriteProblem(w, r, http.StatusConflict, "Not Run", err.Error())
		return
	case err != nil:
		h.writeScheduleError(w, r, err)
		return
	}
	select {
	case h.scheduler.wake <- struct{}{}:
	default:
	}
	h.recordAudit("schedule", "Run Scheduled Job", sess.Username, sess.Database, sc.Name, "success",
		fmt.Sprintf("Asked to run the %s schedule %q now", sc.Type, sc.Name))
	writeJSON(w, http.StatusAccepted, map[string]interface{}{"id": sc.ID, "status": "queued"})
}

// ListScheduleRuns gives the latest runs of a schedule.
func (h *ServerAdminHandler) ListScheduleRuns(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if _, err := h.controlStore.GetSchedule(r.Context(), id); err != nil {
		h.writeScheduleError(w, r, err)
		return
	}
	runs, err := h.controlStore.ListScheduleRuns(r.Context(), id, 0)
	if err != nil {
		h.writeScheduleError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"runs": runs})
}

// DeleteSchedule deletes a schedule and its history. The backups it made
// are kept.
func (h *ServerAdminHandler) DeleteSchedule(w http.ResponseWriter, r *http.Request) {
	sess := currentSession(r)
	sc, err := h.controlStore.GetSchedule(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		h.writeScheduleError(w, r, err)
		return
	}
	if err := h.controlStore.DeleteSchedule(r.Context(), sc.ID, time.Now()); err != nil {
		h.writeScheduleError(w, r, err)
		return
	}
	h.recordAudit("schedule", "Delete Scheduled Job", sess.Username, sess.Database, sc.Name, "success",
		fmt.Sprintf("Deleted the %s schedule %q", sc.Type, sc.Name))
	w.WriteHeader(http.StatusNoContent)
}
