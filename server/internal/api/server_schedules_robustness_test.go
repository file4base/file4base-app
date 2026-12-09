package api_test

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/file4base/file4base-app/server/internal/api"
	"github.com/file4base/file4base-app/server/internal/control"
	"github.com/file4base/file4base-app/server/internal/dbal"
	"github.com/file4base/file4base-app/server/internal/testdb"
)

// Server schedules that hang, come late, overlap, or share a control store
// with another process (#188, #243 review).

// A run that hangs is stopped at its bound and recorded as failed; the
// schedules behind it then run, and a run now asked for meanwhile is
// answered by the occurrence that was due, not run twice.
func TestSchedules_AHungRunIsStoppedAtItsBound(t *testing.T) {
	var calls atomic.Int32
	defer api.SetBackupContextHookForTest(func(ctx context.Context) {
		if calls.Add(1) == 1 {
			<-ctx.Done() // as a backup waiting on a lock for ever would
		}
	})()
	h := newScheduleHarness(t, nil, time.Date(2026, 11, 27, 8, 59, 0, 0, time.UTC), func(o *api.Options) {
		o.Schedules.RunTimeout = 500 * time.Millisecond
	})
	hung := h.create(t, map[string]interface{}{
		"name": "A backup", "type": "backup", "databases": []string{h.aliceDB}, "cron": "0 10 * * *", "keep": 3,
	})
	after := h.create(t, map[string]interface{}{
		"name": "B statistics", "type": "maintenance", "databases": []string{h.bobDB}, "cron": "0 10 * * *",
	})
	h.clock.Set(time.Date(2026, 11, 27, 9, 0, 1, 0, time.UTC))
	require.Eventually(t, func() bool { return h.get(t, hung.ID).Running }, time.Minute, 5*time.Millisecond)

	rec := h.do(http.MethodPost, "/api/v1/server/schedules/"+after.ID+"/run", h.adminToken, nil, nil)
	require.Equal(t, http.StatusAccepted, rec.Code, "a run now behind a hung run is accepted: the hung run ends at its bound")
	assert.True(t, h.get(t, after.ID).Queued)

	runs := h.waitRuns(t, hung.ID, 1)
	assert.Equal(t, control.RunFailed, runs[0].Status)
	assert.Contains(t, runs[0].Error, "longest a run may take")
	runs = h.waitRuns(t, after.ID, 1)
	assert.Equal(t, control.RunSuccess, runs[0].Status, runs[0].Error)
	assert.Equal(t, "schedule", runs[0].Trigger)
	time.Sleep(100 * time.Millisecond)
	assert.Len(t, h.runs(t, after.ID), 1, "the occurrence due answered the run now: it ran once")
	assert.False(t, h.get(t, after.ID).Queued)
}

// A maintenance waiting for a table lock gives up at its lock wait limit
// instead of holding every schedule back while the lock is held.
func TestSchedules_MaintenanceDoesNotWaitForALockForEver(t *testing.T) {
	h := newScheduleHarness(t, nil, time.Date(2026, 11, 27, 9, 0, 0, 0, time.UTC), func(o *api.Options) {
		o.Schedules.LockTimeout = time.Second
	})
	ctx := context.Background()
	driver, err := h.mgr.DriverFor(ctx, h.aliceDB)
	require.NoError(t, err)
	conn, err := driver.DB().Conn(ctx)
	require.NoError(t, err)
	defer conn.Close()
	switch testdb.Engine() {
	case dbal.EnginePostgres:
		_, err = conn.ExecContext(ctx, "BEGIN")
		require.NoError(t, err)
		_, err = conn.ExecContext(ctx, "LOCK TABLE sys_users IN ACCESS EXCLUSIVE MODE")
		require.NoError(t, err)
		defer func() { _, _ = conn.ExecContext(ctx, "ROLLBACK") }()
	case dbal.EngineSQLite:
		// A write transaction holds the database's one writer lock.
		tx, err := conn.BeginTx(ctx, nil)
		require.NoError(t, err)
		defer func() { _ = tx.Rollback() }()
	default:
		_, err = conn.ExecContext(ctx, "LOCK TABLES sys_users WRITE")
		require.NoError(t, err)
		defer func() { _, _ = conn.ExecContext(ctx, "UNLOCK TABLES") }()
	}

	sc := h.create(t, map[string]interface{}{
		"name": "Statistics", "type": "maintenance", "databases": []string{h.aliceDB}, "cron": "30 4 * * 0",
	})
	started := time.Now()
	rec := h.do(http.MethodPost, "/api/v1/server/schedules/"+sc.ID+"/run", h.adminToken, nil, nil)
	require.Equal(t, http.StatusAccepted, rec.Code, rec.Body.String())
	runs := h.waitRuns(t, sc.ID, 1)
	assert.Equal(t, control.RunFailed, runs[0].Status)
	// PostgreSQL: "canceling statement due to lock timeout"; MariaDB and
	// SQLite: "Lock wait timeout exceeded".
	assert.Contains(t, strings.ToLower(runs[0].Error), "lock", runs[0].Error)
	assert.Contains(t, strings.ToLower(runs[0].Error), "timeout", runs[0].Error)
	assert.Less(t, time.Since(started), 30*time.Second, "it gave up at its lock wait limit")
}

