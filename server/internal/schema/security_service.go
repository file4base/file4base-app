package schema

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/file4base/file4base-app/server/internal/dbal"
	"github.com/google/uuid"
	"golang.org/x/crypto/bcrypt"
)

type UserMetadata struct {
	ID         string `json:"id"`
	Username   string `json:"username"`
	Role       string `json:"role"` // "owner", "admin", "user"
	IsActive   bool   `json:"is_active"`
	MFAEnabled bool   `json:"mfa_enabled"`
	SuperOwner bool   `json:"super_owner"`
	// PasswordPending marks an account created by a solution import or a
	// FileMaker migration without a usable password (#198). It cannot sign
	// in until a password is set, which clears the flag.
	PasswordPending bool      `json:"password_pending"`
	CreatedAt       time.Time `json:"created_at"`
	UpdatedAt       time.Time `json:"updated_at"`
}

type UserLayoutPermission struct {
	ID          string `json:"id"`
	UserID      string `json:"user_id"`
	LayoutID    string `json:"layout_id"`
	LayoutName  string `json:"layout_name,omitempty"`
	AccessLevel string `json:"access_level"` // "read_write", "read_only", "none"
}

type UserTablePermission struct {
	ID              string `json:"id" msgpack:"id,omitempty"`
	UserID          string `json:"user_id" msgpack:"user_id,omitempty"`
	TableName       string `json:"table_name" msgpack:"table_name"`
	AccessLevel     string `json:"access_level" msgpack:"access_level"` // "read_write", "read_only", "none"
	CanCreate       bool   `json:"can_create" msgpack:"can_create"`
	CanEdit         bool   `json:"can_edit" msgpack:"can_edit"`
	CanDelete       bool   `json:"can_delete" msgpack:"can_delete"`
	CanModifySchema bool   `json:"can_modify_schema" msgpack:"can_modify_schema"`
}

type AuthUser struct {
	ID               string                 `json:"id"`
	Username         string                 `json:"username"`
	Role             string                 `json:"role"`
	IsActive         bool                   `json:"is_active"`
	MFAEnabled       bool                   `json:"mfa_enabled"`
	SuperOwner       bool                   `json:"super_owner"`
	Permissions      []UserLayoutPermission `json:"permissions"`
	TablePermissions []UserTablePermission  `json:"table_permissions,omitempty"`
	// Stamp identifies the account state the user signed in with (see
	// AccountStamp); it is stored in the session, never sent to clients.
	Stamp string `json:"-"`
}

// ErrAccountNotFound is returned when an account does not exist (any more).
var ErrAccountNotFound = errors.New("account not found")

// AccountStamp summarizes the security state of an account: its password
// hash, role and active flag. Any change to them (password rotation, role
// change, deactivation) changes the stamp, which invalidates the sessions
// opened before the change.
func AccountStamp(passwordHash, role string, isActive, superOwner bool) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s\x00%s\x00%t\x00%t", passwordHash, role, isActive, superOwner)))
	return hex.EncodeToString(sum[:])
}

// CurrentAccountStamp returns the AccountStamp of an account as stored now,
// or ErrAccountNotFound when it was deleted.
func (s *Service) CurrentAccountStamp(ctx context.Context, userID string) (string, error) {
	q := `SELECT password_hash, role, COALESCE(is_active, TRUE), COALESCE(super_owner, FALSE) FROM sys_users WHERE id = $1`
	if s.driver.Dialect().Engine() != dbal.EnginePostgres {
		q = `SELECT password_hash, role, COALESCE(is_active, TRUE), COALESCE(super_owner, FALSE) FROM sys_users WHERE id = ?`
	}
	var hash, role string
	var active, superOwner bool
	if err := s.driver.DB().QueryRowContext(ctx, q, userID).Scan(&hash, &role, &active, &superOwner); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "", ErrAccountNotFound
		}
		return "", err
	}
	return AccountStamp(hash, role, active, superOwner), nil
}

// Access levels a user can hold on a layout.
const (
	AccessReadWrite = "read_write"
	AccessReadOnly  = "read_only"
	AccessNone      = "none"
)

// ErrInvalidCredentials is returned by Authenticate for any username/password mismatch.
// The message is deliberately identical for unknown users and wrong passwords.
var ErrInvalidCredentials = errors.New("invalid username or password")

// ErrPasswordRequired is a sign-in without a password.
var ErrPasswordRequired = errors.New("password is required")

var (
	dummyHashOnce sync.Once
	dummyHash     []byte
)

// burnPasswordCheck spends the same time as a real bcrypt comparison so that
// response timing does not reveal whether a username exists.
// BurnPasswordCheck takes as long as a wrong password, for a sign-in
// refused before any password is compared.
func BurnPasswordCheck(password string) { burnPasswordCheck(password) }

