package control

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"
)

// Server accounts are identities kept at server level
// (docs/specs/server_access_model.md). Their names carry no "@" suffix
// (directory accounts will be name@domain), are unique across the server, and
// compare without regard to case. An account holds server roles, which give
// no data access, and grants, which give data access and no server
// administration (server_grants.go). A new account has neither.

// ErrServerAccountNotFound is returned when no server account has the id or name.
var ErrServerAccountNotFound = errors.New("server account not found")

// ErrServerAccountExists is returned when a name is already taken, ignoring case.
var ErrServerAccountExists = errors.New("server account name already in use")

// ErrInvalidServerAccountName is returned for an empty name, one longer than
// the limit, or one containing "@" or whitespace.
var ErrInvalidServerAccountName = errors.New("invalid server account name")

// ErrLastAdministrator is returned when an operation would leave the server
// without an active administer_server account, once one exists.
var ErrLastAdministrator = errors.New("the last active administer_server account cannot be disabled, demoted or deleted")

// ErrInvalidServerAccount is returned, wrapped with the reason, when a request
// is not valid: a missing or over-long password, an unknown role.
var ErrInvalidServerAccount = errors.New("invalid server account")

// ErrRevisionMismatch is returned when a write names a revision of the
// account (If-Match) that is not the current one: someone else changed it.
var ErrRevisionMismatch = errors.New("the server account changed since that revision was read")

// ErrPasswordChangeNotRequired is returned when an account changes its own
// password without signing in, but no administrator asked it to.
var ErrPasswordChangeNotRequired = errors.New("this server account is not required to change its password")

func invalidServerAccount(reason string) error {
	return fmt.Errorf("%w: %s", ErrInvalidServerAccount, reason)
}

// ErrInvalidCredentials is returned for an unknown account, a wrong password
// or a disabled account, so a caller cannot tell them apart.
var ErrInvalidCredentials = errors.New("invalid credentials")

// ReservedError is a write that sets a field the server does not enforce yet
// (spec 1.3): nothing of the request is stored.
type ReservedError struct {
	Fields []string
}

func (e *ReservedError) Error() string {
	return "reserved, no effect yet: " + strings.Join(e.Fields, ", ")
}

// AnyRevision skips the revision check of a write (no If-Match).
const AnyRevision int64 = -1

// Server roles (spec 2.2). None of them gives access to records.
const (
	RoleAdministerServer     = "administer_server"
	RoleManageAccounts       = "manage_accounts"
	RoleManageSolutions      = "manage_solutions"
	RoleManageBackups        = "manage_backups"
	RoleConfigureAccessPaths = "configure_access_paths"
	RoleViewMonitoring       = "view_monitoring"
)

// ServerRoles lists every server role, in the order the interface shows them.
func ServerRoles() []string {
	return []string{RoleAdministerServer, RoleManageAccounts, RoleManageSolutions,
		RoleManageBackups, RoleConfigureAccessPaths, RoleViewMonitoring}
}

// ServerRoleEnforced reports whether the server enforces a role yet. The
// others are reserved: setting one answers 501 (spec 3.5).
func ServerRoleEnforced(role string) bool {
	return role == RoleAdministerServer
}

// AuthMethodPassword is the only sign-in method of phase A; directory and
// oauth are reserved.
const AuthMethodPassword = "password"

// maxServerAccountNameLength is the limit of sys_users.username (VARCHAR(64)),
// where each database keeps the account's row: a longer name could be
// created but never sign in.
const maxServerAccountNameLength = 64

// ServerAccount is a server-level identity and its server roles.
type ServerAccount struct {
	// ID is random, made with the account and never changed or reused.
	ID         string   `json:"id"`
	Name       string   `json:"name"`
	Active     bool     `json:"active"`
	AuthMethod string   `json:"auth_method"`
	Roles      []string `json:"roles"`
	// Revision rises with every security change to the account (password,
	// active, roles, name, any of its grants) and never goes back.
	// Sessions are bound to it.
	Revision int64 `json:"revision"`
	// MustChangePassword is set when an administrator or the host gave the
	// account a password its holder has to replace: no session opens with
	// it, and only the change itself (ChangeServerAccountPassword) clears it.
	MustChangePassword bool      `json:"must_change_password"`
	UpdatedAt          time.Time `json:"updated_at"`
}