// An occurrence that cannot start within five minutes of its time is
// skipped, not run late, while the server runs: behind a long run, or
// after the server was suspended.
func TestSchedules_ALateOccurrenceIsSkippedNotRunLate(t *testing.T) {
	var block atomic.Bool
	release := make(chan struct{})
	entered := make(chan struct{}, 1)
	defer api.SetBackupHookForTest(func() {
		if block.Load() {
			entered <- struct{}{}
			<-release
		}
	})()
	h := newScheduleHarness(t, nil, time.Date(2026, 11, 27, 0, 59, 0, 0, time.UTC))
	backup := h.create(t, map[string]interface{}{
		"name": "Backup", "type": "backup", "databases": []string{h.aliceDB}, "cron": "0 2 * * *", "keep": 3,
	})
	stats := h.create(t, map[string]interface{}{
		"name": "Statistics", "type": "maintenance", "databases": []string{h.bobDB}, "cron": "0 3 * * *",
	})

	block.Store(true)
	h.clock.Set(time.Date(2026, 11, 27, 1, 0, 1, 0, time.UTC)) // 02:00:01 in Paris
	select {
	case <-entered:
	case <-time.After(time.Minute):
		t.Fatal("the backup did not start")
	}
	// The backup goes on until 09:00; the 03:00 maintenance is not run then.
	h.clock.Set(time.Date(2026, 11, 27, 8, 0, 0, 0, time.UTC))
	block.Store(false)
	close(release)
	runs := h.waitRuns(t, stats.ID, 1)
	assert.Equal(t, control.RunSkipped, runs[0].Status)
	assert.Contains(t, runs[0].Error, "another run went on")
	assert.Contains(t, runs[0].Error, "not run late")
	assert.Equal(t, control.RunSuccess, h.waitRuns(t, backup.ID, 1)[0].Status)
	got := h.get(t, stats.ID)
	assert.True(t, got.NextRunAt.Equal(time.Date(2026, 11, 28, 2, 0, 0, 0, time.UTC)), "%v", got.NextRunAt)

	// The server is suspended over the next night, and wakes at 08:00.
	h.clock.Set(time.Date(2026, 11, 28, 7, 0, 0, 0, time.UTC))
	runs = h.waitRuns(t, backup.ID, 2)
	assert.Equal(t, control.RunSkipped, runs[0].Status)
	assert.Contains(t, runs[0].Error, "could not start it")
	runs = h.waitRuns(t, stats.ID, 2)
	assert.Equal(t, control.RunSkipped, runs[0].Status)
	time.Sleep(100 * time.Millisecond)
	assert.Len(t, h.runs(t, backup.ID), 2, "nothing was run late")

	// A skip does not hide the run before it.
	got = h.get(t, backup.ID)
	require.NotNil(t, got.LastRun)
	assert.Equal(t, control.RunSuccess, got.LastRun.Status)
	require.NotNil(t, got.LastSkip)
	assert.Equal(t, control.RunSkipped, got.LastSkip.Status)
}

// A run now that fails does not take the place of the occurrence that came
// while it ran: that occurrence still runs.
func TestSchedules_AFailedRunNowDoesNotCancelTheOccurrence(t *testing.T) {
	var calls atomic.Int32
	entered := make(chan struct{}, 1)
	defer api.SetBackupContextHookForTest(func(ctx context.Context) {
		if calls.Add(1) == 1 {
			entered <- struct{}{}
			<-ctx.Done()
		}
	})()
	h := newScheduleHarness(t, nil, time.Date(2026, 11, 27, 8, 59, 30, 0, time.UTC), func(o *api.Options) {
		o.Schedules.RunTimeout = 2 * time.Second
	})
	sc := h.create(t, map[string]interface{}{
		"name": "Hourly", "type": "backup", "databases": []string{h.aliceDB}, "cron": "0 * * * *", "keep": 3,
	})
	rec := h.do(http.MethodPost, "/api/v1/server/schedules/"+sc.ID+"/run", h.adminToken, nil, nil)
	require.Equal(t, http.StatusAccepted, rec.Code, rec.Body.String())
	select {
	case <-entered:
	case <-time.After(time.Minute):
		t.Fatal("the run did not start")
	}
	h.clock.Set(time.Date(2026, 11, 27, 9, 0, 30, 0, time.UTC)) // the 10:00 occurrence comes
	runs := h.waitRuns(t, sc.ID, 2)
	assert.Equal(t, "schedule", runs[0].Trigger)
	assert.Equal(t, control.RunSuccess, runs[0].Status, runs[0].Error)
	assert.Equal(t, "manual", runs[1].Trigger)
	assert.Equal(t, control.RunFailed, runs[1].Status)
}

