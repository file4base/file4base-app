package schema

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"strings"
	"time"
)

// ErrServerAccountNameTaken is returned when a database account of this
// database already has the name of a server account. The two are never merged.
var ErrServerAccountNameTaken = errors.New("a database account with this name already exists")

// serverAccountPasswordMarker is stored instead of a password hash. It is not
// a bcrypt hash, so the database never accepts a password for the mirror: a
// server account signs in through the server only.
const serverAccountPasswordMarker = "!server-account"

// ServerAccountIDPrefix starts the id of every row that stands for a server
// account in a database (a mirror row). Database accounts have UUIDs, which
// never start with it.
const ServerAccountIDPrefix = "srv-"

// IsServerAccountMirror reports whether a sys_users id is the mirror row of a
// server account. Such a row is an identity only: it holds no password, no
// role and no super-owner flag of its own, and nothing in the database may
// authenticate it or change its security (docs/specs/server_access_model.md,
// 2.6). The control store decides what the account may do.
func IsServerAccountMirror(id string) bool {
	return strings.HasPrefix(id, ServerAccountIDPrefix)
}

// ServerAccountUserID is the id of the sys_users row that stands for a server
// account in a database. It is derived from the name, so it is the same in
// every database and fits the id column.
func ServerAccountUserID(name string) string {
	sum := sha256.Sum256([]byte(strings.ToLower(strings.TrimSpace(name))))
	return ServerAccountIDPrefix + hex.EncodeToString(sum[:])[:32]
}

// mirrorRole is the role stored on every mirror row. It is a neutral
// constant, never read: a server-account session takes its role from the
// control store.
const mirrorRole = "user"

// EnsureServerAccountMirror creates or refreshes the row that stands for a
// server account in this database and returns its id. The row is an identity
// only: each refresh puts back the password marker, the neutral role, no
// super-owner flag and no second factor, whatever was written to it since. It
// works on PostgreSQL databases only, which is the only engine server
// accounts sign in to.
func (s *Service) EnsureServerAccountMirror(ctx context.Context, name string) (string, error) {
	id := ServerAccountUserID(name)
	db := s.driver.DB()

	var existing string
	err := db.QueryRowContext(ctx,
		`SELECT id FROM sys_users WHERE lower(username) = lower($1)`, name).Scan(&existing)
	now := time.Now().UTC()
	switch {
	case errors.Is(err, sql.ErrNoRows):
		_, err = db.ExecContext(ctx, `
			INSERT INTO sys_users (id, username, password_hash, role, is_active, mfa_enabled, mfa_secret, super_owner, password_pending, created_at, updated_at)
			VALUES ($1, $2, $3, $4, TRUE, FALSE, '', FALSE, FALSE, $5, $5)`,
			id, name, serverAccountPasswordMarker, mirrorRole, now)
		if err != nil {
			return "", err
		}
	case err != nil:
		return "", err
	case existing != id:
		return "", ErrServerAccountNameTaken
	default:
		_, err = db.ExecContext(ctx, `
			UPDATE sys_users SET password_hash = $1, role = $2, is_active = TRUE, mfa_enabled = FALSE,
				mfa_secret = '', super_owner = FALSE, password_pending = FALSE, updated_at = $3
			WHERE id = $4`,
			serverAccountPasswordMarker, mirrorRole, now, id)
		if err != nil {
			return "", err
		}
	}
	return id, nil
}
