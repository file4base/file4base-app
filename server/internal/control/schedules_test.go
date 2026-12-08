package control

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Server schedules are kept in the control store, so they and their history
// outlive the server process (#188).
func TestSchedules_AreKeptAcrossARestart(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "control.db")
	store, err := NewStore(path)
	require.NoError(t, err)

	next := time.Date(2026, 11, 28, 1, 0, 0, 0, time.UTC)
	sc := ServerSchedule{ID: "s1", Name: "Nightly", Type: ScheduleBackup, Databases: []string{"crm"},
		Cron: "0 2 * * *", Keep: 7, Enabled: true, NextRunAt: &next, CreatedBy: "root"}
	require.NoError(t, store.CreateSchedule(ctx, sc))
	assert.ErrorIs(t, store.CreateSchedule(ctx, ServerSchedule{ID: "s2", Name: " nightly ", Type: ScheduleBackup}),
		ErrScheduleNameTaken, "names are unique whatever their case")
	_, err = store.StartScheduleRun(ctx, ScheduleRun{ScheduleID: "s1", Trigger: "schedule", StartedAt: next})
	require.NoError(t, err)
	require.NoError(t, store.Close())

	store, err = NewStore(path)
	require.NoError(t, err)
	defer store.Close()
	got, err := store.GetSchedule(ctx, "s1")
	require.NoError(t, err)
	assert.Equal(t, "Nightly", got.Name)
	assert.Equal(t, []string{"crm"}, got.Databases)
	assert.Equal(t, 7, got.Keep)
	require.NotNil(t, got.NextRunAt)
	assert.True(t, got.NextRunAt.Equal(next))

	// The run the server stopped during is recorded as failed, not left
	// running for ever.
	n, err := store.InterruptScheduleRuns(ctx)
	require.NoError(t, err)
	assert.EqualValues(t, 1, n)
	runs, err := store.ListScheduleRuns(ctx, "s1", 0)
	require.NoError(t, err)
	require.Len(t, runs, 1)
	assert.Equal(t, RunFailed, runs[0].Status)
	assert.Contains(t, runs[0].Error, "stopped")
}

// An occurrence is claimed once: a second claim of it, by a late tick or
// another process, is refused.
func TestSchedules_AnOccurrenceIsClaimedOnce(t *testing.T) {
	ctx := context.Background()
	store, err := NewStore(filepath.Join(t.TempDir(), "control.db"))
	require.NoError(t, err)
	defer store.Close()

	due := time.Date(2026, 11, 28, 1, 0, 0, 0, time.UTC)
	after := due.Add(24 * time.Hour)
	require.NoError(t, store.CreateSchedule(ctx, ServerSchedule{ID: "s1", Name: "Nightly", Type: ScheduleBackup,
		Cron: "0 2 * * *", Keep: 7, Enabled: true, NextRunAt: &due}))

	run := ScheduleRun{ScheduleID: "s1", Trigger: "schedule", StartedAt: due}
	sc, runID, err := store.ClaimScheduleRun(ctx, "s1", due, &after, run)
	require.NoError(t, err)
	require.NotNil(t, sc, "claimed")
	assert.True(t, sc.NextRunAt.Equal(after), "the schedule is given as it is now")
	assert.Positive(t, runID)
	sc, _, err = store.ClaimScheduleRun(ctx, "s1", due, &after, run)
	require.NoError(t, err)
	assert.Nil(t, sc, "the same occurrence is not claimed twice")

	// The claimed occurrence has its run recorded with it, so a stop right
	// after the claim is found at the next start.
	runs, err := store.ListScheduleRuns(ctx, "s1", 0)
	require.NoError(t, err)
	require.Len(t, runs, 1)
	assert.Equal(t, RunRunning, runs[0].Status)

	// A change of its settings leaves its next run alone; a change of its
	// timing applies only over the next run it was read with.
	got, err := store.GetSchedule(ctx, "s1")
	require.NoError(t, err)
	got.Keep = 30
	require.NoError(t, store.UpdateSchedule(ctx, *got, false, nil))
	stale := due
	moved := due.Add(time.Hour)
	got.NextRunAt = &moved
	assert.ErrorIs(t, store.UpdateSchedule(ctx, *got, true, &stale), ErrScheduleChanged,
		"a run claimed meanwhile is not moved back")
	got, err = store.GetSchedule(ctx, "s1")
	require.NoError(t, err)
	assert.True(t, got.NextRunAt.Equal(after))
	assert.Equal(t, 30, got.Keep)

	// A disabled schedule is not claimed.
	got.Enabled = false
	require.NoError(t, store.UpdateSchedule(ctx, *got, false, nil))
	sc, _, err = store.ClaimScheduleRun(ctx, "s1", after, nil, run)
	require.NoError(t, err)
	assert.Nil(t, sc)
}

