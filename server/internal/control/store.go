package control

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

// ErrProjectNotFound is returned when a project/database entry is not registered in the control store.
var ErrProjectNotFound = errors.New("project not found in control store")

// ProjectRecord links a logical File4Base project/solution name to its physical
// database, engine, design lock state, and project-level options.
type ProjectRecord struct {
	Database     string                 `json:"database"`
	Name         string                 `json:"name"`
	Engine       string                 `json:"engine"`
	DesignLocked bool                   `json:"design_locked"`
	FileOptions  map[string]interface{} `json:"file_options,omitempty"`
	PageSetup    map[string]interface{} `json:"page_setup,omitempty"`
	UpdatedAt    time.Time              `json:"updated_at"`
}

// UserRecord mirrors an account registered for a project database in the API control store.
type UserRecord struct {
	ID       string `json:"id"`
	Username string `json:"username"`
	Role     string `json:"role"`
	IsActive bool   `json:"is_active"`
}

// TablePermissionRecord stores per-table access and modification permissions for a user in a project.
type TablePermissionRecord struct {
	UserID          string `json:"user_id"`
	TableName       string `json:"table_name"`
	AccessLevel     string `json:"access_level"` // "read_write", "read_only", "none"
	CanCreate       bool   `json:"can_create"`
	CanEdit         bool   `json:"can_edit"`
	CanDelete       bool   `json:"can_delete"`
	CanModifySchema bool   `json:"can_modify_schema"`
}

// LayoutPermissionRecord stores per-layout access permissions for a user in a project.
type LayoutPermissionRecord struct {
	UserID      string `json:"user_id"`
	LayoutID    string `json:"layout_id"`
	LayoutName  string `json:"layout_name,omitempty"`
	AccessLevel string `json:"access_level"` // "read_write", "read_only", "none"
}

// Store is the API's embedded SQLite control store that persists the
// relationship between projects, databases, project options, users, and their
// table and layout permissions.
type Store struct {
	db *sql.DB
}

// NewStore opens or initializes the SQLite control store at dbPath.
// Pass ":memory:" (or "") for an in-memory SQLite database.
func NewStore(dbPath string) (*Store, error) {
	cleanPath := strings.TrimSpace(dbPath)
	if cleanPath == "" {
		cleanPath = ":memory:"
	}
	file, create, err := FilePath(cleanPath)
	if err != nil {
		return nil, err
	}
	if file != "" {
		// The store holds password hashes and grants: it is readable by
		// its owner only, also when it was made before this rule.
		if create {
			if dir := filepath.Dir(file); dir != "" && dir != "." {
				if err := os.MkdirAll(dir, 0o700); err != nil {
					return nil, fmt.Errorf("failed creating control store directory: %w", err)
				}
			}
			f, err := os.OpenFile(file, os.O_RDWR|os.O_CREATE, 0o600)
			if err != nil {
				return nil, fmt.Errorf("failed creating control store: %w", err)
			}
			_ = f.Close()
		}
		// A file a URI opens without creating it (mode=ro, mode=rw) is left
		// for SQLite to find, or not.
		if err := os.Chmod(file, 0o600); err != nil && (create || !errors.Is(err, os.ErrNotExist)) {
			return nil, fmt.Errorf("failed restricting control store permissions: %w", err)
		}
	}

	// Transactions take the write lock when they begin, so that two
	// processes sharing the store wait for each other (busy_timeout) rather
	// than fail when one turns its read into a write (SQLITE_BUSY).
	// PRAGMAs live in the DSN so any reopened connection keeps them (#300).
	dsn := appendControlDSNParams(cleanPath)
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("failed opening sqlite control store: %w", err)
	}
	// SQLite handles concurrent writes best with a single writer connection and WAL/busy_timeout.
	db.SetMaxOpenConns(1)

	s := &Store{db: db}
	if file != "" && !isReadOnlyControlDSN(cleanPath) {
		if _, err := db.ExecContext(context.Background(), `PRAGMA journal_mode = WAL;`); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("failed enabling WAL on control store: %w", err)
		}
	}
	if err := s.initSchema(context.Background()); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