// HasRole reports whether the account holds a server role.
func (a *ServerAccount) HasRole(role string) bool {
	for _, r := range a.Roles {
		if r == role {
			return true
		}
	}
	return false
}

// NewServerAccount is what creating an account takes. Active defaults to true.
type NewServerAccount struct {
	Name     string
	Password string
	Active   *bool
	Roles    []string
}

// ServerAccountChanges are the fields PATCH changes; nil leaves one as is.
type ServerAccountChanges struct {
	Name   *string
	Active *bool
}

// maxServerAccountPasswordBytes is bcrypt's input limit. Longer passwords would
// be refused by the hash with an unclear error, so they are refused here.
const maxServerAccountPasswordBytes = 72

// timingHash is computed once, on first use, so that a failed lookup costs as
// much as a real password check without slowing every program that links this package.
var (
	timingHashOnce sync.Once
	timingHash     string
)

// burnServerAccountCheck spends the time of a real bcrypt comparison.
func burnServerAccountCheck(password string) {
	timingHashOnce.Do(func() {
		hash, err := bcrypt.GenerateFromPassword([]byte("file4base-server-account-timing"), bcrypt.DefaultCost)
		if err != nil {
			panic(fmt.Sprintf("control: bcrypt unavailable: %v", err))
		}
		timingHash = string(hash)
	})
	_ = bcrypt.CompareHashAndPassword([]byte(timingHash), []byte(password))
}

func validateServerAccountPassword(password string) error {
	if password == "" {
		return invalidServerAccount("password is required")
	}
	if len(password) > maxServerAccountPasswordBytes {
		return invalidServerAccount(fmt.Sprintf("password is longer than %d bytes", maxServerAccountPasswordBytes))
	}
	return nil
}

func hashServerAccountPassword(password string) (string, error) {
	if err := validateServerAccountPassword(password); err != nil {
		return "", err
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return "", fmt.Errorf("failed hashing password: %w", err)
	}
	return string(hash), nil
}

func normalizeServerAccountName(name string) (string, string, error) {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" || len(trimmed) > maxServerAccountNameLength {
		return "", "", ErrInvalidServerAccountName
	}
	if strings.ContainsAny(trimmed, "@ \t\r\n") {
		return "", "", ErrInvalidServerAccountName
	}
	return trimmed, strings.ToLower(trimmed), nil
}

// normalizeServerRoles returns the roles to store, sorted and without
// duplicates. An unknown role is invalid; a reserved one answers
// ReservedError, so the API never accepts a role it does not apply.
func normalizeServerRoles(roles []string) ([]string, error) {
	known := map[string]bool{}
	for _, r := range ServerRoles() {
		known[r] = true
	}
	seen := map[string]bool{}
	out := make([]string, 0, len(roles))
	var reserved []string
	for _, raw := range roles {
		role := strings.TrimSpace(raw)
		if !known[role] {
			return nil, invalidServerAccount(fmt.Sprintf("unknown server role %q", raw))
		}
		if seen[role] {
			continue
		}
		seen[role] = true
		if !ServerRoleEnforced(role) {
			reserved = append(reserved, "roles."+role)
			continue
		}
		out = append(out, role)
	}
	if len(reserved) > 0 {
		sort.Strings(reserved)
		return nil, &ReservedError{Fields: reserved}
	}
	sort.Strings(out)
	return out, nil
}

func serverAccountNowText() string {
	return time.Now().UTC().Format(time.RFC3339Nano)
}

// queryer is satisfied by *sql.DB and *sql.Tx, so reads can run inside a transaction.
type queryer interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