func burnPasswordCheck(password string) {
	dummyHashOnce.Do(func() {
		dummyHash, _ = bcrypt.GenerateFromPassword([]byte("file4base-timing-equalizer"), bcrypt.DefaultCost)
	})
	_ = bcrypt.CompareHashAndPassword(dummyHash, []byte(password))
}

func isValidRole(role string) bool {
	return role == "owner" || role == "admin" || role == "user"
}

func isValidAccessLevel(level string) bool {
	return level == AccessReadWrite || level == AccessReadOnly || level == AccessNone
}

// Authenticate verifies user credentials and returns the user with layout permissions.
// Both the username and the password must match the same account. When the
// account has Google Authenticator MFA enabled, a valid 6-digit TOTP code must
// also be supplied in totpCode.
func (s *Service) Authenticate(ctx context.Context, username, password string, totpCode ...string) (*AuthUser, error) {
	if strings.TrimSpace(password) == "" {
		return nil, ErrPasswordRequired
	}
	cleanUser := strings.ToLower(strings.TrimSpace(username))
	if cleanUser == "" {
		return nil, errors.New("username is required")
	}

	db := s.driver.DB()
	dialect := s.driver.Dialect()

	var id, uName, hash, role, mfaSecret string
	var isActive, mfaEnabled, superOwner bool

	q := `SELECT id, username, password_hash, role, COALESCE(is_active, TRUE), COALESCE(mfa_enabled, FALSE), COALESCE(mfa_secret, ''), COALESCE(super_owner, FALSE) FROM sys_users WHERE LOWER(username) = LOWER($1) AND id NOT LIKE 'srv-%' LIMIT 1`
	if dialect.Engine() != dbal.EnginePostgres {
		q = `SELECT id, username, password_hash, role, COALESCE(is_active, TRUE), COALESCE(mfa_enabled, FALSE), COALESCE(mfa_secret, ''), COALESCE(super_owner, FALSE) FROM sys_users WHERE LOWER(username) = LOWER(?) AND id NOT LIKE 'srv-%' LIMIT 1`
	}
	if err := db.QueryRowContext(ctx, q, cleanUser).Scan(&id, &uName, &hash, &role, &isActive, &mfaEnabled, &mfaSecret, &superOwner); err != nil {
		// Fallback for older unmigrated catalog tables in tests
		qLegacy := `SELECT id, username, password_hash, role, COALESCE(is_active, TRUE) FROM sys_users WHERE LOWER(username) = LOWER($1) AND id NOT LIKE 'srv-%' LIMIT 1`
		if dialect.Engine() != dbal.EnginePostgres {
			qLegacy = `SELECT id, username, password_hash, role, COALESCE(is_active, TRUE) FROM sys_users WHERE LOWER(username) = LOWER(?) AND id NOT LIKE 'srv-%' LIMIT 1`
		}
		if errLegacy := db.QueryRowContext(ctx, qLegacy, cleanUser).Scan(&id, &uName, &hash, &role, &isActive); errLegacy != nil {
			burnPasswordCheck(password)
			return nil, ErrInvalidCredentials
		}
	}

	// The row of a server account is an identity, never a credential: the
	// server account signs in through the control store only. Whatever hash
	// such a row holds, it is not compared, and it takes as long as a wrong
	// password.
	if IsServerAccountMirror(id) {
		burnPasswordCheck(password)
		return nil, ErrInvalidCredentials
	}

	if err := bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)); err != nil {
		return nil, ErrInvalidCredentials
	}

	if !isActive {
		return nil, errors.New("user account is deactivated")
	}

	if mfaEnabled && strings.TrimSpace(mfaSecret) != "" {
		code := ""
		if len(totpCode) > 0 {
			code = strings.TrimSpace(totpCode[0])
		}
		if code == "" {
			return nil, ErrMFARequired
		}
		if !VerifyTOTP(mfaSecret, code, time.Now().UTC()) {
			return nil, ErrInvalidMFACode
		}
	}

	// Fetch permissions
	perms, err := s.GetUserPermissions(ctx, id)
	if err != nil {
		perms = make([]UserLayoutPermission, 0)
	}
	tablePerms, err := s.GetUserTablePermissions(ctx, id)
	if err != nil {
		tablePerms = make([]UserTablePermission, 0)
	}

	return &AuthUser{
		ID:               id,
		Username:         uName,
		Role:             role,
		IsActive:         isActive,
		MFAEnabled:       mfaEnabled,
		SuperOwner:       superOwner,
		Permissions:      perms,
		TablePermissions: tablePerms,
		Stamp:            AccountStamp(hash, role, isActive, superOwner),
	}, nil
}