// The history of a schedule keeps its latest runs, and goes with it.
func TestSchedules_KeepTheirLatestRuns(t *testing.T) {
	ctx := context.Background()
	store, err := NewStore(filepath.Join(t.TempDir(), "control.db"))
	require.NoError(t, err)
	defer store.Close()
	require.NoError(t, store.CreateSchedule(ctx, ServerSchedule{ID: "s1", Name: "Hourly", Type: ScheduleMaintenance,
		Cron: "0 * * * *", Operation: "analyze"}))

	start := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	for i := 0; i < keptRuns+5; i++ {
		at := start.Add(time.Duration(i) * time.Hour)
		require.NoError(t, store.FinishScheduleRun(ctx, ScheduleRun{ScheduleID: "s1", Trigger: "schedule",
			Status: RunSuccess, StartedAt: at, FinishedAt: &at, SizeBytes: int64(i)}))
	}
	runs, err := store.ListScheduleRuns(ctx, "s1", 0)
	require.NoError(t, err)
	require.Len(t, runs, keptRuns)
	assert.EqualValues(t, keptRuns+4, runs[0].SizeBytes, "the latest run comes first")
	last, _, err := store.LastScheduleRuns(ctx)
	require.NoError(t, err)
	assert.EqualValues(t, keptRuns+4, last["s1"].SizeBytes)

	require.NoError(t, store.DeleteSchedule(ctx, "s1", time.Now()))
	runs, err = store.ListScheduleRuns(ctx, "s1", 0)
	require.NoError(t, err)
	assert.Empty(t, runs)
	assert.ErrorIs(t, store.DeleteSchedule(ctx, "s1", time.Now()), ErrScheduleNotFound)
}

// A skipped occurrence is not the last run when a run before it failed: the
// failure stays in view, with the skip that came after it.
func TestSchedules_ASkipDoesNotHideAFailure(t *testing.T) {
	ctx := context.Background()
	store, err := NewStore(filepath.Join(t.TempDir(), "control.db"))
	require.NoError(t, err)
	defer store.Close()
	for _, id := range []string{"s1", "s2"} {
		require.NoError(t, store.CreateSchedule(ctx, ServerSchedule{ID: id, Name: id, Type: ScheduleBackup, Cron: "0 2 * * *", Keep: 1}))
	}
	at := time.Date(2026, 11, 1, 1, 0, 0, 0, time.UTC)
	require.NoError(t, store.FinishScheduleRun(ctx, ScheduleRun{ScheduleID: "s1", Trigger: "schedule", Status: RunFailed, StartedAt: at, Error: "disk full"}))
	require.NoError(t, store.FinishScheduleRun(ctx, ScheduleRun{ScheduleID: "s1", Trigger: "schedule", Status: RunSkipped, StartedAt: at.Add(time.Hour)}))
	require.NoError(t, store.FinishScheduleRun(ctx, ScheduleRun{ScheduleID: "s2", Trigger: "schedule", Status: RunSkipped, StartedAt: at}))

	last, skipped, err := store.LastScheduleRuns(ctx)
	require.NoError(t, err)
	assert.Equal(t, RunFailed, last["s1"].Status)
	assert.Equal(t, RunSkipped, skipped["s1"].Status)
	assert.Equal(t, RunSkipped, last["s2"].Status, "a schedule only ever skipped shows its skip")
	assert.NotContains(t, skipped, "s2")
}