// inTx runs fn in a transaction, committed when fn succeeds.
func (s *Store) inTx(ctx context.Context, fn func(tx *sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

// CreateServerAccount adds an account. The password is stored only as a
// bcrypt hash. The account has the roles asked for and no grant.
func (s *Store) CreateServerAccount(ctx context.Context, in NewServerAccount) (*ServerAccount, error) {
	display, key, err := normalizeServerAccountName(in.Name)
	if err != nil {
		return nil, err
	}
	roles, err := normalizeServerRoles(in.Roles)
	if err != nil {
		return nil, err
	}
	hash, err := hashServerAccountPassword(in.Password)
	if err != nil {
		return nil, err
	}
	id, err := newServerAccountID()
	if err != nil {
		return nil, err
	}
	active := in.Active == nil || *in.Active
	var acc *ServerAccount
	err = s.inTx(ctx, func(tx *sql.Tx) error {
		var exists int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(1) FROM server_accounts WHERE name_key = ?`, key).Scan(&exists); err != nil {
			return err
		}
		if exists > 0 {
			return ErrServerAccountExists
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO server_accounts (id, name_key, name, password_hash, is_active, revision, updated_at)
			VALUES (?, ?, ?, ?, ?, 0, ?)`,
			id, key, display, hash, boolToInt(active), serverAccountNowText()); err != nil {
			return err
		}
		if err := writeServerRoles(ctx, tx, id, roles); err != nil {
			return err
		}
		acc, err = loadServerAccount(ctx, tx, "id", id)
		return err
	})
	if err != nil {
		return nil, err
	}
	return acc, nil
}

// GetServerAccount returns one account by id.
func (s *Store) GetServerAccount(ctx context.Context, id string) (*ServerAccount, error) {
	if strings.TrimSpace(id) == "" {
		return nil, ErrServerAccountNotFound
	}
	return loadServerAccount(ctx, s.db, "id", id)
}

// GetServerAccountByName returns one account by name, ignoring case.
func (s *Store) GetServerAccountByName(ctx context.Context, name string) (*ServerAccount, error) {
	_, key, err := normalizeServerAccountName(name)
	if err != nil {
		return nil, ErrServerAccountNotFound
	}
	return loadServerAccount(ctx, s.db, "name_key", key)
}

// ServerAccountQuery filters and pages the account list. Zero values mean no
// filter; Page starts at 1.
type ServerAccountQuery struct {
	Q        string
	Name     string
	Active   *bool
	Role     string
	Sort     string
	Page     int
	PageSize int
}

// ServerAccountSorts are the sort keys ListServerAccounts accepts.
var ServerAccountSorts = map[string]string{
	"name":        "name_key ASC",
	"-name":       "name_key DESC",
	"updated_at":  "updated_at ASC, name_key ASC",
	"-updated_at": "updated_at DESC, name_key ASC",
}

// ListServerAccounts returns one page of accounts and the number of accounts
// matching the query. Filtering and paging run in the store.
func (s *Store) ListServerAccounts(ctx context.Context, q ServerAccountQuery) ([]ServerAccount, int, error) {
	var where []string
	var args []any
	if q.Q != "" {
		where = append(where, `instr(name_key, ?) > 0`)
		args = append(args, strings.ToLower(strings.TrimSpace(q.Q)))
	}
	if q.Name != "" {
		where = append(where, `name_key = ?`)
		args = append(args, strings.ToLower(strings.TrimSpace(q.Name)))
	}
	if q.Active != nil {
		where = append(where, `is_active = ?`)
		args = append(args, boolToInt(*q.Active))
	}
	if q.Role != "" {
		where = append(where, `id IN (SELECT account_id FROM server_account_roles WHERE role = ?)`)
		args = append(args, q.Role)
	}
	clause := ""
	if len(where) > 0 {
		clause = " WHERE " + strings.Join(where, " AND ")
	}
	var total int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(1) FROM server_accounts`+clause, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	order, ok := ServerAccountSorts[q.Sort]
	if !ok {
		order = ServerAccountSorts["name"]
	}
	query := `SELECT id FROM server_accounts` + clause + ` ORDER BY ` + order
	if q.PageSize > 0 {
		page := q.Page
		if page < 1 {
			page = 1
		}
		query += fmt.Sprintf(" LIMIT %d OFFSET %d", q.PageSize, (page-1)*q.PageSize)
	}
	ids, err := scanStrings(ctx, s.db, query, args...)
	if err != nil {
		return nil, 0, err
	}
	out := make([]ServerAccount, 0, len(ids))
	for _, id := range ids {
		acc, err := loadServerAccount(ctx, s.db, "id", id)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, *acc)
	}
	return out, total, nil
}

// UpdateServerAccount renames an account or changes its active state.
// Disabling the last active administrator is refused.
func (s *Store) UpdateServerAccount(ctx context.Context, id string, ifRevision int64, ch ServerAccountChanges) (*ServerAccount, error) {
	var out *ServerAccount
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		acc, err := lockedServerAccount(ctx, tx, id, ifRevision)
		if err != nil {
			return err
		}
		name, key := acc.Name, strings.ToLower(acc.Name)
		if ch.Name != nil {
			if name, key, err = normalizeServerAccountName(*ch.Name); err != nil {
				return err
			}
			var taken int
			if err := tx.QueryRowContext(ctx,
				`SELECT COUNT(1) FROM server_accounts WHERE name_key = ? AND id <> ?`, key, id).Scan(&taken); err != nil {
				return err
			}
			if taken > 0 {
				return ErrServerAccountExists
			}
		}
		active := acc.Active
		if ch.Active != nil {
			active = *ch.Active
		}
		if acc.Active && !active && acc.HasRole(RoleAdministerServer) {
			if err := ensureAnotherActiveAdministrator(ctx, tx, id); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `
			UPDATE server_accounts SET name = ?, name_key = ?, is_active = ?, revision = revision + 1, updated_at = ?
			WHERE id = ?`, name, key, boolToInt(active), serverAccountNowText(), id); err != nil {
			return err
		}
		out, err = loadServerAccount(ctx, tx, "id", id)
		return err
	})
	return out, err
}

// SetServerAccountPassword replaces the password of an account. With
// mustChange, its holder has to choose a new one before any session opens.
func (s *Store) SetServerAccountPassword(ctx context.Context, id string, ifRevision int64, password string, mustChange bool) (*ServerAccount, error) {
	hash, err := hashServerAccountPassword(password)
	if err != nil {
		return nil, err
	}
	var out *ServerAccount
	err = s.inTx(ctx, func(tx *sql.Tx) error {
		if _, err := lockedServerAccount(ctx, tx, id, ifRevision); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx,
			`UPDATE server_accounts SET password_hash = ?, must_change_password = ?, revision = revision + 1, updated_at = ? WHERE id = ?`,
			hash, boolToInt(mustChange), serverAccountNowText(), id); err != nil {
			return err
		}
		out, err = loadServerAccount(ctx, tx, "id", id)
		return err
	})
	return out, err
}

// SetServerAccountRoles replaces the server roles of an account. Removing
// administer_server from the last active administrator is refused.
func (s *Store) SetServerAccountRoles(ctx context.Context, id string, ifRevision int64, roles []string) (*ServerAccount, error) {
	clean, err := normalizeServerRoles(roles)
	if err != nil {
		return nil, err
	}
	var out *ServerAccount
	err = s.inTx(ctx, func(tx *sql.Tx) error {
		acc, err := lockedServerAccount(ctx, tx, id, ifRevision)
		if err != nil {
			return err
		}
		keeps := false
		for _, r := range clean {
			keeps = keeps || r == RoleAdministerServer
		}
		if acc.Active && acc.HasRole(RoleAdministerServer) && !keeps {
			if err := ensureAnotherActiveAdministrator(ctx, tx, id); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM server_account_roles WHERE account_id = ?`, id); err != nil {
			return err
		}
		if err := writeServerRoles(ctx, tx, id, clean); err != nil {
			return err
		}
		if err := bumpServerAccountRevision(ctx, tx, id); err != nil {
			return err
		}
		out, err = loadServerAccount(ctx, tx, "id", id)
		return err
	})
	return out, err
}

