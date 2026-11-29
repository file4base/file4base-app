package control

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
)

// Roles a server account can hold in the databases it reaches. The role is
// applied to the account's row in each database at sign-in, so it is the
// account's role everywhere it signs in.
const (
	ServerAccountRoleOwner = "owner"
	ServerAccountRoleAdmin = "admin"
	ServerAccountRoleUser  = "user"
)

// normalizeServerAccountRole returns the role to store: an empty role is a
// plain user, and anything but owner, admin or user is refused.
func normalizeServerAccountRole(role string) (string, error) {
	switch strings.TrimSpace(role) {
	case "":
		return ServerAccountRoleUser, nil
	case ServerAccountRoleOwner, ServerAccountRoleAdmin, ServerAccountRoleUser:
		return strings.TrimSpace(role), nil
	default:
		return "", invalidServerAccount("role must be owner, admin or user")
	}
}

// SetServerAccountRole changes the role an account holds in the databases it
// reaches. It takes effect at the account's next sign-in in each database;
// sessions already open are revoked by the stamp check.
func (s *Store) SetServerAccountRole(ctx context.Context, name, role string) error {
	_, key, err := normalizeServerAccountName(name)
	if err != nil {
		return ErrServerAccountNotFound
	}
	role, err = normalizeServerAccountRole(role)
	if err != nil {
		return err
	}
	res, err := s.db.ExecContext(ctx,
		`UPDATE server_accounts SET role = ?, revision = revision + 1, updated_at = ? WHERE name_key = ?`,
		role, serverAccountNowText(), key)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrServerAccountNotFound
	}
	return nil
}

// serverAccountStamp fingerprints the state a session was opened with: the
// account's id and revision. Every security change to the account raises its
// revision, which never goes back, so a session opened before the change is
// refused on its next request, even once the change is undone (an account
// disabled then enabled again, a database removed from its scope then added
// back).
func serverAccountStamp(accountID string, revision int64) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("server\x00%s\x00%d", accountID, revision)))
	return hex.EncodeToString(sum[:])
}

// ServerAccountReaches reports whether a server account of this name, active
// or not, reaches database. The sign-in takes the server-account path only
// then; anywhere else the name is a database account name like any other
// (docs/specs/server_access_model.md, 3.1). The database name is compared
// exactly, as the rest of the server compares it. A failed read is an error,
// never false.
func (s *Store) ServerAccountReaches(ctx context.Context, name, database string) (bool, error) {
	_, key, err := normalizeServerAccountName(name)
	if err != nil {
		return false, nil
	}
	var allDBs, listed int
	err = s.db.QueryRowContext(ctx, `
		SELECT a.all_databases,
			(SELECT COUNT(1) FROM server_account_databases d WHERE d.name_key = a.name_key AND d.database_name = ?)
		FROM server_accounts a WHERE a.name_key = ?`, database, key).Scan(&allDBs, &listed)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return allDBs != 0 || listed > 0, nil
}

// ServerAccountSessionStamp returns the stamp of the account with this id as
// stored now, for a session in database. It fails with
// ErrServerAccountNotFound when the account is gone, disabled, or does not
// reach the database, so a session opened before any of those stops working
// on its next request.
func (s *Store) ServerAccountSessionStamp(ctx context.Context, accountID, database string) (string, error) {
	if accountID == "" {
		return "", ErrServerAccountNotFound
	}
	var (
		key            string
		active, allDBs int
		revision       int64
	)
	err := s.db.QueryRowContext(ctx,
		`SELECT name_key, is_active, all_databases, revision FROM server_accounts WHERE id = ?`,
		accountID).Scan(&key, &active, &allDBs, &revision)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "", ErrServerAccountNotFound
		}
		return "", err
	}
	if active == 0 {
		return "", ErrServerAccountNotFound
	}
	if allDBs == 0 {
		var listed int
		if err := s.db.QueryRowContext(ctx,
			`SELECT COUNT(1) FROM server_account_databases WHERE name_key = ? AND database_name = ?`,
			key, database).Scan(&listed); err != nil {
			return "", err
		}
		if listed == 0 {
			return "", ErrServerAccountNotFound
		}
	}
	return serverAccountStamp(accountID, revision), nil
}

// ensureServerAccountColumns brings a server_accounts table created by an
// earlier version up to date: the role column (existing accounts are users),
// the revision, and the immutable id, which every account gets once and keeps.
func (s *Store) ensureServerAccountColumns(ctx context.Context) error {
	for _, col := range []struct{ name, ddl string }{
		{"role", `ALTER TABLE server_accounts ADD COLUMN role TEXT NOT NULL DEFAULT 'user'`},
		{"id", `ALTER TABLE server_accounts ADD COLUMN id TEXT`},
		{"revision", `ALTER TABLE server_accounts ADD COLUMN revision INTEGER NOT NULL DEFAULT 0`},
	} {
		var n int
		if err := s.db.QueryRowContext(ctx,
			`SELECT COUNT(1) FROM pragma_table_info('server_accounts') WHERE name = ?`, col.name).Scan(&n); err != nil {
			return fmt.Errorf("failed reading server account columns: %w", err)
		}
		if n > 0 {
			continue
		}
		if _, err := s.db.ExecContext(ctx, col.ddl); err != nil {
			return fmt.Errorf("failed adding server account %s: %w", col.name, err)
		}
	}
	if err := s.assignServerAccountIDs(ctx); err != nil {
		return err
	}
	if _, err := s.db.ExecContext(ctx,
		`CREATE UNIQUE INDEX IF NOT EXISTS server_accounts_id ON server_accounts(id)`); err != nil {
		return fmt.Errorf("failed indexing server account ids: %w", err)
	}
	return nil
}

// assignServerAccountIDs gives an id to every account that has none yet.
func (s *Store) assignServerAccountIDs(ctx context.Context) error {
	rows, err := s.db.QueryContext(ctx, `SELECT name_key FROM server_accounts WHERE id IS NULL OR id = ''`)
	if err != nil {
		return fmt.Errorf("failed reading server accounts: %w", err)
	}
	var keys []string
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			_ = rows.Close()
			return err
		}
		keys = append(keys, key)
	}
	if err := rows.Close(); err != nil {
		return err
	}
	for _, key := range keys {
		id, err := newServerAccountID()
		if err != nil {
			return err
		}
		if _, err := s.db.ExecContext(ctx,
			`UPDATE server_accounts SET id = ? WHERE name_key = ? AND (id IS NULL OR id = '')`, id, key); err != nil {
			return fmt.Errorf("failed assigning a server account id: %w", err)
		}
	}
	return nil
}

// newServerAccountID returns a random 128-bit id, in hexadecimal. It is made
// once with the account and never derived from the name, so an account
// created again under an old name is another account everywhere: its row in
// each database, and what that row owns, are not the old one's.
func newServerAccountID() (string, error) {
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		return "", fmt.Errorf("failed generating a server account id: %w", err)
	}
	return hex.EncodeToString(raw), nil
}