// Only the process holding the scheduler lease runs the schedules. Another
// over the same control store runs nothing, takes a run now for it, and
// takes the lease over once it lapses: the run the first process left as
// running is then recorded as failed, and the run now runs.
func TestSchedules_OneProcessRunsThemUnderALease(t *testing.T) {
	store, err := control.NewStore(":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { _ = store.Close() })
	ctx := context.Background()
	start := time.Date(2026, 11, 27, 9, 0, 1, 0, time.UTC)
	due := time.Date(2026, 11, 27, 9, 0, 0, 0, time.UTC)
	require.NoError(t, store.CreateSchedule(ctx, control.ServerSchedule{
		ID: "elsewhere", Name: "Elsewhere", Type: control.ScheduleBackup, Databases: []string{"f4b_not_there"},
		Cron: "0 * * * *", Keep: 3, Enabled: true,
	}))
	_, err = store.StartScheduleRun(ctx, control.ScheduleRun{ScheduleID: "elsewhere", Trigger: "schedule", StartedAt: due})
	require.NoError(t, err)
	// The other process holds the lease, and renews it until it stops.
	held, _, err := store.AcquireSchedulerLease(ctx, "another process", time.Now(), time.Second)
	require.NoError(t, err)
	require.True(t, held)
	otherStops := make(chan struct{})
	otherStopped := make(chan struct{})
	go func() {
		defer close(otherStopped)
		for {
			select {
			case <-otherStops:
				return
			case <-time.After(100 * time.Millisecond):
				_, _, _ = store.AcquireSchedulerLease(ctx, "another process", time.Now(), time.Second)
			}
		}
	}()
	stopOther := func() {
		select {
		case <-otherStops:
		default:
			close(otherStops)
			<-otherStopped
		}
	}
	defer stopOther()

	h := newScheduleHarness(t, store, start, func(o *api.Options) {
		o.Schedules.LeaseTTL = 400 * time.Millisecond
	})
	sc := h.create(t, map[string]interface{}{
		"name": "Hourly", "type": "maintenance", "databases": []string{h.aliceDB}, "cron": "0 * * * *",
	})
	// Created at 10:00:01 Paris time, it is next due at 11:00; make it due.
	got, err := store.GetSchedule(ctx, sc.ID)
	require.NoError(t, err)
	require.NoError(t, store.UpdateSchedule(ctx, func() control.ServerSchedule { g := *got; g.NextRunAt = &due; return g }(), true, got.NextRunAt))

	var list struct {
		SchedulerRunning bool `json:"scheduler_running"`
	}
	rec := h.do(http.MethodGet, "/api/v1/server/schedules", h.adminToken, nil, &list)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.True(t, list.SchedulerRunning, "another process runs them")
	assert.True(t, h.get(t, "elsewhere").Running, "its run is going")
	rec = h.do(http.MethodDelete, "/api/v1/server/schedules/elsewhere", h.adminToken, nil, nil)
	assert.Equal(t, http.StatusConflict, rec.Code, "a schedule another process runs is not deleted")
	rec = h.do(http.MethodPost, "/api/v1/server/schedules/elsewhere/run", h.adminToken, nil, nil)
	assert.Equal(t, http.StatusConflict, rec.Code, "nor run again")
	rec = h.do(http.MethodPost, "/api/v1/server/schedules/"+sc.ID+"/run", h.adminToken, nil, nil)
	require.Equal(t, http.StatusAccepted, rec.Code, "a run now is kept for the process running the schedules")
	time.Sleep(500 * time.Millisecond)
	assert.Empty(t, h.runs(t, sc.ID), "this process runs nothing while another holds the lease")

	// The other process stops, without releasing its lease.
	stopOther()
	runs := h.waitRuns(t, "elsewhere", 1)
	assert.Equal(t, control.RunFailed, runs[0].Status)
	assert.Contains(t, runs[0].Error, "stopped")
	runs = h.waitRuns(t, sc.ID, 1)
	assert.Equal(t, control.RunSuccess, runs[0].Status, runs[0].Error)
	time.Sleep(100 * time.Millisecond)
	assert.Len(t, h.runs(t, sc.ID), 1, "the due occurrence answered the run now")
}

// Retention never deletes a backup written since its run began: it is
// another run's, which may still be going.
func TestSchedules_RetentionKeepsWhatAnotherRunWrote(t *testing.T) {
	dir := t.TempDir()
	h := newScheduleHarness(t, nil, time.Date(2026, 11, 27, 0, 59, 0, 0, time.UTC), func(o *api.Options) {
		o.BackupsDir = dir
	})
	sc := h.create(t, map[string]interface{}{
		"name": "Nightly", "type": "backup", "databases": []string{h.aliceDB}, "cron": "0 2 * * *", "keep": 1,
	})
	h.clock.Set(time.Date(2026, 11, 27, 1, 0, 5, 0, time.UTC))
	require.Equal(t, control.RunSuccess, h.waitRuns(t, sc.ID, 1)[0].Status)
	var first string
	for id := range h.backupsOf(t, h.aliceDB) {
		first = id
	}
	require.NotEmpty(t, first)

	// A backup of the same schedule, written a minute after the next run
	// begins.
	raw, err := os.ReadFile(filepath.Join(dir, first+".f4b.json"))
	require.NoError(t, err)
	planted := "bkp_" + h.aliceDB + "_20261128_020100_scheduled"
	text := strings.Replace(string(raw), `"2026-11-27T01:00:05Z"`, `"2026-11-28T01:01:05Z"`, 1)
	require.NotEqual(t, string(raw), text, "the header has the time of the run")
	require.NoError(t, os.WriteFile(filepath.Join(dir, planted+".f4b.json"), []byte(text), 0o600))

	h.clock.Set(time.Date(2026, 11, 28, 1, 0, 5, 0, time.UTC))
	require.Equal(t, control.RunSuccess, h.waitRuns(t, sc.ID, 2)[0].Status)
	backups := h.backupsOf(t, h.aliceDB)
	assert.NotContains(t, backups, first, "the older backup is removed")
	assert.Contains(t, backups, planted, "the backup of a run still going is kept")
	assert.Len(t, backups, 2)
}

// A schedule naming a database that is not a solution is refused when it
// is saved, rather than failing every run.
func TestSchedules_NameOnlySolutions(t *testing.T) {
	h := newScheduleHarness(t, nil, time.Date(2026, 11, 27, 9, 0, 0, 0, time.UTC))
	plain := uniqueDB("plain")
	require.NoError(t, h.mgr.CreateDatabase(context.Background(), plain))
	t.Cleanup(func() { _ = h.mgr.DropDatabase(context.Background(), plain) })
	rec := h.do(http.MethodPost, "/api/v1/server/schedules", h.adminToken, map[string]interface{}{
		"name": "Plain", "type": "backup", "databases": []string{plain}, "cron": "0 2 * * *",
	}, nil)
	assert.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), "not a File4Base solution")
}

