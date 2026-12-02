package schema

import (
	"context"
	"database/sql"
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
// account in a database: the prefix and the account's own id, which is
// random and never reused. It is the same in every database, fits the id
// column, and an account created again under an old name gets another one.
func ServerAccountUserID(accountID string) string {
	return ServerAccountIDPrefix + accountID
}

// mirrorRole is the role stored on every mirror row. It is a neutral
// constant, never read: a server-account session takes its role from the
// control store.
const mirrorRole = "user"

// EnsureServerAccountMirror creates or refreshes the row that stands for a
// server account in this database and returns its id. The row is an identity
// only: each refresh puts back the account's name, the password marker, the
// neutral role, no super-owner flag and no second factor, whatever was
// written to it since. A row left by another server account of the same name
// (deleted, then created again) is retired rather than taken over: it keeps
// what it owns, under its id as its name. A database account of the name
// answers ErrServerAccountNameTaken.
func (s *Service) EnsureServerAccountMirror(ctx context.Context, accountID, name string) (string, error) {
	if accountID == "" {
		return "", errors.New("a server account without an id has no row")
	}
	id := ServerAccountUserID(accountID)
	db := s.driver.DB()
	now := time.Now().UTC()
	p := s.driver.Dialect().Placeholder

	// A database account of the name, in any letter case, comes first:
	// it is the one that takes the name.
	var holder string
	err := db.QueryRowContext(ctx,
		`SELECT id FROM sys_users WHERE lower(username) = lower(`+p(1)+`)
			ORDER BY (id LIKE 'srv-%'), id LIMIT 1`, name).Scan(&holder)
	switch {
	case errors.Is(err, sql.ErrNoRows):
	case err != nil:
		return "", err
	case holder == id:
	case !IsServerAccountMirror(holder):
		return "", ErrServerAccountNameTaken
	default:
		// The row of an earlier account of this name: never inherited.
		if _, err := db.ExecContext(ctx, `
			UPDATE sys_users SET username = id, password_hash = `+p(1)+`, role = `+p(2)+`, is_active = FALSE,
				mfa_enabled = FALSE, mfa_secret = '', super_owner = FALSE, password_pending = FALSE, updated_at = `+p(3)+`
			WHERE id = `+p(4),
			serverAccountPasswordMarker, mirrorRole, now, holder); err != nil {
			return "", err
		}
	}

	res, err := db.ExecContext(ctx, `
		UPDATE sys_users SET username = `+p(1)+`, password_hash = `+p(2)+`, role = `+p(3)+`, is_active = TRUE, mfa_enabled = FALSE,
			mfa_secret = '', super_owner = FALSE, password_pending = FALSE, updated_at = `+p(4)+`
		WHERE id = `+p(5),
		name, serverAccountPasswordMarker, mirrorRole, now, id)
	if err != nil {
		return "", err
	}
	if n, _ := res.RowsAffected(); n > 0 {
		return id, nil
	}
	_, err = db.ExecContext(ctx, `
		INSERT INTO sys_users (id, username, password_hash, role, is_active, mfa_enabled, mfa_secret, super_owner, password_pending, created_at, updated_at)
		VALUES (`+p(1)+`, `+p(2)+`, `+p(3)+`, `+p(4)+`, TRUE, FALSE, '', FALSE, FALSE, `+p(5)+`, `+p(6)+`)`,
		id, name, serverAccountPasswordMarker, mirrorRole, now, now)
	if err != nil {
		return "", err
	}
	return id, nil
}

// HasDatabaseAccountNamed reports whether a database account (not a server
// account's row) of this database has the name, ignoring case.
func (s *Service) HasDatabaseAccountNamed(ctx context.Context, name string) (bool, error) {
	q := `SELECT id FROM sys_users WHERE LOWER(username) = LOWER(` + s.driver.Dialect().Placeholder(1) + `)`
	var id string
	err := s.driver.DB().QueryRowContext(ctx, q, strings.TrimSpace(name)).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return !IsServerAccountMirror(id), nil
}
