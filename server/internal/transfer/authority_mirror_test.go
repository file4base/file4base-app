package transfer_test

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/file4base/file4base-app/server/internal/dbal"
	"github.com/file4base/file4base-app/server/internal/schema"
	"github.com/file4base/file4base-app/server/internal/testdb"
	"github.com/file4base/file4base-app/server/internal/transfer"
)

// A schedule never runs as the row a server account keeps in a database
// (spec 3.4): that row is an identity, and it stays active after the server
// account is disabled, deleted or no longer reaches the database.
func TestResolveAccount_RefusesAServerAccountRow(t *testing.T) {
	if testdb.Engine() != dbal.EnginePostgres {
		t.Skip("server accounts sign in to PostgreSQL databases only")
	}
	driver, err := dbal.Connect(dbal.DriverConfig{EngineType: testdb.Engine(), DSN: testdb.DevDSN()})
	if err != nil {
		testdb.Unavailable(t, "the test database is not available:", err)
	}
	t.Cleanup(func() { _ = driver.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := driver.Ping(ctx); err != nil {
		testdb.Unavailable(t, "the test database is not available:", err)
	}
	svc := schema.NewService(driver)
	require.NoError(t, svc.EnsureSystemTables(ctx))

	raw := make([]byte, 8)
	_, _ = rand.Read(raw)
	name := "sched" + hex.EncodeToString(raw)
	id := hex.EncodeToString(append(raw, raw...))
	userID, err := svc.EnsureServerAccountMirror(ctx, id, name)
	require.NoError(t, err)
	t.Cleanup(func() { _ = svc.DeleteUser(context.Background(), userID) })

	_, err = transfer.ResolveAccount(ctx, driver, "", name)
	require.ErrorIs(t, err, transfer.ErrNotAuthorized)
}