func appendControlDSNParams(dsn string) string {
	sep := "?"
	if strings.Contains(dsn, "?") {
		sep = "&"
	}
	params := []string{"_txlock=immediate", "_pragma=foreign_keys(1)", "_pragma=synchronous(FULL)"}
	if !strings.Contains(strings.ToLower(dsn), "busy_timeout") {
		params = append(params, "_pragma=busy_timeout(5000)")
	}
	return dsn + sep + strings.Join(params, "&")
}

func isReadOnlyControlDSN(dsn string) bool {
	_, query, ok := strings.Cut(dsn, "?")
	if !ok {
		return false
	}
	values, err := url.ParseQuery(query)
	return err == nil && strings.EqualFold(values.Get("mode"), "ro")
}

func (s *Store) initSchema(ctx context.Context) error {
	stmts := []string{
		`PRAGMA busy_timeout = 5000;`,
		`PRAGMA foreign_keys = ON;`,
		`CREATE TABLE IF NOT EXISTS projects (
			database_name TEXT PRIMARY KEY,
			project_name TEXT NOT NULL,
			engine TEXT NOT NULL DEFAULT 'postgres',
			design_locked INTEGER NOT NULL DEFAULT 0,
			file_options_json TEXT NOT NULL DEFAULT '{}',
			page_setup_json TEXT NOT NULL DEFAULT '{}',
			updated_at TEXT NOT NULL
		);`,
		`CREATE TABLE IF NOT EXISTS project_users (
			database_name TEXT NOT NULL,
			user_id TEXT NOT NULL,
			username TEXT NOT NULL,
			role TEXT NOT NULL,
			is_active INTEGER NOT NULL DEFAULT 1,
			updated_at TEXT NOT NULL,
			PRIMARY KEY (database_name, user_id)
		);`,
		`CREATE TABLE IF NOT EXISTS project_table_permissions (
			database_name TEXT NOT NULL,
			user_id TEXT NOT NULL,
			table_name TEXT NOT NULL,
			access_level TEXT NOT NULL DEFAULT 'read_write',
			can_create INTEGER NOT NULL DEFAULT 1,
			can_edit INTEGER NOT NULL DEFAULT 1,
			can_delete INTEGER NOT NULL DEFAULT 1,
			can_modify_schema INTEGER NOT NULL DEFAULT 0,
			updated_at TEXT NOT NULL,
			PRIMARY KEY (database_name, user_id, table_name)
		);`,
		`CREATE TABLE IF NOT EXISTS project_layout_permissions (
			database_name TEXT NOT NULL,
			user_id TEXT NOT NULL,
			layout_id TEXT NOT NULL,
			layout_name TEXT NOT NULL DEFAULT '',
			access_level TEXT NOT NULL DEFAULT 'read_write',
			updated_at TEXT NOT NULL,
			PRIMARY KEY (database_name, user_id, layout_id)
		);`,
		// SMTP profiles of the Send Mail script step (#133): one per
		// database, and the server-wide one under the empty name. The
		// profile names the environment variable of its password and never
		// holds the password itself.
		`CREATE TABLE IF NOT EXISTS mail_profiles (
			database_name TEXT PRIMARY KEY,
			profile_json TEXT NOT NULL,
			updated_by TEXT NOT NULL DEFAULT '',
			updated_at TEXT NOT NULL
		);`,
		// The solutions a server administrator allowed to send through the
		// server-wide SMTP profile. None is by default: anyone may create a
		// solution, and the server's mail account is not theirs.
		`CREATE TABLE IF NOT EXISTS mail_server_profile_grants (
			database_name TEXT PRIMARY KEY,
			granted_by TEXT NOT NULL DEFAULT '',
			granted_at TEXT NOT NULL
		);`,
		// Server accounts: identities kept at server level, unique across the
		// server and compared without case. The name_key is the lowercase
		// name. The password is only a bcrypt hash.
		`CREATE TABLE IF NOT EXISTS server_accounts ` + serverAccountsTable + `;`,
		// The legacy cutover (spec section 5): one row once it happened.
		legacyCutoverTable,
	}
	for _, stmt := range stmts {
		if _, err := s.db.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("failed initializing control store schema: %w", err)
		}
	}
	// Stores written by the unreleased #187/#189/#190 versions are moved to
	// roles and grants in place, then the access tables are made.
	if err := s.migrateLegacyServerAccounts(ctx); err != nil {
		return err
	}
	if err := s.ensureServerAccountColumns(ctx); err != nil {
		return err
	}
	for _, stmt := range serverAccessSchema {
		if _, err := s.db.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("failed initializing control store schema: %w", err)
		}
	}
	return s.initScheduleSchema(ctx)
}

