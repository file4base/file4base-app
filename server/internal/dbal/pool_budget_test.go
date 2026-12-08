package dbal_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/file4base/file4base-app/server/internal/dbal"
	"github.com/file4base/file4base-app/server/internal/testdb"
	"github.com/go-sql-driver/mysql"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestIsTooManyConnections(t *testing.T) {
	assert.False(t, dbal.IsTooManyConnections(nil))
	assert.False(t, dbal.IsTooManyConnections(errors.New("connection refused")))

	assert.True(t, dbal.IsTooManyConnections(dbal.ErrTooManyConnections))
	assert.True(t, dbal.IsTooManyConnections(fmt.Errorf("wrapped: %w", dbal.ErrTooManyConnections)))
	assert.True(t, dbal.IsTooManyConnections(&pgconn.PgError{Code: "53300", Message: "sorry, too many clients already"}))
	assert.True(t, dbal.IsTooManyConnections(&pgconn.PgError{Code: "53400", Message: "configuration limit exceeded"}))
	assert.True(t, dbal.IsTooManyConnections(&mysql.MySQLError{Number: 1040, Message: "Too many connections"}))
	assert.True(t, dbal.IsTooManyConnections(&mysql.MySQLError{Number: 1203, Message: "User already has more than max_user_connections"}))
	assert.True(t, dbal.IsTooManyConnections(errors.New("FATAL: sorry, too many clients already (SQLSTATE 53300)")))
	assert.True(t, dbal.IsTooManyConnections(errors.New("pgbouncer: no more connections allowed")))
}

func TestDeriveServerConnectionLimit(t *testing.T) {
	assert.Equal(t, 80, dbal.DeriveServerConnectionLimit(0))
	assert.Equal(t, 80, dbal.DeriveServerConnectionLimit(-5))
	assert.Equal(t, 8, dbal.DeriveServerConnectionLimit(10))
	assert.Equal(t, 18, dbal.DeriveServerConnectionLimit(24))
	assert.Equal(t, 81, dbal.DeriveServerConnectionLimit(97))
	assert.Equal(t, 126, dbal.DeriveServerConnectionLimit(151))
	assert.Equal(t, 248, dbal.DeriveServerConnectionLimit(297))
	assert.Equal(t, 250, dbal.DeriveServerConnectionLimit(300))
	assert.Equal(t, 500, dbal.DeriveServerConnectionLimit(1000))
}

func TestMultiDatabaseManager_AutoSizesFromEngineLimit(t *testing.T) {
	if testdb.Engine() == dbal.EngineSQLite {
		t.Skip("the connection budget is for PostgreSQL and MariaDB; SQLite has no server connection limit")
	}
	mgr, err := dbal.NewMultiDatabaseManager(testdb.Engine(), testdb.AdminDSN())
	require.NoError(t, err)
	t.Cleanup(func() { _ = mgr.Close() })

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := mgr.Ping(ctx); err != nil {
		testdb.Unavailable(t, "test database unavailable:", err)
	}

	drv, err := mgr.GetDriver(ctx, mgr.DefaultDatabase())
	require.NoError(t, err)

	var usable int
	if testdb.Engine() == dbal.EnginePostgres {
		var maxConns, superReserved int
		require.NoError(t, drv.DB().QueryRowContext(ctx, `SELECT current_setting('max_connections')::int, current_setting('superuser_reserved_connections')::int`).Scan(&maxConns, &superReserved))
		usable = maxConns - superReserved
	} else {
		require.NoError(t, drv.DB().QueryRowContext(ctx, `SELECT @@max_connections`).Scan(&usable))
	}
	assert.Equal(t, dbal.DeriveServerConnectionLimit(usable), mgr.ConnectionLimit())
}

func TestMultiDatabaseManager_ManySolutionsWithinTightBudget(t *testing.T) {
	mgr, err := dbal.NewMultiDatabaseManager(testdb.Engine(), testdb.AdminDSN())
	require.NoError(t, err)
	t.Cleanup(func() { _ = mgr.Close() })

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := mgr.Ping(ctx); err != nil {
		testdb.Unavailable(t, "test database unavailable:", err)
	}

	const (
		budgetCap = 6
		dbCount   = 15
		workers   = 24
	)
	mgr.SetPoolConfig(dbal.PoolConfig{
		MaxTotalOpen:       budgetCap,
		MaxOpenPerDatabase: 3,
		MaxIdlePerDatabase: 2,
		ConnMaxIdleTime:    2 * time.Minute,
		AcquireTimeout:     5 * time.Second,
	})
	assert.Equal(t, budgetCap, mgr.ConnectionLimit())

	prefix := fmt.Sprintf("f4b_pool_%d", time.Now().UnixNano()%1_000_000)
	dbs := make([]string, dbCount)
	for i := range dbCount {
		name := fmt.Sprintf("%s_%02d", prefix, i)
		require.NoError(t, mgr.CreateDatabase(ctx, name))
		dbs[i] = name
		t.Cleanup(func() {
			mgr.SetPoolConfig(dbal.PoolConfig{MaxTotalOpen: 20, MaxOpenPerDatabase: 5})
			_ = mgr.DropDatabase(context.Background(), name)
		})
	}

	var maxObserved int
	var maxMu sync.Mutex
	recordOpen := func() {
		n := mgr.OpenConnections()
		maxMu.Lock()
		if n > maxObserved {
			maxObserved = n
		}
		maxMu.Unlock()
		assert.LessOrEqual(t, n, budgetCap)
	}

	var wg sync.WaitGroup
	errCh := make(chan error, workers*4)
	for w := range workers {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for round := range 4 {
				target := dbs[(worker+round*5)%len(dbs)]
				drv, err := mgr.DriverFor(ctx, target)
				if err != nil {
					errCh <- fmt.Errorf("worker %d driver %s: %w", worker, target, err)
					return
				}
				var one int
				if err := drv.DB().QueryRowContext(ctx, "SELECT 1").Scan(&one); err != nil {
					errCh <- fmt.Errorf("worker %d query %s: %w", worker, target, err)
					return
				}
				recordOpen()

				if round%2 == 0 {
					txDrv, err := mgr.OpenSnapshot(ctx, target)
					if err != nil {
						errCh <- fmt.Errorf("worker %d snapshot %s: %w", worker, target, err)
						return
					}
					if err := txDrv.DB().QueryRowContext(ctx, "SELECT 1").Scan(&one); err != nil {
						_ = txDrv.Rollback()
						errCh <- fmt.Errorf("worker %d snapshot query %s: %w", worker, target, err)
						return
					}
					recordOpen()
					_ = txDrv.Rollback()
				}
			}
		}(w)
	}
	wg.Wait()
	close(errCh)
	for e := range errCh {
		require.NoError(t, e)
	}

	assert.LessOrEqual(t, maxObserved, budgetCap)
	assert.LessOrEqual(t, mgr.OpenConnections(), budgetCap)
}

