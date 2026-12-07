package control

import (
	"context"
	"errors"
)

// ErrAlreadySetUp is returned when the first administrator is asked for on a
// server that already has an active administer_server account.
var ErrAlreadySetUp = errors.New("this server is already set up: it has an active administer_server account")

// CountActiveAdministrators returns the number of active accounts holding
// administer_server. A server is set up when it is not zero (spec 6.2).
func (s *Store) CountActiveAdministrators(ctx context.Context) (int, error) {
	if s == nil || s.db == nil {
		return 0, errors.New("no control store")
	}
	return countActiveAdministrators(ctx, s)
}

func countActiveAdministrators(ctx context.Context, q queryer) (int, error) {
	var n int
	err := q.queryRow(ctx, `
		SELECT COUNT(1) FROM server_accounts a JOIN server_account_roles r ON r.account_id = a.id
		WHERE r.role = ? AND a.is_active = 1`, RoleAdministerServer).Scan(&n)
	return n, err
}

// CreateFirstAdministrator creates an active account holding
// administer_server, only while the server has none: checking and creating
// are one transaction, so of two concurrent calls one answers
// ErrAlreadySetUp (spec 6.2, "setup happens once"). A taken name answers
// ErrServerAccountExists.
func (s *Store) CreateFirstAdministrator(ctx context.Context, name, password string) (*ServerAccount, error) {
	return s.createFirstAdministrator(ctx, name, password, false, nil)
}

// CreateFirstAdministratorFromHost is CreateFirstAdministrator for the host's
// create-admin command: mustChange makes the holder change a generated
// password at the first sign-in, and the creation is audited as a host event
// in the same transaction.
func (s *Store) CreateFirstAdministratorFromHost(ctx context.Context, name, password string, mustChange bool, details []string) (*ServerAccount, error) {
	return s.createFirstAdministrator(ctx, name, password, mustChange, details)
}

func (s *Store) createFirstAdministrator(ctx context.Context, name, password string, mustChange bool, hostDetails []string) (*ServerAccount, error) {
	display, key, err := normalizeServerAccountName(name)
	if err != nil {
		return nil, err
	}
	hash, err := hashServerAccountPassword(password)
	if err != nil {
		return nil, err
	}
	id, err := newServerAccountID()
	if err != nil {
		return nil, err
	}
	var acc *ServerAccount
	err = s.inTx(ctx, func(tx *controlTx) error {
		admins, err := countActiveAdministrators(ctx, tx)
		if err != nil {
			return err
		}
		if admins > 0 {
			return ErrAlreadySetUp
		}
		var exists int
		if err := tx.queryRow(ctx, `SELECT COUNT(1) FROM server_accounts WHERE name_key = ?`, key).Scan(&exists); err != nil {
			return err
		}
		if exists > 0 {
			return ErrServerAccountExists
		}
		if _, err := tx.exec(ctx, `
			INSERT INTO server_accounts (id, name_key, name, password_hash, must_change_password, is_active, revision, updated_at)
			VALUES (?, ?, ?, ?, ?, 1, 0, ?)`, id, key, display, hash, boolToInt(mustChange), serverAccountNowText()); err != nil {
			return err
		}
		if err := writeServerRoles(ctx, tx, id, []string{RoleAdministerServer}); err != nil {
			return err
		}
		if acc, err = loadServerAccount(ctx, tx, "id", id); err != nil {
			return err
		}
		if hostDetails != nil {
			return recordHostEvent(ctx, tx, "create-admin", acc, hostDetails)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return acc, nil
}

// ServerAccountRecovery is what the host's recovery command changes on an
// account. A zero value changes nothing but the revision.
type ServerAccountRecovery struct {
	// Password replaces the password when not empty.
	Password string
	// MustChangePassword, with a Password, makes its holder choose a new one
	// before any session opens (a generated password). Without it, a new
	// password clears an earlier requirement: the person at the host chose it.
	MustChangePassword bool
	// Enable makes the account active.
	Enable bool
	// GrantAdmin adds administer_server to its roles.
	GrantAdmin bool
	// HostDetails, when not nil, audits the recovery as a host event, in
	// the same transaction: what changed, in words, never the password.
	HostDetails []string
}

// RecoverServerAccount applies a recovery from the host to the account of
// that name, in one transaction, and raises its revision, so every open
// session of the account ends on its next request (spec 2.5, 6.2). It takes
// no If-Match: the person at the host is the last resort.
func (s *Store) RecoverServerAccount(ctx context.Context, name string, r ServerAccountRecovery) (*ServerAccount, error) {
	_, key, err := normalizeServerAccountName(name)
	if err != nil {
		return nil, ErrServerAccountNotFound
	}
	hash := ""
	if r.Password != "" {
		if hash, err = hashServerAccountPassword(r.Password); err != nil {
			return nil, err
		}
	}
	var out *ServerAccount
	err = s.inTx(ctx, func(tx *controlTx) error {
		acc, err := loadServerAccount(ctx, tx, "name_key", key)
		if err != nil {
			return err
		}
		if hash != "" {
			if _, err := tx.exec(ctx, `UPDATE server_accounts SET password_hash = ?, must_change_password = ? WHERE id = ?`,
				hash, boolToInt(r.MustChangePassword), acc.ID); err != nil {
				return err
			}
		}
		if r.Enable && !acc.Active {
			if _, err := tx.exec(ctx, `UPDATE server_accounts SET is_active = 1 WHERE id = ?`, acc.ID); err != nil {
				return err
			}
		}
		if r.GrantAdmin && !acc.HasRole(RoleAdministerServer) {
			if err := writeServerRoles(ctx, tx, acc.ID, []string{RoleAdministerServer}); err != nil {
				return err
			}
		}
		if err := bumpServerAccountRevision(ctx, tx, acc.ID); err != nil {
			return err
		}
		if out, err = loadServerAccount(ctx, tx, "id", acc.ID); err != nil {
			return err
		}
		if r.HostDetails != nil {
			return recordHostEvent(ctx, tx, "reset-password", out, r.HostDetails)
		}
		return nil
	})
	return out, err
}