// StoredSuperOwner reads the stored super-owner flag of an account. Unlike
// GetUser, it never falls back to a query without the column, so an
// authorization check built on it fails closed.
func (s *Service) StoredSuperOwner(ctx context.Context, id string) (bool, error) {
	q := `SELECT COALESCE(super_owner, FALSE) FROM sys_users WHERE id = $1`
	if s.driver.Dialect().Engine() != dbal.EnginePostgres {
		q = `SELECT COALESCE(super_owner, FALSE) FROM sys_users WHERE id = ?`
	}
	var flag bool
	err := s.driver.DB().QueryRowContext(ctx, q, id).Scan(&flag)
	return flag, err
}

// VerifyUserPassword checks password against the stored hash of the account
// with this id. It returns ErrInvalidCredentials when the password does not
// match or the account does not exist, and spends a bcrypt comparison either
// way.
func (s *Service) VerifyUserPassword(ctx context.Context, id, password string) error {
	// A server account's row holds no password (see Authenticate).
	if IsServerAccountMirror(id) {
		burnPasswordCheck(password)
		return ErrInvalidCredentials
	}
	q := `SELECT password_hash FROM sys_users WHERE id = $1`
	if s.driver.Dialect().Engine() != dbal.EnginePostgres {
		q = `SELECT password_hash FROM sys_users WHERE id = ?`
	}
	var hash string
	if err := s.driver.DB().QueryRowContext(ctx, q, id).Scan(&hash); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			burnPasswordCheck(password)
			return ErrInvalidCredentials
		}
		return err
	}
	if bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) != nil {
		return ErrInvalidCredentials
	}
	return nil
}

// CountUsers returns the number of accounts registered in sys_users.
func (s *Service) CountUsers(ctx context.Context) (int, error) {
	var count int
	if err := s.driver.DB().QueryRowContext(ctx, `SELECT COUNT(*) FROM sys_users`).Scan(&count); err != nil {
		return 0, err
	}
	return count, nil
}

// EnsureCatalogCurrent applies the catalog migrations to a database that has
// a File4Base catalog, and does nothing to one that has none. Login and
// restore apply them; any other read of a database nobody has signed in to
// since an upgrade has to apply them first, or the catalog cannot be read.
func (s *Service) EnsureCatalogCurrent(ctx context.Context) error {
	if !s.HasSystemCatalog(ctx) {
		return nil
	}
	return s.EnsureSystemTables(ctx)
}

// HasSystemCatalog reports whether the database already contains the File4Base user catalog.
func (s *Service) HasSystemCatalog(ctx context.Context) bool {
	var count int
	return s.driver.DB().QueryRowContext(ctx, `SELECT COUNT(*) FROM sys_users`).Scan(&count) == nil
}

// GetUser returns a single user account by id.
func (s *Service) GetUser(ctx context.Context, id string) (*UserMetadata, error) {
	q := `SELECT id, username, role, COALESCE(is_active, TRUE), COALESCE(mfa_enabled, FALSE), COALESCE(super_owner, FALSE), COALESCE(password_pending, FALSE), created_at, updated_at FROM sys_users WHERE id = $1`
	if s.driver.Dialect().Engine() != dbal.EnginePostgres {
		q = `SELECT id, username, role, COALESCE(is_active, TRUE), COALESCE(mfa_enabled, FALSE), COALESCE(super_owner, FALSE), COALESCE(password_pending, FALSE), created_at, updated_at FROM sys_users WHERE id = ?`
	}
	var u UserMetadata
	if err := s.driver.DB().QueryRowContext(ctx, q, id).Scan(&u.ID, &u.Username, &u.Role, &u.IsActive, &u.MFAEnabled, &u.SuperOwner, &u.PasswordPending, &u.CreatedAt, &u.UpdatedAt); err != nil {
		qLegacy := `SELECT id, username, role, COALESCE(is_active, TRUE), created_at, updated_at FROM sys_users WHERE id = $1`
		if s.driver.Dialect().Engine() != dbal.EnginePostgres {
			qLegacy = `SELECT id, username, role, COALESCE(is_active, TRUE), created_at, updated_at FROM sys_users WHERE id = ?`
		}
		if errLegacy := s.driver.DB().QueryRowContext(ctx, qLegacy, id).Scan(&u.ID, &u.Username, &u.Role, &u.IsActive, &u.CreatedAt, &u.UpdatedAt); errLegacy != nil {
			return nil, errors.New("user not found")
		}
	}
	return &u, nil
}

