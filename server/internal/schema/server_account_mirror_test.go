package schema_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/file4base/file4base-app/server/internal/dbal"
	"github.com/file4base/file4base-app/server/internal/schema"
	"github.com/file4base/file4base-app/server/internal/testdb"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"
)

// mirrorTestService connects to the scratch database and returns the service
// and the driver, for the tests that write sys_users rows themselves.
func mirrorTestService(t *testing.T) (*schema.Service, dbal.DatabaseDriver) {
	t.Helper()
	driver, err := dbal.Connect(dbal.DriverConfig{EngineType: testdb.Engine(), DSN: testdb.DevDSN()})
	if err != nil {
		testdb.Unavailable(t, "the test database is not available:", err)
	}
	t.Cleanup(func() { _ = driver.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := driver.Ping(ctx); err != nil {
		testdb.Unavailable(t, "the test database is not available:", err)
	}
	svc := schema.NewService(driver)
	require.NoError(t, svc.EnsureSystemTables(ctx))
	return svc, driver
}

// rebindMirror turns $n placeholders into the engine's own.
func rebindMirror(q string) string {
	if testdb.Engine() == dbal.EnginePostgres {
		return q
	}
	for i := 9; i >= 1; i-- {
		q = strings.ReplaceAll(q, fmt.Sprintf("$%d", i), "?")
	}
	return q
}

// A server account's row never authenticates, even once someone has written a
// real password hash, an owner role and the super-owner flag into it: the
// database's own checks (sign-in, /auth/link, the credential check before a
// drop, Change Password) refuse it (#190, finding 1).
func TestServerAccountMirror_NeverAuthenticates(t *testing.T) {
	svc, driver := mirrorTestService(t)
	ctx := context.Background()

	name := fmt.Sprintf("srvmirror_%d", uniqueTestStamp())
	id := schema.ServerAccountUserID(name)
	require.True(t, schema.IsServerAccountMirror(id))
	hash, err := bcrypt.GenerateFromPassword([]byte("forged-pass-1"), bcrypt.MinCost)
	require.NoError(t, err)
	now := time.Now().UTC()
	_, err = driver.DB().ExecContext(ctx, rebindMirror(`
		INSERT INTO sys_users (id, username, password_hash, role, is_active, super_owner, created_at, updated_at)
		VALUES ($1, $2, $3, 'owner', TRUE, TRUE, $4, $5)`), id, name, string(hash), now, now)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = driver.DB().ExecContext(context.Background(), rebindMirror(`DELETE FROM sys_users WHERE id = $1`), id)
	})

	_, err = svc.Authenticate(ctx, name, "forged-pass-1")
	assert.ErrorIs(t, err, schema.ErrInvalidCredentials)
	assert.ErrorIs(t, svc.VerifyUserPassword(ctx, id, "forged-pass-1"), schema.ErrInvalidCredentials)

	// A database account is not a mirror.
	assert.False(t, schema.IsServerAccountMirror("0b6f1c9e-4a57-4d7e-9a43-2f3c5d1e8a90"))
}

// Each sign-in puts the mirror row back to an identity: the password marker,
// the neutral role, no super-owner flag and no second factor.
func TestServerAccountMirror_RefreshNeutralizesTheRow(t *testing.T) {
	if testdb.Engine() != dbal.EnginePostgres {
		t.Skip("server accounts sign in to PostgreSQL databases only")
	}
	svc, driver := mirrorTestService(t)
	ctx := context.Background()

	name := fmt.Sprintf("srvrefresh_%d", uniqueTestStamp())
	id, err := svc.EnsureServerAccountMirror(ctx, name)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = driver.DB().ExecContext(context.Background(), `DELETE FROM sys_users WHERE id = $1`, id)
	})

	type row struct {
		hash, role, secret          string
		active, super, mfa, pending bool
	}
	read := func() row {
		var r row
		require.NoError(t, driver.DB().QueryRowContext(ctx, `
			SELECT password_hash, role, COALESCE(mfa_secret, ''), is_active, super_owner, mfa_enabled, password_pending
			FROM sys_users WHERE id = $1`, id).
			Scan(&r.hash, &r.role, &r.secret, &r.active, &r.super, &r.mfa, &r.pending))
		return r
	}
	neutral := row{hash: "!server-account", role: "user", active: true}
	assert.Equal(t, neutral, read())

	_, err = driver.DB().ExecContext(ctx, `
		UPDATE sys_users SET password_hash = 'x', role = 'owner', super_owner = TRUE,
			mfa_enabled = TRUE, mfa_secret = 'ABCDEF', password_pending = TRUE, is_active = FALSE
		WHERE id = $1`, id)
	require.NoError(t, err)

	again, err := svc.EnsureServerAccountMirror(ctx, name)
	require.NoError(t, err)
	assert.Equal(t, id, again)
	assert.Equal(t, neutral, read())
}