// DeleteServerAccount removes an account, its roles and its grants in one
// transaction. Deleting the last active administrator is refused. A new
// account of the same name gets a new id, so nothing of this one is revived.
func (s *Store) DeleteServerAccount(ctx context.Context, id string, ifRevision int64) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		acc, err := lockedServerAccount(ctx, tx, id, ifRevision)
		if err != nil {
			return err
		}
		if acc.Active && acc.HasRole(RoleAdministerServer) {
			if err := ensureAnotherActiveAdministrator(ctx, tx, id); err != nil {
				return err
			}
		}
		for _, q := range []string{
			`DELETE FROM server_grants WHERE principal_type = 'account' AND principal_id = ?`,
			`DELETE FROM server_account_roles WHERE account_id = ?`,
			`DELETE FROM server_accounts WHERE id = ?`,
		} {
			if _, err := tx.ExecContext(ctx, q, id); err != nil {
				return err
			}
		}
		return nil
	})
}

// afterServerAccountPasswordCheck lets a test change the store between the
// password check and the read of the account.
var afterServerAccountPasswordCheck func()

// AuthenticateServerAccount checks a name and password. An unknown name costs
// the same bcrypt comparison as a wrong password, and every failure, including a
// disabled account, returns ErrInvalidCredentials. The account's revision is
// the one read with the password hash it verified, so SessionStamp is the
// state that was checked: a change landing after the read (a new password, a
// grant removed) gives the session an old stamp, refused on its first request.
func (s *Store) AuthenticateServerAccount(ctx context.Context, name, password string) (*ServerAccount, error) {
	_, key, err := normalizeServerAccountName(name)
	if err != nil {
		burnServerAccountCheck(password)
		return nil, ErrInvalidCredentials
	}
	var id, hash string
	var active, mustChange int
	var revision int64
	err = s.db.QueryRowContext(ctx,
		`SELECT id, password_hash, is_active, revision, must_change_password FROM server_accounts WHERE name_key = ?`, key).
		Scan(&id, &hash, &active, &revision, &mustChange)
	if errors.Is(err, sql.ErrNoRows) {
		burnServerAccountCheck(password)
		return nil, ErrInvalidCredentials
	}
	if err != nil {
		return nil, err
	}
	if err := bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)); err != nil {
		return nil, ErrInvalidCredentials
	}
	if active == 0 {
		return nil, ErrInvalidCredentials
	}
	if afterServerAccountPasswordCheck != nil {
		afterServerAccountPasswordCheck()
	}
	// Read by the id whose password was checked: an account deleted and
	// created again under the name since then is another account.
	acc, err := loadServerAccount(ctx, s.db, "id", id)
	if errors.Is(err, ErrServerAccountNotFound) {
		return nil, ErrInvalidCredentials
	}
	if err != nil {
		return nil, err
	}
	acc.Revision = revision
	acc.MustChangePassword = mustChange != 0
	return acc, nil
}