// RolesWithAccounts returns the roles at least one account holds, whatever
// its state: those an fmrest grant from a file would open the Data API to.
// A row it cannot read is an error, never a role without accounts.
func (s *Service) RolesWithAccounts(ctx context.Context) (map[string]bool, error) {
	rows, err := s.driver.DB().QueryContext(ctx, `SELECT DISTINCT role FROM sys_users`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	roles := map[string]bool{}
	for rows.Next() {
		var role string
		if err := rows.Scan(&role); err != nil {
			return nil, err
		}
		roles[role] = true
	}
	return roles, rows.Err()
}

// countActiveOwners returns how many active owner accounts exist that can
// sign in: an owner still waiting for a password (#198) is not one.
func (s *Service) countActiveOwners(ctx context.Context) int {
	var count int
	_ = s.driver.DB().QueryRowContext(ctx, `SELECT COUNT(*) FROM sys_users WHERE role = 'owner' AND COALESCE(is_active, TRUE) = TRUE AND COALESCE(password_pending, FALSE) = FALSE`).Scan(&count)
	return count
}

// LayoutAccess returns the access level a user holds on a layout.
// A layout without an explicit permission row defaults to read_write.
func (s *Service) LayoutAccess(ctx context.Context, userID, layoutID string) (string, error) {
	level, err := s.layoutAccessFromRows(ctx, userID, layoutID)
	if err != nil {
		return level, err
	}
	s.shadowLayoutAccess(ctx, userID, layoutID, level)
	return level, nil
}

// layoutAccessFromRows is LayoutAccess as the explicit rows give it.
func (s *Service) layoutAccessFromRows(ctx context.Context, userID, layoutID string) (string, error) {
	if IsServerAccountMirror(userID) {
		return mirrorAccess(ctx, userID), nil
	}
	q := `SELECT access_level FROM sys_user_permissions WHERE user_id = $1 AND layout_id = $2`
	if s.driver.Dialect().Engine() != dbal.EnginePostgres {
		q = `SELECT access_level FROM sys_user_permissions WHERE user_id = ? AND layout_id = ?`
	}
	var level string
	err := s.driver.DB().QueryRowContext(ctx, q, userID, layoutID).Scan(&level)
	if errors.Is(err, sql.ErrNoRows) {
		return AccessReadWrite, nil
	}
	if err != nil {
		return AccessNone, fmt.Errorf("failed resolving layout access: %w", err)
	}
	if !isValidAccessLevel(level) {
		return AccessNone, nil
	}
	return level, nil
}

// TablePermissionFor returns the explicit table permission row for userID on
// tableName, or (nil, nil) if no explicit per-table rule has been set.
func (s *Service) TablePermissionFor(ctx context.Context, userID, tableName string) (*UserTablePermission, error) {
	if IsServerAccountMirror(userID) {
		// A server account's access is its grant's level: no explicit row.
		return nil, nil
	}
	q := `SELECT id, user_id, table_name, access_level, can_create, can_edit, can_delete, can_modify_schema
	      FROM sys_table_permissions
	      WHERE user_id = $1 AND LOWER(table_name) = LOWER($2)`
	if s.driver.Dialect().Engine() != dbal.EnginePostgres {
		q = `SELECT id, user_id, table_name, access_level, can_create, can_edit, can_delete, can_modify_schema
		      FROM sys_table_permissions
		      WHERE user_id = ? AND LOWER(table_name) = LOWER(?)`
	}
	var p UserTablePermission
	err := s.driver.DB().QueryRowContext(ctx, q, userID, tableName).Scan(
		&p.ID, &p.UserID, &p.TableName, &p.AccessLevel,
		&p.CanCreate, &p.CanEdit, &p.CanDelete, &p.CanModifySchema,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		// A permission that cannot be read is not "no explicit permission":
		// that would fall back to the layout-derived default, which is
		// read-write. EnsureSystemTables creates the table, so this is a
		// real failure and access is refused.
		return nil, fmt.Errorf("failed reading table permission: %w", err)
	}
	return &p, nil
}

// TableAccess returns the access level a user holds on a base table.
// If an explicit row exists in sys_table_permissions for (user_id, table_name),
// it takes precedence; otherwise access is derived from the most permissive
// layout built on the table (defaulting to read_write).
func (s *Service) TableAccess(ctx context.Context, userID, tableName string) (string, error) {
	level, err := s.tableAccessFromRows(ctx, userID, tableName)
	if err != nil {
		return level, err
	}
	s.shadowTableAccess(ctx, userID, tableName, level)
	return level, nil
}

// tableAccessFromRows is TableAccess as the explicit rows give it.
func (s *Service) tableAccessFromRows(ctx context.Context, userID, tableName string) (string, error) {
	if IsServerAccountMirror(userID) {
		return mirrorAccess(ctx, userID), nil
	}
	tp, err := s.TablePermissionFor(ctx, userID, tableName)
	if err != nil {
		return AccessNone, err
	}
	if tp != nil {
		if !isValidAccessLevel(tp.AccessLevel) {
			return AccessNone, nil
		}
		if tp.AccessLevel == AccessReadWrite && !tp.CanCreate && !tp.CanEdit && !tp.CanDelete {
			return AccessReadOnly, nil
		}
		return tp.AccessLevel, nil
	}
	q := `SELECT p.access_level
	      FROM sys_layouts l
	      JOIN sys_table_occurrences o ON o.id = l.table_occurrence_id
	      JOIN sys_tables t ON t.id = o.base_table_id
	      LEFT JOIN sys_user_permissions p ON p.layout_id = l.id AND p.user_id = $1
	      WHERE t.name = $2`
	if s.driver.Dialect().Engine() != dbal.EnginePostgres {
		q = `SELECT p.access_level
		      FROM sys_layouts l
		      JOIN sys_table_occurrences o ON o.id = l.table_occurrence_id
		      JOIN sys_tables t ON t.id = o.base_table_id
		      LEFT JOIN sys_user_permissions p ON p.layout_id = l.id AND p.user_id = ?
		      WHERE t.name = ?`
	}
	rows, err := s.driver.DB().QueryContext(ctx, q, userID, tableName)
	if err != nil {
		return AccessNone, fmt.Errorf("failed resolving table access: %w", err)
	}
	defer rows.Close()

	rank := map[string]int{AccessNone: 0, AccessReadOnly: 1, AccessReadWrite: 2}
	best := -1
	for rows.Next() {
		var level sql.NullString
		if err := rows.Scan(&level); err != nil {
			return AccessNone, err
		}
		current := rank[AccessReadWrite]
		if level.Valid {
			current = rank[level.String] // unknown values rank as "none"
		}
		if current > best {
			best = current
		}
	}
	if err := rows.Err(); err != nil {
		return AccessNone, err
	}

	switch best {
	case -1, 2:
		return AccessReadWrite, nil
	case 1:
		return AccessReadOnly, nil
	default:
		return AccessNone, nil
	}
}

// ListUsers returns all registered users
func (s *Service) ListUsers(ctx context.Context) ([]UserMetadata, error) {
	db := s.driver.DB()
	rows, err := db.QueryContext(ctx, `SELECT id, username, role, COALESCE(is_active, TRUE), COALESCE(mfa_enabled, FALSE), COALESCE(super_owner, FALSE), COALESCE(password_pending, FALSE), created_at, updated_at FROM sys_users ORDER BY username ASC`)
	hasMFA := true
	if err != nil {
		hasMFA = false
		rows, err = db.QueryContext(ctx, `SELECT id, username, role, COALESCE(is_active, TRUE), created_at, updated_at FROM sys_users ORDER BY username ASC`)
		if err != nil {
			return nil, fmt.Errorf("failed listing users: %w", err)
		}
	}
	defer rows.Close()

	users := make([]UserMetadata, 0)
	for rows.Next() {
		var u UserMetadata
		if hasMFA {
			if err := rows.Scan(&u.ID, &u.Username, &u.Role, &u.IsActive, &u.MFAEnabled, &u.SuperOwner, &u.PasswordPending, &u.CreatedAt, &u.UpdatedAt); err != nil {
				continue
			}
		} else {
			if err := rows.Scan(&u.ID, &u.Username, &u.Role, &u.IsActive, &u.CreatedAt, &u.UpdatedAt); err != nil {
				continue
			}
		}
		users = append(users, u)
	}
	return users, nil
}

// CreateUser creates a new user account with hashed password
func (s *Service) CreateUser(ctx context.Context, username, password, role string, isActive ...bool) (*UserMetadata, error) {
	active := true
	if len(isActive) > 0 {
		active = isActive[0]
	}
	return s.createUser(ctx, username, password, role, active, false)
}

// createPendingUser creates an inactive account whose password nobody knows,
// marked as waiting for one (#198) in the same statement.
func (s *Service) createPendingUser(ctx context.Context, username, role string) (*UserMetadata, error) {
	return s.createUser(ctx, username, randomSecret(), role, false, true)
}

func (s *Service) createUser(ctx context.Context, username, password, role string, active, pending bool) (*UserMetadata, error) {
	username = strings.TrimSpace(username)
	if username == "" || password == "" {
		return nil, errors.New("username and password are required")
	}
	if !isValidRole(role) {
		role = "user"
	}

	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return nil, fmt.Errorf("failed hashing password: %w", err)
	}

	db := s.driver.DB()
	dialect := s.driver.Dialect()
	id := uuid.NewString()
	now := time.Now().UTC()

	setID, err := s.privilegeSetFor(ctx, db, role)
	if err != nil {
		return nil, fmt.Errorf("failed assigning the privilege set of user: %w", err)
	}
	cols, marks := "id, username, password_hash, role, privilege_set_id, is_active", "?, ?, ?, ?, ?, ?"
	args := []interface{}{id, username, string(hash), role, setID, active}
	if pending {
		cols += ", password_pending"
		marks += ", TRUE"
	}
	cols += ", created_at, updated_at"
	marks += ", ?, ?"
	args = append(args, now, now)
	q := rebindPlaceholders(dialect.Engine(), "INSERT INTO sys_users ("+cols+") VALUES ("+marks+")")

	_, err = db.ExecContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("failed creating user: %w", err)
	}

	return &UserMetadata{
		ID:              id,
		Username:        username,
		Role:            role,
		IsActive:        active,
		PasswordPending: pending,
		CreatedAt:       now,
		UpdatedAt:       now,
	}, nil
}

