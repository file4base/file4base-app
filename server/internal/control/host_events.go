package control

import (
	"context"
	"database/sql"
	"strings"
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

const hostEventsTable = `CREATE TABLE IF NOT EXISTS host_events (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	at TEXT NOT NULL,
	action TEXT NOT NULL,
	account_id TEXT NOT NULL,
	account_name TEXT NOT NULL,
	details TEXT NOT NULL
);`

// recordHostEvent writes a host event in tx, and keeps the newest
// maxHostEvents.
func recordHostEvent(ctx context.Context, tx *sql.Tx, action string, acc *ServerAccount, details []string) error {
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO host_events (at, action, account_id, account_name, details) VALUES (?, ?, ?, ?, ?)`,
		serverAccountNowText(), action, acc.ID, acc.Name, strings.Join(details, ", ")); err != nil {
		return err
	}
	// By position, not by id: ids copied from 0.23.0 may lie below the
	// next one SQLite gives.
	_, err := tx.ExecContext(ctx,
		`DELETE FROM host_events WHERE id <= (SELECT id FROM host_events ORDER BY id DESC LIMIT 1 OFFSET ?)`, maxHostEvents)
	return err
}

// ListHostEvents returns the host events, newest first.
func (s *Store) ListHostEvents(ctx context.Context) ([]HostEvent, error) {
	rows, err := s.db.QueryContext(ctx,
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