// ChangeServerAccountPassword lets the holder of an account an administrator
// gave a password to be changed (MustChangePassword) choose a new one, with
// the current password instead of a session. It fails as
// AuthenticateServerAccount does, with ErrPasswordChangeNotRequired for an
// account that has nothing to change, and with ErrRevisionMismatch when the
// account changed after its password was checked. The new password replaces
// the old one, clears the requirement and raises the revision, in one
// transaction.
func (s *Store) ChangeServerAccountPassword(ctx context.Context, name, current, newPassword string) (*ServerAccount, error) {
	if err := validateServerAccountPassword(newPassword); err != nil {
		return nil, err
	}
	acc, err := s.AuthenticateServerAccount(ctx, name, current)
	if err != nil {
		return nil, err
	}
	if !acc.MustChangePassword {
		return nil, ErrPasswordChangeNotRequired
	}
	if newPassword == current {
		return nil, invalidServerAccount("the new password must differ from the current one")
	}
	// The revision read with the password that was checked: an administrator
	// who reset the password again in between wins.
	return s.SetServerAccountPassword(ctx, acc.ID, acc.Revision, newPassword, false)
}

// SessionStamp is the stamp of a session opened with the account as read:
// see serverAccountStamp.
func (a *ServerAccount) SessionStamp() string {
	return serverAccountStamp(a.ID, a.Revision)
}