// UpdateUser updates password and/or role and is_active. Setting a password
// clears the account's pending-password flag (#198). A role change moves the
// account to the privilege set of its new role (privilege_sets.go).
func (s *Service) UpdateUser(ctx context.Context, id, password, role string, isActive ...*bool) error {
	before, beforeErr := s.GetUser(ctx, id)
	if err := s.updateUserRow(ctx, id, password, role, isActive...); err != nil {
		return err
	}
	if beforeErr != nil || role == "" || role == before.Role || IsServerAccountMirror(id) {
		return nil
	}
	db := s.driver.DB()
	setID, err := s.privilegeSetFor(ctx, db, role)
	if err != nil {
		return fmt.Errorf("failed assigning the privilege set of user: %w", err)
	}
	_, err = db.ExecContext(ctx, rebindPlaceholders(s.driver.Dialect().Engine(), `UPDATE sys_users SET privilege_set_id = ? WHERE id = ?`), setID, id)
	return err
}

// updateUserRow is the account row part of UpdateUser.
func (s *Service) updateUserRow(ctx context.Context, id, password, role string, isActive ...*bool) error {
	db := s.driver.DB()
	dialect := s.driver.Dialect()
	now := time.Now().UTC()

	var activeVal *bool
	if len(isActive) > 0 {
		activeVal = isActive[0]
	}

	current, err := s.GetUser(ctx, id)
	if err != nil {
		return err
	}
	if role == "" {
		role = current.Role
	}
	if !isValidRole(role) {
		return fmt.Errorf("invalid role '%s'", role)
	}
	// Sign-in refuses a blank password, so storing one would clear the
	// pending-password flag (#198) of an account that still cannot sign in.
	if password != "" && strings.TrimSpace(password) == "" {
		return errors.New("the password cannot be blank")
	}
	// Never leave a database without an active owner
	if current.Role == "owner" && current.IsActive && !current.PasswordPending {
		demoted := role != "owner"
		deactivated := activeVal != nil && !*activeVal
		if (demoted || deactivated) && s.countActiveOwners(ctx) <= 1 {
			return errors.New("cannot demote or deactivate the only active owner account")
		}
	}

	if password != "" {
		hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
		if err != nil {
			return fmt.Errorf("failed hashing password: %w", err)
		}
		if activeVal != nil {
			q := `UPDATE sys_users SET password_hash = $1, role = $2, is_active = $3, password_pending = FALSE, updated_at = $4 WHERE id = $5`
			if dialect.Engine() != dbal.EnginePostgres {
				q = `UPDATE sys_users SET password_hash = ?, role = ?, is_active = ?, password_pending = FALSE, updated_at = ? WHERE id = ?`
			}
			_, err = db.ExecContext(ctx, q, string(hash), role, *activeVal, now, id)
			return err
		}
		q := `UPDATE sys_users SET password_hash = $1, role = $2, password_pending = FALSE, updated_at = $3 WHERE id = $4`
		if dialect.Engine() != dbal.EnginePostgres {
			q = `UPDATE sys_users SET password_hash = ?, role = ?, password_pending = FALSE, updated_at = ? WHERE id = ?`
		}
		_, err = db.ExecContext(ctx, q, string(hash), role, now, id)
		return err
	}

	if activeVal != nil {
		q := `UPDATE sys_users SET role = $1, is_active = $2, updated_at = $3 WHERE id = $4`
		if dialect.Engine() != dbal.EnginePostgres {
			q = `UPDATE sys_users SET role = ?, is_active = ?, updated_at = ? WHERE id = ?`
		}
		_, err = db.ExecContext(ctx, q, role, *activeVal, now, id)
		return err
	}

	q := `UPDATE sys_users SET role = $1, updated_at = $2 WHERE id = $3`
	if dialect.Engine() != dbal.EnginePostgres {
		q = `UPDATE sys_users SET role = ?, updated_at = ? WHERE id = ?`
	}
	_, err = db.ExecContext(ctx, q, role, now, id)
	return err
}