// Close closes the underlying SQLite connection.
func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

// UpsertProject creates or updates a project ↔ database record and its options.
func (s *Store) UpsertProject(ctx context.Context, p ProjectRecord) error {
	if s == nil || s.db == nil {
		return nil
	}
	dbName := strings.TrimSpace(p.Database)
	if dbName == "" {
		return errors.New("database name is required")
	}
	projName := strings.TrimSpace(p.Name)
	if projName == "" {
		projName = dbName
	}
	engine := strings.TrimSpace(p.Engine)
	if engine == "" {
		engine = "postgres"
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	// Preserve existing options if caller passed nil maps on a partial update
	existing, err := getProjectWith(ctx, tx, dbName)
	if err == nil && existing != nil {
		if p.FileOptions == nil {
			p.FileOptions = existing.FileOptions
		}
		if p.PageSetup == nil {
			p.PageSetup = existing.PageSetup
		}
		if strings.TrimSpace(p.Name) == "" {
			projName = existing.Name
		}
	}

	fileOptsBytes, err := json.Marshal(nonNilMap(p.FileOptions))
	if err != nil {
		fileOptsBytes = []byte("{}")
	}
	pageSetupBytes, err := json.Marshal(nonNilMap(p.PageSetup))
	if err != nil {
		pageSetupBytes = []byte("{}")
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	lockedInt := boolToInt(p.DesignLocked)

	_, err = tx.ExecContext(ctx, `
		INSERT INTO projects (database_name, project_name, engine, design_locked, file_options_json, page_setup_json, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(database_name) DO UPDATE SET
			project_name = excluded.project_name,
			engine = excluded.engine,
			design_locked = excluded.design_locked,
			file_options_json = excluded.file_options_json,
			page_setup_json = excluded.page_setup_json,
			updated_at = excluded.updated_at
	`, dbName, projName, engine, lockedInt, string(fileOptsBytes), string(pageSetupBytes), now)
	if err != nil {
		return err
	}
	return tx.Commit()
}

// GetProject fetches a single project record by its physical database name.
func (s *Store) GetProject(ctx context.Context, databaseName string) (*ProjectRecord, error) {
	if s == nil || s.db == nil {
		return nil, ErrProjectNotFound
	}
	return getProjectWith(ctx, s.db, databaseName)
}

type projectQueryRower interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func getProjectWith(ctx context.Context, q projectQueryRower, databaseName string) (*ProjectRecord, error) {
	var rec ProjectRecord
	var lockedInt int
	var fileOptsRaw, pageSetupRaw, updatedRaw string
	err := q.QueryRowContext(ctx, `
		SELECT database_name, project_name, engine, design_locked, file_options_json, page_setup_json, updated_at
		FROM projects
		WHERE database_name = ?
	`, strings.TrimSpace(databaseName)).Scan(
		&rec.Database,
		&rec.Name,
		&rec.Engine,
		&lockedInt,
		&fileOptsRaw,
		&pageSetupRaw,
		&updatedRaw,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrProjectNotFound
	}
	if err != nil {
		return nil, err
	}
	rec.DesignLocked = lockedInt != 0
	rec.FileOptions = parseJSONMap(fileOptsRaw)
	rec.PageSetup = parseJSONMap(pageSetupRaw)
	if t, err := time.Parse(time.RFC3339Nano, updatedRaw); err == nil {
		rec.UpdatedAt = t
	}
	return &rec, nil
}

// ListProjects returns all registered projects ordered by database name.
func (s *Store) ListProjects(ctx context.Context) ([]ProjectRecord, error) {
	if s == nil || s.db == nil {
		return nil, nil
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT database_name, project_name, engine, design_locked, file_options_json, page_setup_json, updated_at
		FROM projects
		ORDER BY database_name ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]ProjectRecord, 0)
	for rows.Next() {
		var rec ProjectRecord
		var lockedInt int
		var fileOptsRaw, pageSetupRaw, updatedRaw string
		if err := rows.Scan(
			&rec.Database,
			&rec.Name,
			&rec.Engine,
			&lockedInt,
			&fileOptsRaw,
			&pageSetupRaw,
			&updatedRaw,
		); err != nil {
			return nil, err
		}
		rec.DesignLocked = lockedInt != 0
		rec.FileOptions = parseJSONMap(fileOptsRaw)
		rec.PageSetup = parseJSONMap(pageSetupRaw)
		if t, err := time.Parse(time.RFC3339Nano, updatedRaw); err == nil {
			rec.UpdatedAt = t
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

// DeleteProject removes a project and all its associated users and permissions from the control store.
func (s *Store) DeleteProject(ctx context.Context, databaseName string) error {
	if s == nil || s.db == nil {
		return nil
	}
	dbName := strings.TrimSpace(databaseName)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if err := removeDatabaseGrants(ctx, tx, dbName); err != nil {
		return err
	}
	for _, q := range []string{
		`DELETE FROM project_table_permissions WHERE database_name = ?`,
		`DELETE FROM project_layout_permissions WHERE database_name = ?`,
		`DELETE FROM project_users WHERE database_name = ?`,
		// The server-wide SMTP profile is stored under the empty name.
		`DELETE FROM mail_profiles WHERE database_name = ? AND database_name <> ''`,
		`DELETE FROM mail_server_profile_grants WHERE database_name = ?`,
		`DELETE FROM projects WHERE database_name = ?`,
	} {
		if _, err := tx.ExecContext(ctx, q, dbName); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// SyncUsers replaces the user directory snapshot for databaseName in the control store.
func (s *Store) SyncUsers(ctx context.Context, databaseName string, users []UserRecord) error {
	if s == nil || s.db == nil {
		return nil
	}
	dbName := strings.TrimSpace(databaseName)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if _, err := tx.ExecContext(ctx, `DELETE FROM project_users WHERE database_name = ?`, dbName); err != nil {
		return err
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	for _, u := range users {
		if strings.TrimSpace(u.ID) == "" {
			continue
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO project_users (database_name, user_id, username, role, is_active, updated_at)
			VALUES (?, ?, ?, ?, ?, ?)
		`, dbName, u.ID, u.Username, u.Role, boolToInt(u.IsActive), now); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ListUsers returns all users synced for a database in the control store.
func (s *Store) ListUsers(ctx context.Context, databaseName string) ([]UserRecord, error) {
	if s == nil || s.db == nil {
		return nil, nil
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT user_id, username, role, is_active
		FROM project_users
		WHERE database_name = ?
		ORDER BY username ASC
	`, strings.TrimSpace(databaseName))
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]UserRecord, 0)
	for rows.Next() {
		var u UserRecord
		var activeInt int
		if err := rows.Scan(&u.ID, &u.Username, &u.Role, &activeInt); err != nil {
			return nil, err
		}
		u.IsActive = activeInt != 0
		out = append(out, u)
	}
	return out, rows.Err()
}

// SetTablePermissions replaces the table permissions of userID in databaseName.
func (s *Store) SetTablePermissions(ctx context.Context, databaseName, userID string, perms []TablePermissionRecord) error {
	if s == nil || s.db == nil {
		return nil
	}
	dbName := strings.TrimSpace(databaseName)
	uid := strings.TrimSpace(userID)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if _, err := tx.ExecContext(ctx, `
		DELETE FROM project_table_permissions WHERE database_name = ? AND user_id = ?
	`, dbName, uid); err != nil {
		return err
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	seen := make(map[string]struct{}, len(perms))
	for _, p := range perms {
		tName := strings.TrimSpace(p.TableName)
		if tName == "" {
			continue
		}
		if _, dup := seen[tName]; dup {
			continue
		}
		seen[tName] = struct{}{}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO project_table_permissions (
				database_name, user_id, table_name, access_level,
				can_create, can_edit, can_delete, can_modify_schema, updated_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		`, dbName, uid, tName, p.AccessLevel,
			boolToInt(p.CanCreate), boolToInt(p.CanEdit), boolToInt(p.CanDelete), boolToInt(p.CanModifySchema), now); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// GetTablePermissions returns the table permissions stored for userID in databaseName.
func (s *Store) GetTablePermissions(ctx context.Context, databaseName, userID string) ([]TablePermissionRecord, error) {
	if s == nil || s.db == nil {
		return nil, nil
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT user_id, table_name, access_level, can_create, can_edit, can_delete, can_modify_schema
		FROM project_table_permissions
		WHERE database_name = ? AND user_id = ?
		ORDER BY table_name ASC
	`, strings.TrimSpace(databaseName), strings.TrimSpace(userID))
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]TablePermissionRecord, 0)
	for rows.Next() {
		var p TablePermissionRecord
		var cCreate, cEdit, cDelete, cModify int
		if err := rows.Scan(&p.UserID, &p.TableName, &p.AccessLevel, &cCreate, &cEdit, &cDelete, &cModify); err != nil {
			return nil, err
		}
		p.CanCreate = cCreate != 0
		p.CanEdit = cEdit != 0
		p.CanDelete = cDelete != 0
		p.CanModifySchema = cModify != 0
		out = append(out, p)
	}
	return out, rows.Err()
}

// SetLayoutPermissions replaces the layout permissions of userID in databaseName.
func (s *Store) SetLayoutPermissions(ctx context.Context, databaseName, userID string, perms []LayoutPermissionRecord) error {
	if s == nil || s.db == nil {
		return nil
	}
	dbName := strings.TrimSpace(databaseName)
	uid := strings.TrimSpace(userID)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if _, err := tx.ExecContext(ctx, `
		DELETE FROM project_layout_permissions WHERE database_name = ? AND user_id = ?
	`, dbName, uid); err != nil {
		return err
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	seen := make(map[string]struct{}, len(perms))
	for _, p := range perms {
		lid := strings.TrimSpace(p.LayoutID)
		if lid == "" {
			continue
		}
		if _, dup := seen[lid]; dup {
			continue
		}
		seen[lid] = struct{}{}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO project_layout_permissions (
				database_name, user_id, layout_id, layout_name, access_level, updated_at
			) VALUES (?, ?, ?, ?, ?, ?)
		`, dbName, uid, lid, p.LayoutName, p.AccessLevel, now); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// GetLayoutPermissions returns the layout permissions stored for userID in databaseName.
func (s *Store) GetLayoutPermissions(ctx context.Context, databaseName, userID string) ([]LayoutPermissionRecord, error) {
	if s == nil || s.db == nil {
		return nil, nil
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT user_id, layout_id, layout_name, access_level
		FROM project_layout_permissions
		WHERE database_name = ? AND user_id = ?
		ORDER BY layout_id ASC
	`, strings.TrimSpace(databaseName), strings.TrimSpace(userID))
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]LayoutPermissionRecord, 0)
	for rows.Next() {
		var p LayoutPermissionRecord
		if err := rows.Scan(&p.UserID, &p.LayoutID, &p.LayoutName, &p.AccessLevel); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func nonNilMap(m map[string]interface{}) map[string]interface{} {
	if m == nil {
		return map[string]interface{}{}
	}
	return m
}

func parseJSONMap(raw string) map[string]interface{} {
	out := make(map[string]interface{})
	if strings.TrimSpace(raw) == "" {
		return out
	}
	_ = json.Unmarshal([]byte(raw), &out)
	if out == nil {
		return make(map[string]interface{})
	}
	return out
}

// ErrMailProfileNotFound is returned when no SMTP profile is stored for a
// database (or server-wide).
var ErrMailProfileNotFound = errors.New("no SMTP profile")

// MailProfileRecord is a stored SMTP profile. Database is empty for the
// server-wide profile. Profile is the profile's JSON, which holds no secret.
type MailProfileRecord struct {
	Database  string          `json:"database"`
	Profile   json.RawMessage `json:"profile"`
	UpdatedBy string          `json:"updated_by"`
	UpdatedAt time.Time       `json:"updated_at"`
}

// PutMailProfile stores the SMTP profile of a database ("" for the
// server-wide one), replacing any.
func (s *Store) PutMailProfile(ctx context.Context, rec MailProfileRecord) error {
	if s == nil || s.db == nil {
		return errors.New("no control store")
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO mail_profiles (database_name, profile_json, updated_by, updated_at)
		VALUES (?, ?, ?, ?)
		ON CONFLICT(database_name) DO UPDATE SET
			profile_json = excluded.profile_json,
			updated_by = excluded.updated_by,
			updated_at = excluded.updated_at
	`, strings.TrimSpace(rec.Database), string(rec.Profile), rec.UpdatedBy, time.Now().UTC().Format(time.RFC3339Nano))
	return err
}

// GetMailProfile fetches the SMTP profile of a database ("" for the
// server-wide one).
func (s *Store) GetMailProfile(ctx context.Context, databaseName string) (*MailProfileRecord, error) {
	if s == nil || s.db == nil {
		return nil, ErrMailProfileNotFound
	}
	var rec MailProfileRecord
	var raw, updated string
	err := s.db.QueryRowContext(ctx, `
		SELECT database_name, profile_json, updated_by, updated_at FROM mail_profiles WHERE database_name = ?
	`, strings.TrimSpace(databaseName)).Scan(&rec.Database, &raw, &rec.UpdatedBy, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrMailProfileNotFound
	}
	if err != nil {
		return nil, err
	}
	rec.Profile = json.RawMessage(raw)
	if t, err := time.Parse(time.RFC3339Nano, updated); err == nil {
		rec.UpdatedAt = t
	}
	return &rec, nil
}

// ListMailProfiles returns every stored SMTP profile, the server-wide one
// first.
func (s *Store) ListMailProfiles(ctx context.Context) ([]MailProfileRecord, error) {
	if s == nil || s.db == nil {
		return nil, nil
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT database_name, profile_json, updated_by, updated_at FROM mail_profiles ORDER BY database_name ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []MailProfileRecord
	for rows.Next() {
		var rec MailProfileRecord
		var raw, updated string
		if err := rows.Scan(&rec.Database, &raw, &rec.UpdatedBy, &updated); err != nil {
			return nil, err
		}
		rec.Profile = json.RawMessage(raw)
		if t, err := time.Parse(time.RFC3339Nano, updated); err == nil {
			rec.UpdatedAt = t
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

// DeleteMailProfile removes the SMTP profile of a database ("" for the
// server-wide one). Removing one that is not there is not an error.
func (s *Store) DeleteMailProfile(ctx context.Context, databaseName string) error {
	if s == nil || s.db == nil {
		return nil
	}
	_, err := s.db.ExecContext(ctx, `DELETE FROM mail_profiles WHERE database_name = ?`, strings.TrimSpace(databaseName))
	return err
}

// SetServerMailGrant allows (or stops) a database sending through the
// server-wide SMTP profile.
func (s *Store) SetServerMailGrant(ctx context.Context, databaseName, by string, allowed bool) error {
	if s == nil || s.db == nil {
		return errors.New("control store is not available")
	}
	name := strings.TrimSpace(databaseName)
	if name == "" {
		return errors.New("a database name is required")
	}
	if !allowed {
		_, err := s.db.ExecContext(ctx, `DELETE FROM mail_server_profile_grants WHERE database_name = ?`, name)
		return err
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO mail_server_profile_grants (database_name, granted_by, granted_at)
		VALUES (?, ?, ?)
		ON CONFLICT(database_name) DO UPDATE SET granted_by = excluded.granted_by, granted_at = excluded.granted_at
	`, name, by, time.Now().UTC().Format(time.RFC3339))
	return err
}

// ServerMailGranted tells whether a database may send through the
// server-wide SMTP profile.
func (s *Store) ServerMailGranted(ctx context.Context, databaseName string) (bool, error) {
	if s == nil || s.db == nil {
		return false, nil
	}
	var n int
	err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM mail_server_profile_grants WHERE database_name = ?`, strings.TrimSpace(databaseName)).Scan(&n)
	return n > 0, err
}

// ListServerMailGrants returns the databases allowed to send through the
// server-wide SMTP profile, by name.
func (s *Store) ListServerMailGrants(ctx context.Context) ([]string, error) {
	if s == nil || s.db == nil {
		return nil, nil
	}
	rows, err := s.db.QueryContext(ctx, `SELECT database_name FROM mail_server_profile_grants ORDER BY database_name ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		out = append(out, name)
	}
	return out, rows.Err()
}

// The options a control store path may have.
var (
	controlOptions = map[string]struct{}{"mode": {}, "cache": {}, "_pragma": {}}
	controlModes   = map[string]struct{}{"": {}, "ro": {}, "rw": {}, "rwc": {}, "memory": {}}
)

// FilePath returns the file a control store path names, as SQLite opens
// it: a path, whose options after "?" do not change the file, or a "file:"
// URI. It returns "" for a store held in memory (":memory:", or a URI with
// mode=memory), and create false for a URI that opens the file without
// creating it (mode=ro or mode=rw). A URI naming another host than this one
// is an error.
func FilePath(dsn string) (path string, create bool, err error) {
	dsn = strings.TrimSpace(dsn)
	file, query, _ := strings.Cut(dsn, "?")
	if strings.HasPrefix(file, "file:") && strings.Contains(dsn, "#") {
		// SQLite and the driver do not read a fragment the same way.
		return "", false, fmt.Errorf("CONTROL_DB_PATH %q: a URI fragment is not supported for the control store", dsn)
	}
	values, err := url.ParseQuery(query)
	if err != nil {
		return "", false, fmt.Errorf("CONTROL_DB_PATH %q: %w", dsn, err)
	}
	// Other options can keep the store elsewhere than the file named (vfs),
	// or let two servers write it at once (nolock, immutable, _txlock).
	for key, given := range values {
		if _, ok := controlOptions[key]; !ok {
			return "", false, fmt.Errorf("CONTROL_DB_PATH %q: option %q is not supported for the control store", dsn, key)
		}
		if len(given) > 1 && key != "_pragma" {
			return "", false, fmt.Errorf("CONTROL_DB_PATH %q: option %q is given twice", dsn, key)
		}
	}
	mode := values.Get("mode")
	if _, ok := controlModes[mode]; !ok {
		return "", false, fmt.Errorf("CONTROL_DB_PATH %q: mode %q is not supported for the control store", dsn, mode)
	}
	rest, isURI := strings.CutPrefix(file, "file:")
	if !isURI {
		if file == "" || file == ":memory:" {
			return "", false, nil
		}
		return file, true, nil
	}
	if after, ok := strings.CutPrefix(rest, "//"); ok {
		host, p, _ := strings.Cut(after, "/")
		if host != "" && !strings.EqualFold(host, "localhost") {
			return "", false, fmt.Errorf("CONTROL_DB_PATH %q names a file on another host", dsn)
		}
		rest = "/" + p
	}
	if rest, err = url.PathUnescape(rest); err != nil {
		return "", false, fmt.Errorf("CONTROL_DB_PATH %q: %w", dsn, err)
	}
	if rest == "" || rest == ":memory:" || mode == "memory" {
		return "", false, nil
	}
	return rest, mode != "ro" && mode != "rw", nil
}