// One process at a time holds the scheduler lease; another takes it once it
// has expired or been released, and finds the first one's runs to record.
func TestSchedules_OneProcessHoldsTheSchedulerLease(t *testing.T) {
	ctx := context.Background()
	store, err := NewStore(filepath.Join(t.TempDir(), "control.db"))
	require.NoError(t, err)
	defer store.Close()
	now := time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC)
	ttl := time.Minute

	held, err := store.SchedulerLeaseHeld(ctx, now)
	require.NoError(t, err)
	assert.False(t, held)
	held, fresh, err := store.AcquireSchedulerLease(ctx, "a", now, ttl)
	require.NoError(t, err)
	assert.True(t, held)
	assert.True(t, fresh)
	held, fresh, err = store.AcquireSchedulerLease(ctx, "a", now.Add(30*time.Second), ttl)
	require.NoError(t, err)
	assert.True(t, held, "renewed")
	assert.False(t, fresh)
	held, _, err = store.AcquireSchedulerLease(ctx, "b", now.Add(80*time.Second), ttl)
	require.NoError(t, err)
	assert.False(t, held, "a's renewed lease still runs")
	held, err = store.SchedulerLeaseHeld(ctx, now.Add(80*time.Second))
	require.NoError(t, err)
	assert.True(t, held)

	held, fresh, err = store.AcquireSchedulerLease(ctx, "b", now.Add(91*time.Second), ttl)
	require.NoError(t, err)
	assert.True(t, held, "a's lease expired")
	assert.True(t, fresh)
	held, fresh, err = store.AcquireSchedulerLease(ctx, "a", now.Add(92*time.Second), ttl)
	require.NoError(t, err)
	assert.False(t, held)
	assert.False(t, fresh)

	require.NoError(t, store.ReleaseSchedulerLease(ctx, "a"), "only its holder releases a lease")
	held, err = store.SchedulerLeaseHeld(ctx, now.Add(92*time.Second))
	require.NoError(t, err)
	assert.True(t, held)
	require.NoError(t, store.ReleaseSchedulerLease(ctx, "b"))
	held, fresh, err = store.AcquireSchedulerLease(ctx, "a", now.Add(93*time.Second), ttl)
	require.NoError(t, err)
	assert.True(t, held, "released")
	assert.True(t, fresh)
}