// SetSuperOwner grants or revokes the server-wide super-owner privilege of an
// account. The caller is responsible for the policy around it (only an owner
// may hold it; who may change it). The account's security stamp changes as a
// result, so any session opened before the change is rejected on its next
// request.
func (s *Service) SetSuperOwner(ctx context.Context, id string, superOwner bool) error {
	current, err := s.GetUser(ctx, id)
	if err != nil {
		return err
	}
	if superOwner && current.Role != "owner" {
		return errors.New("super-owner can only be granted to an owner account")
	}
	db := s.driver.DB()
	dialect := s.driver.Dialect()
	now := time.Now().UTC()
	q := `UPDATE sys_users SET super_owner = $1, updated_at = $2 WHERE id = $3`
	if dialect.Engine() != dbal.EnginePostgres {
		q = `UPDATE sys_users SET super_owner = ?, updated_at = ? WHERE id = ?`
	}
	_, err = db.ExecContext(ctx, q, superOwner, now, id)
	return err
}

// DeleteUser deletes a user account (prevents deleting the last owner)
func (s *Service) DeleteUser(ctx context.Context, id string) error {
	db := s.driver.DB()
	dialect := s.driver.Dialect()

	// Check if this user is an owner
	var role string
	qRole := `SELECT role FROM sys_users WHERE id = $1`
	if dialect.Engine() != dbal.EnginePostgres {
		qRole = `SELECT role FROM sys_users WHERE id = ?`
	}
	if err := db.QueryRowContext(ctx, qRole, id).Scan(&role); err != nil {
		return errors.New("user not found")
	}

	if role == "owner" {
		var ownerCount int
		_ = db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sys_users WHERE role = 'owner'`).Scan(&ownerCount)
		if ownerCount <= 1 {
			return errors.New("cannot delete the only owner account")
		}
	}

	qDel := `DELETE FROM sys_users WHERE id = $1`
	if dialect.Engine() != dbal.EnginePostgres {
		qDel = `DELETE FROM sys_users WHERE id = ?`
	}
	_, err := db.ExecContext(ctx, qDel, id)
	return err
}

// GetUserPermissions returns all layout permissions for a given user
func (s *Service) GetUserPermissions(ctx context.Context, userID string) ([]UserLayoutPermission, error) {
	db := s.driver.DB()
	dialect := s.driver.Dialect()

	q := `SELECT p.id, p.user_id, p.layout_id, COALESCE(l.name, ''), p.access_level
	      FROM sys_user_permissions p
	      LEFT JOIN sys_layouts l ON l.id = p.layout_id
	      WHERE p.user_id = $1`
	if dialect.Engine() != dbal.EnginePostgres {
		q = `SELECT p.id, p.user_id, p.layout_id, COALESCE(l.name, ''), p.access_level
		      FROM sys_user_permissions p
		      LEFT JOIN sys_layouts l ON l.id = p.layout_id
		      WHERE p.user_id = ?`
	}

	rows, err := db.QueryContext(ctx, q, userID)
	if err != nil {
		return nil, fmt.Errorf("failed fetching user permissions: %w", err)
	}
	defer rows.Close()

	perms := make([]UserLayoutPermission, 0)
	for rows.Next() {
		var p UserLayoutPermission
		// A permission that cannot be read is not a missing one: that would
		// read as the read_write default.
		if err := rows.Scan(&p.ID, &p.UserID, &p.LayoutID, &p.LayoutName, &p.AccessLevel); err != nil {
			return nil, fmt.Errorf("failed reading user permissions: %w", err)
		}
		perms = append(perms, p)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("failed reading user permissions: %w", err)
	}
	return perms, nil
}

// SetUserPermissions replaces all layout permissions for a user.
// Every level is stored explicitly, including "none": a layout without a row
// defaults to read_write, so dropping "none" rows would silently grant access.
func (s *Service) SetUserPermissions(ctx context.Context, userID string, perms []UserLayoutPermission) error {
	for _, p := range perms {
		if p.LayoutID != "" && !isValidAccessLevel(p.AccessLevel) {
			return fmt.Errorf("invalid access level '%s' for layout %s", p.AccessLevel, p.LayoutID)
		}
	}

	db := s.driver.DB()
	dialect := s.driver.Dialect()

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	// 1. Delete existing permissions
	qDel := `DELETE FROM sys_user_permissions WHERE user_id = $1`
	if dialect.Engine() != dbal.EnginePostgres {
		qDel = `DELETE FROM sys_user_permissions WHERE user_id = ?`
	}
	if _, err := tx.ExecContext(ctx, qDel, userID); err != nil {
		return fmt.Errorf("failed deleting old permissions: %w", err)
	}

	// 2. Insert the new permission set
	qIns := `INSERT INTO sys_user_permissions (id, user_id, layout_id, access_level, created_at) VALUES ($1, $2, $3, $4, $5)`
	if dialect.Engine() != dbal.EnginePostgres {
		qIns = `INSERT INTO sys_user_permissions (id, user_id, layout_id, access_level, created_at) VALUES (?, ?, ?, ?, ?)`
	}

	now := time.Now().UTC()
	seen := make(map[string]struct{}, len(perms))
	for _, p := range perms {
		if p.LayoutID == "" {
			continue
		}
		if _, dup := seen[p.LayoutID]; dup {
			continue
		}
		seen[p.LayoutID] = struct{}{}
		if _, err := tx.ExecContext(ctx, qIns, uuid.NewString(), userID, p.LayoutID, p.AccessLevel, now); err != nil {
			return fmt.Errorf("failed inserting permission for layout %s: %w", p.LayoutID, err)
		}
	}

	return tx.Commit()
}

// GetUserTablePermissions returns all explicit per-table permissions for a user.
func (s *Service) GetUserTablePermissions(ctx context.Context, userID string) ([]UserTablePermission, error) {
	db := s.driver.DB()
	dialect := s.driver.Dialect()

	q := `SELECT id, user_id, table_name, access_level, can_create, can_edit, can_delete, can_modify_schema
	      FROM sys_table_permissions
	      WHERE user_id = $1
	      ORDER BY table_name ASC`
	if dialect.Engine() != dbal.EnginePostgres {
		q = `SELECT id, user_id, table_name, access_level, can_create, can_edit, can_delete, can_modify_schema
		      FROM sys_table_permissions
		      WHERE user_id = ?
		      ORDER BY table_name ASC`
	}

	rows, err := db.QueryContext(ctx, q, userID)
	if err != nil {
		return nil, fmt.Errorf("failed fetching user table permissions: %w", err)
	}
	defer rows.Close()

	perms := make([]UserTablePermission, 0)
	for rows.Next() {
		var p UserTablePermission
		if err := rows.Scan(&p.ID, &p.UserID, &p.TableName, &p.AccessLevel, &p.CanCreate, &p.CanEdit, &p.CanDelete, &p.CanModifySchema); err != nil {
			continue
		}
		perms = append(perms, p)
	}
	return perms, nil
}

// SetUserTablePermissions replaces all per-table permissions for a user.
func (s *Service) SetUserTablePermissions(ctx context.Context, userID string, perms []UserTablePermission) error {
	for _, p := range perms {
		if strings.TrimSpace(p.TableName) != "" && !isValidAccessLevel(p.AccessLevel) {
			return fmt.Errorf("invalid access level '%s' for table %s", p.AccessLevel, p.TableName)
		}
	}

	db := s.driver.DB()
	dialect := s.driver.Dialect()

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	qDel := `DELETE FROM sys_table_permissions WHERE user_id = $1`
	if dialect.Engine() != dbal.EnginePostgres {
		qDel = `DELETE FROM sys_table_permissions WHERE user_id = ?`
	}
	if _, err := tx.ExecContext(ctx, qDel, userID); err != nil {
		return fmt.Errorf("failed deleting old table permissions: %w", err)
	}

	qIns := `INSERT INTO sys_table_permissions (id, user_id, table_name, access_level, can_create, can_edit, can_delete, can_modify_schema, created_at)
	         VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`
	if dialect.Engine() != dbal.EnginePostgres {
		qIns = `INSERT INTO sys_table_permissions (id, user_id, table_name, access_level, can_create, can_edit, can_delete, can_modify_schema, created_at)
		         VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`
	}

	now := time.Now().UTC()
	seen := make(map[string]struct{}, len(perms))
	for _, p := range perms {
		tName := strings.TrimSpace(p.TableName)
		if tName == "" {
			continue
		}
		key := strings.ToLower(tName)
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		canCreate := p.CanCreate
		canEdit := p.CanEdit
		canDelete := p.CanDelete
		canModify := p.CanModifySchema
		if p.AccessLevel == AccessNone || p.AccessLevel == AccessReadOnly {
			canCreate = false
			canEdit = false
			canDelete = false
			canModify = false
		}
		if _, err := tx.ExecContext(ctx, qIns, uuid.NewString(), userID, tName, p.AccessLevel, canCreate, canEdit, canDelete, canModify, now); err != nil {
			return fmt.Errorf("failed inserting permission for table %s: %w", tName, err)
		}
	}

	return tx.Commit()
}