func TestMultiDatabaseManager_SaturationReturnsTooManyConnectionsAndRecovers(t *testing.T) {
	if testdb.Engine() == dbal.EngineSQLite {
		t.Skip("the connection budget is for PostgreSQL and MariaDB; SQLite has no server connection limit")
	}
	mgr, err := dbal.NewMultiDatabaseManager(testdb.Engine(), testdb.AdminDSN())
	require.NoError(t, err)
	t.Cleanup(func() { _ = mgr.Close() })

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := mgr.Ping(ctx); err != nil {
		testdb.Unavailable(t, "test database unavailable:", err)
	}

	suffix := time.Now().UnixNano() % 1_000_000
	dbA := fmt.Sprintf("f4b_sat_a_%d", suffix)
	dbB := fmt.Sprintf("f4b_sat_b_%d", suffix)
	require.NoError(t, mgr.CreateDatabase(ctx, dbA))
	t.Cleanup(func() {
		mgr.SetPoolConfig(dbal.PoolConfig{MaxTotalOpen: 10, MaxOpenPerDatabase: 5})
		_ = mgr.DropDatabase(context.Background(), dbA)
	})
	require.NoError(t, mgr.CreateDatabase(ctx, dbB))
	t.Cleanup(func() {
		mgr.SetPoolConfig(dbal.PoolConfig{MaxTotalOpen: 10, MaxOpenPerDatabase: 5})
		_ = mgr.DropDatabase(context.Background(), dbB)
	})

	drvA, err := mgr.DriverFor(ctx, dbA)
	require.NoError(t, err)

	mgr.SetPoolConfig(dbal.PoolConfig{
		MaxTotalOpen:       2,
		MaxOpenPerDatabase: 2,
		MaxIdlePerDatabase: 1,
		ConnMaxIdleTime:    time.Minute,
		AcquireTimeout:     80 * time.Millisecond,
	})

	tx1, err := drvA.DB().BeginTx(ctx, &sql.TxOptions{})
	require.NoError(t, err)
	defer func() { _ = tx1.Rollback() }()
	tx2, err := drvA.DB().BeginTx(ctx, &sql.TxOptions{})
	require.NoError(t, err)
	defer func() { _ = tx2.Rollback() }()

	_, err = mgr.DriverFor(ctx, dbB)
	require.Error(t, err)
	assert.True(t, errors.Is(err, dbal.ErrTooManyConnections), "err=%v", err)
	assert.True(t, dbal.IsTooManyConnections(err), "err=%v", err)

	// Releasing one slot allows the manager to connect dbB immediately.
	require.NoError(t, tx1.Rollback())
	drvB, err := mgr.DriverFor(ctx, dbB)
	require.NoError(t, err)
	var one int
	require.NoError(t, drvB.DB().QueryRowContext(ctx, "SELECT 1").Scan(&one))
	assert.Equal(t, 1, one)

	// Hold both pools busy: Ping on cached dbA must fail with ErrTooManyConnections
	// without tearing down the cached pool, and recover once released.
	txB, err := drvB.DB().BeginTx(ctx, &sql.TxOptions{})
	require.NoError(t, err)
	defer func() { _ = txB.Rollback() }()

	// tx2 holds 1 connection on dbA and txB holds 1 connection on dbB (= budget 2).
	// Calling Ping on a fresh query that needs a 2nd connection on dbA must saturate.
	err = drvA.DB().QueryRowContext(ctx, "SELECT 1").Scan(&one)
	require.Error(t, err)
	assert.True(t, dbal.IsTooManyConnections(err), "err=%v", err)

	require.NoError(t, txB.Rollback())
	require.NoError(t, drvA.DB().QueryRowContext(ctx, "SELECT 1").Scan(&one))
	assert.Equal(t, 1, one)
}