// A run now is kept in the store, so any process can ask for it and the one
// holding the lease runs it, once; a schedule running under a live lease is
// neither asked to run again nor deleted.
func TestSchedules_RunNowRequestsAreClaimedOnce(t *testing.T) {
	ctx := context.Background()
	store, err := NewStore(filepath.Join(t.TempDir(), "control.db"))
	require.NoError(t, err)
	defer store.Close()
	now := time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC)
	due := now.Add(-time.Minute)
	next := now.Add(time.Hour)
	require.NoError(t, store.CreateSchedule(ctx, ServerSchedule{ID: "s1", Name: "Hourly", Type: ScheduleBackup,
		Cron: "0 * * * *", Keep: 1, Enabled: true, NextRunAt: &due}))

	assert.ErrorIs(t, store.RequestScheduleRun(ctx, "nope", now), ErrScheduleNotFound)
	require.NoError(t, store.RequestScheduleRun(ctx, "s1", now))
	assert.ErrorIs(t, store.RequestScheduleRun(ctx, "s1", now), ErrScheduleQueued)
	got, err := store.GetSchedule(ctx, "s1")
	require.NoError(t, err)
	require.NotNil(t, got.RunRequestedAt)

	// The occurrence due is run, and answers the request with it.
	sc, runID, err := store.ClaimScheduleRun(ctx, "s1", due, &next, ScheduleRun{ScheduleID: "s1", Trigger: "schedule", StartedAt: now})
	require.NoError(t, err)
	require.NotNil(t, sc)
	assert.Nil(t, sc.RunRequestedAt, "the run answers the run now")
	sc, _, err = store.ClaimRequestedRun(ctx, "s1", *got.RunRequestedAt, ScheduleRun{ScheduleID: "s1", Trigger: "manual", StartedAt: now})
	require.NoError(t, err)
	assert.Nil(t, sc, "and it is not run a second time")

	assert.ErrorIs(t, store.RequestScheduleRun(ctx, "s1", now), ErrScheduleRunning)
	_, _, err = store.AcquireSchedulerLease(ctx, "a", now, time.Minute)
	require.NoError(t, err)
	assert.ErrorIs(t, store.DeleteSchedule(ctx, "s1", now), ErrScheduleRunning, "a schedule running under a live lease is kept")
	at := now.Add(time.Second)
	require.NoError(t, store.FinishScheduleRun(ctx, ScheduleRun{ID: runID, ScheduleID: "s1", Status: RunSuccess, FinishedAt: &at}))

	require.NoError(t, store.RequestScheduleRun(ctx, "s1", at))
	got, err = store.GetSchedule(ctx, "s1")
	require.NoError(t, err)
	sc, runID, err = store.ClaimRequestedRun(ctx, "s1", *got.RunRequestedAt, ScheduleRun{ScheduleID: "s1", Trigger: "manual", StartedAt: at})
	require.NoError(t, err)
	require.NotNil(t, sc)
	assert.Positive(t, runID)
	sc, _, err = store.ClaimRequestedRun(ctx, "s1", *got.RunRequestedAt, ScheduleRun{ScheduleID: "s1", Trigger: "manual", StartedAt: at})
	require.NoError(t, err)
	assert.Nil(t, sc, "a request is claimed once")
	running, err := store.RunningSchedules(ctx)
	require.NoError(t, err)
	assert.True(t, running["s1"])

	// Once no process holds the lease, a run left as running stops nothing.
	require.NoError(t, store.DeleteSchedule(ctx, "s1", now.Add(2*time.Minute)))
}

// A control store made before run-now requests were kept in it gets their
// column, and keeps its schedules.
func TestSchedules_AnOlderStoreIsBroughtUpToDate(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "control.db")
	db, err := sql.Open("sqlite", path)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `CREATE TABLE server_schedules (
		id TEXT PRIMARY KEY, name TEXT NOT NULL, name_key TEXT NOT NULL UNIQUE, job_type TEXT NOT NULL,
		databases_json TEXT NOT NULL DEFAULT '[]', cron_expr TEXT NOT NULL, keep_count INTEGER NOT NULL DEFAULT 0,
		operation TEXT NOT NULL DEFAULT '', enabled INTEGER NOT NULL DEFAULT 1, next_run_at TEXT,
		created_by TEXT NOT NULL DEFAULT '', created_at TEXT NOT NULL, updated_at TEXT NOT NULL)`)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `INSERT INTO server_schedules (id, name, name_key, job_type, cron_expr, keep_count, created_at, updated_at)
		VALUES ('s1', 'Nightly', 'nightly', 'backup', '0 2 * * *', 7, '2026-11-01T00:00:00Z', '2026-11-01T00:00:00Z')`)
	require.NoError(t, err)
	require.NoError(t, db.Close())

	store, err := NewStore(path)
	require.NoError(t, err)
	defer store.Close()
	got, err := store.GetSchedule(ctx, "s1")
	require.NoError(t, err)
	assert.Equal(t, "Nightly", got.Name)
	assert.Nil(t, got.RunRequestedAt)
	require.NoError(t, store.RequestScheduleRun(ctx, "s1", time.Now()))
}
