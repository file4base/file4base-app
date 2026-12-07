package control

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"github.com/file4base/file4base-app/server/internal/dbal"
)

// HostEvent is one change made from the host with the server's recovery
// commands (create-admin, reset-password). Those run in a process of their
// own, so they write their audit entry in the control store, in the
// transaction of the change itself; the server lists it with its own audit
// trail. No password is ever part of it.
type HostEvent struct {
	ID          int64
	At          string
	Action      string
	AccountID   string
	AccountName string
	// Details lists what changed, in words ("password set", "enabled").
	Details string
}

// maxHostEvents is how many host events the store keeps; older ones go.
const maxHostEvents = 200

func (s *Store) hostEventsTableDDL() string {
	idCol := `id BIGSERIAL PRIMARY KEY`
	if s.engine == dbal.EngineMariaDB {
		idCol = `id BIGINT AUTO_INCREMENT PRIMARY KEY`
	}
	return `CREATE TABLE IF NOT EXISTS host_events (
		` + idCol + `,
		at VARCHAR(64) NOT NULL,
		action VARCHAR(64) NOT NULL,
		account_id VARCHAR(64) NOT NULL,
		account_name VARCHAR(64) NOT NULL,
		details TEXT NOT NULL
	);`
}

// recordHostEvent writes a host event in tx, and keeps the newest
// maxHostEvents.
func recordHostEvent(ctx context.Context, tx *controlTx, action string, acc *ServerAccount, details []string) error {
	if _, err := tx.exec(ctx,
		`INSERT INTO host_events (at, action, account_id, account_name, details) VALUES (?, ?, ?, ?, ?)`,
		serverAccountNowText(), action, acc.ID, acc.Name, strings.Join(details, ", ")); err != nil {
		return err
	}
	var cutoff int64
	err := tx.queryRow(ctx, `SELECT id FROM host_events ORDER BY id DESC LIMIT 1 OFFSET ?`, maxHostEvents).Scan(&cutoff)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	_, err = tx.exec(ctx, `DELETE FROM host_events WHERE id <= ?`, cutoff)
	return err
}

// ListHostEvents returns the host events, newest first.
func (s *Store) ListHostEvents(ctx context.Context) ([]HostEvent, error) {
	rows, err := s.queryRows(ctx,
		`SELECT id, at, action, account_id, account_name, details FROM host_events ORDER BY id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []HostEvent
	for rows.Next() {
		var ev HostEvent
		if err := rows.Scan(&ev.ID, &ev.At, &ev.Action, &ev.AccountID, &ev.AccountName, &ev.Details); err != nil {
			return nil, err
		}
		out = append(out, ev)
	}
	return out, rows.Err()
}
