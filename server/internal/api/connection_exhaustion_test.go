package api_test

import (
	"context"
	"database/sql"
	"net/http"
	"strconv"
	"testing"
	"time"

	"github.com/file4base/file4base-app/server/internal/api"
	"github.com/file4base/file4base-app/server/internal/dbal"
	"github.com/file4base/file4base-app/server/internal/testdb"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAPI_Returns503WithRetryAfterWhenConnectionBudgetSaturated(t *testing.T) {
	if testdb.Engine() == dbal.EngineSQLite {
		t.Skip("the connection budget is for PostgreSQL and MariaDB; SQLite has no server connection limit")
	}
	h := newAPIHarness(t, api.Options{AllowPublicDatabaseCreation: true})
	dbA := uniqueDB("f4b_busy_a")
	dbB := uniqueDB("f4b_busy_b")
	h.createDatabase(dbA, "alice", "alice-secret")
	h.createDatabase(dbB, "alice", "alice-secret")

	tokenA := h.login(dbA, "alice", "alice-secret")
	_ = tokenA
	tokenB := h.login(dbB, "alice", "alice-secret")

	ctx := context.Background()
	drvA, err := h.mgr.DriverFor(ctx, dbA)
	require.NoError(t, err)

	// Restore capacity before t.Cleanup's DropDatabase callbacks run.
	t.Cleanup(func() {
		h.mgr.SetPoolConfig(dbal.PoolConfig{MaxTotalOpen: 10, MaxOpenPerDatabase: 5})
	})

	h.mgr.SetPoolConfig(dbal.PoolConfig{
		MaxTotalOpen:       1,
		MaxOpenPerDatabase: 1,
		MaxIdlePerDatabase: 1,
		ConnMaxIdleTime:    time.Minute,
		AcquireTimeout:     80 * time.Millisecond,
	})

	tx, err := drvA.DB().BeginTx(ctx, &sql.TxOptions{})
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()

	// 1. Authenticated request on dbB fails cleanly with 503 + Retry-After.
	rec := h.do(http.MethodGet, "/api/v1/schemas/tables", tokenB, nil, nil)
	assert.Equal(t, http.StatusServiceUnavailable, rec.Code, rec.Body.String())
	retrySec, convErr := strconv.Atoi(rec.Header().Get("Retry-After"))
	require.NoError(t, convErr, "missing/non-numeric Retry-After: %q", rec.Header().Get("Retry-After"))
	assert.Positive(t, retrySec)

	// 2. Login against dbB also returns 503 + Retry-After (not 401 or throttle lockout).
	recLogin := h.do(http.MethodPost, "/api/v1/auth/login", "", map[string]string{
		"database": dbB,
		"username": "alice",
		"password": "alice-secret",
	}, nil)
	assert.Equal(t, http.StatusServiceUnavailable, recLogin.Code, recLogin.Body.String())
	retryLoginSec, convErr := strconv.Atoi(recLogin.Header().Get("Retry-After"))
	require.NoError(t, convErr, "missing/non-numeric Retry-After on login: %q", recLogin.Header().Get("Retry-After"))
	assert.Positive(t, retryLoginSec)

	// 3. Releasing the connection immediately restores both endpoints.
	require.NoError(t, tx.Rollback())

	recAfter := h.do(http.MethodGet, "/api/v1/schemas/tables", tokenB, nil, nil)
	assert.Equal(t, http.StatusOK, recAfter.Code, recAfter.Body.String())

	recLoginAfter := h.do(http.MethodPost, "/api/v1/auth/login", "", map[string]string{
		"database": dbB,
		"username": "alice",
		"password": "alice-secret",
	}, nil)
	assert.Equal(t, http.StatusOK, recLoginAfter.Code, recLoginAfter.Body.String())
}
