package control

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// The legacy cutover (docs/specs/server_access_model.md, section 5). Before
// it, three sources grant server administration: the stored
// sys_users.super_owner flag, the FILE4BASE_SUPER_OWNER seed and the owners of
// FILE4BASE_ADMIN_DATABASE. Once an active administer_server account has
// signed in to the console, the store records the cutover, and from then on
// none of the three grants anything. The record is never removed: the server
// has no way back, and a lost administrator is recovered with
// reset-password --grant-admin (spec 6.2, step 4).

// ErrCutoverNotAdministrator is returned when the account that would complete
// the cutover is missing, disabled or does not hold administer_server.
var ErrCutoverNotAdministrator = errors.New("only an active administer_server account can retire the legacy super-owners")

// LegacyCutover is the record of the cutover: who completed it, and when.
type LegacyCutover struct {
	AccountID   string    `json:"account_id"`
	AccountName string    `json:"account_name"`
	CompletedAt time.Time `json:"completed_at"`
}

// legacyCutoverTable holds at most one row: the cutover, once it happened.
const legacyCutoverTable = `CREATE TABLE IF NOT EXISTS legacy_cutover (
	id INTEGER PRIMARY KEY CHECK (id = 1),
	account_id VARCHAR(64) NOT NULL,
	account_name VARCHAR(64) NOT NULL,
	completed_at VARCHAR(64) NOT NULL
);`

// GetLegacyCutover returns the cutover, or nil when it has not happened. An
// error means the store could not be read; callers must then fail closed.
func (s *Store) GetLegacyCutover(ctx context.Context) (*LegacyCutover, error) {
	return readLegacyCutover(ctx, s)
}

// CompleteLegacyCutover records the cutover on behalf of accountID, which
// must be an active administer_server account, checked in the same
// transaction. It answers the record and whether this call created it: a
// second call, a concurrent one included, returns the first record and false.
func (s *Store) CompleteLegacyCutover(ctx context.Context, accountID string) (*LegacyCutover, bool, error) {
	var (
		rec     *LegacyCutover
		created bool
	)
	err := s.inTx(ctx, func(tx *controlTx) error {
		existing, err := readLegacyCutover(ctx, tx)
		if err != nil || existing != nil {
			rec = existing
			return err
		}
		acc, err := loadServerAccount(ctx, tx, "id", accountID)
		if errors.Is(err, ErrServerAccountNotFound) {
			return ErrCutoverNotAdministrator
		}
		if err != nil {
			return err
		}
		if !acc.Active || !acc.HasRole(RoleAdministerServer) {
			return ErrCutoverNotAdministrator
		}
		now := serverAccountNowText()
		if _, err := tx.exec(ctx, `INSERT INTO legacy_cutover (id, account_id, account_name, completed_at) VALUES (1, ?, ?, ?)`,
			acc.ID, acc.Name, now); err != nil {
			return err
		}
		rec, created = &LegacyCutover{AccountID: acc.ID, AccountName: acc.Name, CompletedAt: parseCutoverTime(now)}, true
		return nil
	})
	if err != nil {
		return nil, false, err
	}
	return rec, created, nil
}

func readLegacyCutover(ctx context.Context, q queryer) (*LegacyCutover, error) {
	var rec LegacyCutover
	var at string
	err := q.queryRow(ctx, `SELECT account_id, account_name, completed_at FROM legacy_cutover WHERE id = 1`).
		Scan(&rec.AccountID, &rec.AccountName, &at)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("failed reading the legacy cutover: %w", err)
	}
	rec.CompletedAt = parseCutoverTime(at)
	return &rec, nil
}

func parseCutoverTime(text string) time.Time {
	t, _ := time.Parse(time.RFC3339Nano, text)
	return t
}