// lockedServerAccount reads an account inside a write transaction and checks
// the revision the caller read, if it names one.
func lockedServerAccount(ctx context.Context, tx *sql.Tx, id string, ifRevision int64) (*ServerAccount, error) {
	if strings.TrimSpace(id) == "" {
		return nil, ErrServerAccountNotFound
	}
	acc, err := loadServerAccount(ctx, tx, "id", id)
	if err != nil {
		return nil, err
	}
	if ifRevision != AnyRevision && ifRevision != acc.Revision {
		return nil, ErrRevisionMismatch
	}
	return acc, nil
}

func bumpServerAccountRevision(ctx context.Context, tx *sql.Tx, id string) error {
	_, err := tx.ExecContext(ctx,
		`UPDATE server_accounts SET revision = revision + 1, updated_at = ? WHERE id = ?`, serverAccountNowText(), id)
	return err
}

func writeServerRoles(ctx context.Context, tx *sql.Tx, id string, roles []string) error {
	for _, role := range roles {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO server_account_roles (account_id, role) VALUES (?, ?)`, id, role); err != nil {
			return err
		}
	}
	return nil
}

// loadServerAccount reads an account by column ("id" or "name_key").
func loadServerAccount(ctx context.Context, q queryer, column, value string) (*ServerAccount, error) {
	var (
		id, name, updated  string
		active, mustChange int
		revision           int64
	)
	if column != "id" && column != "name_key" {
		return nil, fmt.Errorf("control: no server account lookup by %q", column)
	}
	err := q.QueryRowContext(ctx, `
		SELECT id, name, is_active, updated_at, revision, must_change_password FROM server_accounts WHERE `+column+` = ?`, value).
		Scan(&id, &name, &active, &updated, &revision, &mustChange)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrServerAccountNotFound
	}
	if err != nil {
		return nil, err
	}
	acc := &ServerAccount{ID: id, Name: name, Active: active != 0, AuthMethod: AuthMethodPassword, Revision: revision,
		MustChangePassword: mustChange != 0}
	if t, err := time.Parse(time.RFC3339Nano, updated); err == nil {
		acc.UpdatedAt = t
	}
	acc.Roles, err = scanStrings(ctx, q, `SELECT role FROM server_account_roles WHERE account_id = ? ORDER BY role`, id)
	if err != nil {
		return nil, err
	}
	if acc.Roles == nil {
		acc.Roles = []string{}
	}
	return acc, nil
}

// scanStrings returns the first column of every row of a query.
func scanStrings(ctx context.Context, q queryer, query string, args ...any) ([]string, error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// ensureAnotherActiveAdministrator fails unless an active administer_server
// account other than id exists, so the server can always be administered.
func ensureAnotherActiveAdministrator(ctx context.Context, tx *sql.Tx, id string) error {
	var others int
	if err := tx.QueryRowContext(ctx, `
		SELECT COUNT(1) FROM server_accounts a JOIN server_account_roles r ON r.account_id = a.id
		WHERE r.role = ? AND a.is_active = 1 AND a.id <> ?`, RoleAdministerServer, id).Scan(&others); err != nil {
		return err
	}
	if others == 0 {
		return ErrLastAdministrator
	}
	return nil
}