// The server's own time zone is named, not called "Local".
func TestSchedules_TimeZoneName(t *testing.T) {
	assert.Equal(t, "Europe/Paris", api.TimeZoneName(paris))
	assert.Equal(t, "UTC", api.TimeZoneName(nil))
	assert.Equal(t, "UTC-03:30", api.TimeZoneName(time.FixedZone("Local", -(3*3600+1800))),
		"a zone no name matches is given by its offset")
	assert.NotEqual(t, "Local", api.TimeZoneName(time.Local))
}

// A Run Now still waiting when the server stopped is recorded as skipped
// when the server starts again, not run hours later.
func TestSchedules_ARunNowFromBeforeAStopIsNotRunLate(t *testing.T) {
	store, err := control.NewStore(":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { _ = store.Close() })
	ctx := context.Background()
	asked := time.Date(2026, 11, 27, 18, 0, 0, 0, time.UTC)
	require.NoError(t, store.CreateSchedule(ctx, control.ServerSchedule{
		ID: "friday", Name: "Friday", Type: control.ScheduleMaintenance, Databases: []string{"f4b_not_there"},
		Cron: "0 3 1 1 *", Enabled: true,
	}))
	require.NoError(t, store.RequestScheduleRun(ctx, "friday", asked))

	// The server starts again on Monday morning.
	h := newScheduleHarness(t, store, time.Date(2026, 11, 30, 8, 0, 0, 0, time.UTC))
	runs := h.waitRuns(t, "friday", 1)
	assert.Equal(t, control.RunSkipped, runs[0].Status)
	assert.Equal(t, "manual", runs[0].Trigger)
	assert.Contains(t, runs[0].Error, "still waiting when the server stopped")
	assert.False(t, h.get(t, "friday").Queued, "the request is answered")
	time.Sleep(100 * time.Millisecond)
	assert.Len(t, h.runs(t, "friday"), 1, "nothing was run")
}
