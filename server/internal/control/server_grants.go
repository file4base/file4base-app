package control

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/file4base/file4base-app/server/internal/dbal"
)

// Grants give one principal access to one database, or to all of them ("*"),
// docs/specs/server_access_model.md 2.3 and 2.4. Phase A enforces account
// principals, the level, paths.client, export, import and design; the other
// fields are reserved and a write that sets one answers ReservedError.

// AllDatabases is the database of the default grant: every database,
// including those created later.
const AllDatabases = "*"

// Access levels of a grant (spec 2.3).
const (
	LevelNone      = "none"
	LevelReadOnly  = "read_only"
	LevelReadWrite = "read_write"
	LevelFull      = "full"
)

// Levels lists the levels from the narrowest to the widest.
func Levels() []string { return []string{LevelNone, LevelReadOnly, LevelReadWrite, LevelFull} }

// LevelRank orders levels; an unknown level ranks as none.
func LevelRank(level string) int {
	switch level {
	case LevelReadOnly:
		return 1
	case LevelReadWrite:
		return 2
	case LevelFull:
		return 3
	}
	return 0
}

// Principal types. Groups are reserved until directory authentication.
const (
	PrincipalAccount = "account"
	PrincipalGroup   = "group"
)

// Path values of the reserved access paths.
const (
	PathOff = "off"
	PathRO  = "ro"
	PathRW  = "rw"
)

// ErrInvalidGrant is returned, wrapped with the field and reason, for a grant
// that is not valid (422).
var ErrInvalidGrant = errors.New("invalid grant")

// ErrGrantNotFound is returned when deleting a grant that does not exist.
var ErrGrantNotFound = errors.New("grant not found")

// InvalidGrantError names the field of an invalid grant.
type InvalidGrantError struct {
	Field  string
	Reason string
}

func (e *InvalidGrantError) Error() string {
	return fmt.Sprintf("invalid grant: %s: %s", e.Field, e.Reason)
}

// Unwrap lets errors.Is match ErrInvalidGrant.
func (e *InvalidGrantError) Unwrap() error { return ErrInvalidGrant }

func invalidGrant(field, reason string) error {
	return &InvalidGrantError{Field: field, Reason: reason}
}

// Principal is who a grant is for.
type Principal struct {
	Type string `json:"type"`
	ID   string `json:"id"`
}

// GrantPaths are the access paths of a grant.
type GrantPaths struct {
	// Client is the File4Base desktop and web client (/api/v1).
	Client bool `json:"client"`
	// DataAPI is reserved: only "off" is accepted (#208 P1).
	DataAPI string `json:"data_api"`
	// OData is reserved: only "off" is accepted (#208 P13).
	OData string `json:"odata"`
}

// Grant is one principal's access to one database or to "*".
type Grant struct {
	Principal Principal  `json:"principal"`
	Database  string     `json:"database"`
	Level     string     `json:"level"`
	Paths     GrantPaths `json:"paths"`
	Export    bool       `json:"export"`
	Import    bool       `json:"import"`
	// RunScripts is reserved: only false is accepted (#208 P10).
	RunScripts bool `json:"run_scripts"`
	Design     bool `json:"design"`
	// Tables and Layouts are reserved overrides (phase B): only empty is
	// accepted, and reads never carry them.
	Tables  map[string]json.RawMessage `json:"tables,omitempty"`
	Layouts map[string]json.RawMessage `json:"layouts,omitempty"`
	// Inherited marks, on read endpoints, a "*" grant that applies to a
	// database with no grant of its own.
	Inherited bool `json:"inherited,omitempty"`
}

// normalizeGrant validates a grant and fills its defaults. A reserved field
// at its default value is accepted, so a client can send back what it read.
func normalizeGrant(g *Grant) error {
	g.Database = strings.TrimSpace(g.Database)
	if g.Database == "" {
		return invalidGrant("database", "a database name or * is required")
	}
	if g.Level == "" {
		g.Level = LevelNone
	}
	switch g.Level {
	case LevelNone, LevelReadOnly, LevelReadWrite, LevelFull:
	default:
		return invalidGrant("level", "must be none, read_only, read_write or full")
	}
	if g.Paths.DataAPI == "" {
		g.Paths.DataAPI = PathOff
	}
	if g.Paths.OData == "" {
		g.Paths.OData = PathOff
	}
	switch g.Paths.DataAPI {
	case PathOff, PathRO, PathRW:
	default:
		return invalidGrant("paths.data_api", "must be off, ro or rw")
	}
	switch g.Paths.OData {
	case PathOff, PathRO:
	default:
		return invalidGrant("paths.odata", "must be off or ro")
	}
	if g.Design && g.Level != LevelReadWrite && g.Level != LevelFull {
		return invalidGrant("design", "design needs the read_write or full level")
	}
	if g.Database == AllDatabases && (len(g.Tables) > 0 || len(g.Layouts) > 0) {
		return invalidGrant("tables", "overrides apply only to a grant for a named database")
	}
	var reserved []string
	if g.Paths.DataAPI != PathOff {
		reserved = append(reserved, "paths.data_api")
	}
	if g.Paths.OData != PathOff {
		reserved = append(reserved, "paths.odata")
	}
	if g.RunScripts {
		reserved = append(reserved, "run_scripts")
	}
	if len(g.Tables) > 0 {
		reserved = append(reserved, "tables")
	}
	if len(g.Layouts) > 0 {
		reserved = append(reserved, "layouts")
	}
	if len(reserved) > 0 {
		return &ReservedError{Fields: reserved}
	}
	if g.Level == LevelFull {
		// full implies design, export and import (spec 2.3).
		g.Design, g.Export, g.Import = true, true, true
	}
	g.Tables, g.Layouts, g.Inherited = nil, nil, false
	return nil
}

// Access is what one principal may do in one database: the grant that
// applies, resolved (spec 2.4).
type Access struct {
	Level      string     `json:"level"`
	Paths      GrantPaths `json:"paths"`
	Export     bool       `json:"export"`
	Import     bool       `json:"import"`
	RunScripts bool       `json:"run_scripts"`
	Design     bool       `json:"design"`
	// Source is the database of the grant that produced the access: the
	// database itself, "*", or empty when no grant applies.
	Source string `json:"source"`
}

// noAccess is the access of a principal with no grant that applies.
func noAccess() Access {
	return Access{Level: LevelNone, Paths: GrantPaths{DataAPI: PathOff, OData: PathOff}}
}

// Resolve gives the access of a principal in a database from its grant for
// that database and its "*" grant, either of which may be nil. The named
// grant replaces "*" as a whole: no field is merged (spec 2.4, rule 1).
func Resolve(named, all *Grant) Access {
	g := named
	if g == nil {
		g = all
	}
	if g == nil || LevelRank(g.Level) == 0 {
		a := noAccess()
		if g != nil {
			a.Source = g.Database
		}
		return a
	}
	a := Access{
		Level: g.Level, Paths: GrantPaths{Client: g.Paths.Client, DataAPI: PathOff, OData: PathOff},
		Export: g.Export, Import: g.Import, Design: g.Design, Source: g.Database,
	}
	if a.Level == LevelFull {
		a.Design, a.Export, a.Import = true, true, true
	}
	if a.Design && a.Level == LevelReadOnly {
		// Never stored (normalizeGrant), and never honoured either.
		a.Design = false
	}
	return a
}

// grantColumns are the stored columns of a grant, in scan order.
const grantColumns = `principal_type, principal_id, database_name, level, path_client, can_export, can_import, design`

func scanGrants(ctx context.Context, q queryer, where string, args ...any) ([]Grant, error) {
	rows, err := q.queryRows(ctx, `SELECT `+grantColumns+` FROM server_grants `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Grant
	for rows.Next() {
		var g Grant
		var client, export, imp, design int
		if err := rows.Scan(&g.Principal.Type, &g.Principal.ID, &g.Database, &g.Level, &client, &export, &imp, &design); err != nil {
			return nil, err
		}
		g.Paths = GrantPaths{Client: client != 0, DataAPI: PathOff, OData: PathOff}
		g.Export, g.Import, g.Design = export != 0, imp != 0, design != 0
		out = append(out, g)
	}
	return out, rows.Err()
}

// ListAccountGrants returns an account's own grants, "*" first, then by database.
func (s *Store) ListAccountGrants(ctx context.Context, accountID string) ([]Grant, error) {
	if _, err := s.GetServerAccount(ctx, accountID); err != nil {
		return nil, err
	}
	return scanGrants(ctx, s, `WHERE principal_type = ? AND principal_id = ?
		ORDER BY CASE WHEN database_name = '*' THEN 0 ELSE 1 END, database_name`, PrincipalAccount, accountID)
}

// ListAllAccountGrants returns every account grant, for the overview and the
// "who can reach" reads: a few accounts by a few dozen databases.
func (s *Store) ListAllAccountGrants(ctx context.Context) ([]Grant, error) {
	if s == nil || s.db == nil {
		return nil, errors.New("no control store")
	}
	return scanGrants(ctx, s, `WHERE principal_type = ? ORDER BY principal_id, CASE WHEN database_name = '*' THEN 0 ELSE 1 END, database_name`, PrincipalAccount)
}

// accountGrantsFor reads the grant of an account for database and its "*" grant.
func accountGrantsFor(ctx context.Context, q queryer, accountID, database string) (named, all *Grant, err error) {
	grants, err := scanGrants(ctx, q, `WHERE principal_type = ? AND principal_id = ? AND database_name IN (?, '*')`,
		PrincipalAccount, accountID, database)
	if err != nil {
		return nil, nil, err
	}
	for i := range grants {
		if grants[i].Database == AllDatabases {
			all = &grants[i]
		} else if grants[i].Database == database {
			named = &grants[i]
		}
	}
	return named, all, nil
}

// EffectiveAccess resolves the access of an account in a database and
// returns the grant rows that produced it.
func (s *Store) EffectiveAccess(ctx context.Context, accountID, database string) (Access, []Grant, error) {
	if _, err := s.GetServerAccount(ctx, accountID); err != nil {
		return Access{}, nil, err
	}
	named, all, err := accountGrantsFor(ctx, s, accountID, strings.TrimSpace(database))
	if err != nil {
		return Access{}, nil, err
	}
	access := Resolve(named, all)
	var sources []Grant
	switch {
	case named != nil:
		sources = []Grant{*named}
	case all != nil:
		g := *all
		g.Inherited = true
		sources = []Grant{g}
	}
	return access, sources, nil
}

// GrantChange is one change of a batch: the grant to store for the
// principal and database, or nil to delete it. Revision, when not
// AnyRevision, is the principal's revision the caller read.
type GrantChange struct {
	Principal Principal
	Database  string
	Grant     *Grant
	Revision  int64
}

// GrantChangeError says which change of a batch failed.
type GrantChangeError struct {
	Index int
	Err   error
}

func (e *GrantChangeError) Error() string { return fmt.Sprintf("change %d: %v", e.Index, e.Err) }

// Unwrap gives the cause, so errors.Is and errors.As see it.
func (e *GrantChangeError) Unwrap() error { return e.Err }

// ApplyGrantChanges stores a batch of grant changes in one transaction: all of
// them or none. Each account changed gets one revision increment, which
// signs it out everywhere (spec 2.5). Deleting a grant that does not exist is
// a no-op here.
func (s *Store) ApplyGrantChanges(ctx context.Context, changes []GrantChange) error {
	return s.inTx(ctx, func(tx *controlTx) error {
		return applyGrantChanges(ctx, tx, changes, false)
	})
}

// PutAccountGrant stores one grant of an account.
func (s *Store) PutAccountGrant(ctx context.Context, accountID string, ifRevision int64, g Grant) error {
	return s.inTx(ctx, func(tx *controlTx) error {
		return unwrapSingle(applyGrantChanges(ctx, tx, []GrantChange{{
			Principal: Principal{Type: PrincipalAccount, ID: accountID}, Database: g.Database, Grant: &g, Revision: ifRevision,
		}}, false))
	})
}

// DeleteAccountGrant deletes one grant of an account. Deleting a named grant
// falls back to "*". A missing grant answers ErrGrantNotFound.
func (s *Store) DeleteAccountGrant(ctx context.Context, accountID string, ifRevision int64, database string) error {
	return s.inTx(ctx, func(tx *controlTx) error {
		return unwrapSingle(applyGrantChanges(ctx, tx, []GrantChange{{
			Principal: Principal{Type: PrincipalAccount, ID: accountID}, Database: database, Revision: ifRevision,
		}}, true))
	})
}

func unwrapSingle(err error) error {
	var ce *GrantChangeError
	if errors.As(err, &ce) {
		return ce.Err
	}
	return err
}

// ReplaceAccountGrants replaces an account's whole grant set atomically (the
// account page's Save).
func (s *Store) ReplaceAccountGrants(ctx context.Context, accountID string, ifRevision int64, grants []Grant) error {
	return s.inTx(ctx, func(tx *controlTx) error {
		if _, err := lockedServerAccount(ctx, tx, accountID, ifRevision); err != nil {
			return err
		}
		seen := map[string]bool{}
		for i := range grants {
			g := &grants[i]
			if err := checkGrantPrincipal(g.Principal, accountID); err != nil {
				return &GrantChangeError{Index: i, Err: err}
			}
			if err := normalizeGrant(g); err != nil {
				return &GrantChangeError{Index: i, Err: err}
			}
			if seen[g.Database] {
				return &GrantChangeError{Index: i, Err: invalidGrant("database", "the database is listed twice")}
			}
			seen[g.Database] = true
			if err := checkGrantDatabase(ctx, tx, g.Database); err != nil {
				return &GrantChangeError{Index: i, Err: err}
			}
		}
		if _, err := tx.exec(ctx, `DELETE FROM server_grants WHERE principal_type = ? AND principal_id = ?`,
			PrincipalAccount, accountID); err != nil {
			return err
		}
		for i := range grants {
			grants[i].Principal = Principal{Type: PrincipalAccount, ID: accountID}
			if err := writeGrant(ctx, tx, grants[i]); err != nil {
				return err
			}
		}
		return bumpServerAccountRevision(ctx, tx, accountID)
	})
}

// checkGrantPrincipal refuses a principal in a grant body that is not the
// account of the path. An empty principal is that account.
func checkGrantPrincipal(p Principal, accountID string) error {
	if p.Type == "" && p.ID == "" {
		return nil
	}
	if p.Type == PrincipalGroup {
		return &ReservedError{Fields: []string{"principal.type"}}
	}
	if p.Type != PrincipalAccount || (p.ID != "" && p.ID != accountID) {
		return invalidGrant("principal", "must be this account")
	}
	return nil
}

func applyGrantChanges(ctx context.Context, tx *controlTx, changes []GrantChange, missingIsError bool) error {
	type key struct{ principal, database string }
	seen := map[key]bool{}
	checked := map[string]*ServerAccount{}
	var order []string
	for i := range changes {
		ch := &changes[i]
		fail := func(err error) error { return &GrantChangeError{Index: i, Err: err} }
		switch ch.Principal.Type {
		case PrincipalAccount:
		case PrincipalGroup:
			return fail(&ReservedError{Fields: []string{"principal.type"}})
		default:
			return fail(invalidGrant("principal.type", "must be account"))
		}
		ch.Database = strings.TrimSpace(ch.Database)
		if ch.Database == "" {
			return fail(invalidGrant("database", "a database name or * is required"))
		}
		k := key{ch.Principal.ID, ch.Database}
		if seen[k] {
			return fail(invalidGrant("database", "the same grant is changed twice"))
		}
		seen[k] = true
		if _, ok := checked[ch.Principal.ID]; !ok {
			acc, err := lockedServerAccount(ctx, tx, ch.Principal.ID, ch.Revision)
			if err != nil {
				return fail(err)
			}
			checked[ch.Principal.ID] = acc
			order = append(order, ch.Principal.ID)
		} else if ch.Revision != AnyRevision && ch.Revision != checked[ch.Principal.ID].Revision {
			return fail(ErrRevisionMismatch)
		}
		if ch.Grant == nil {
			res, err := tx.exec(ctx,
				`DELETE FROM server_grants WHERE principal_type = ? AND principal_id = ? AND database_name = ?`,
				ch.Principal.Type, ch.Principal.ID, ch.Database)
			if err != nil {
				return err
			}
			if n, _ := res.RowsAffected(); n == 0 && missingIsError {
				return fail(ErrGrantNotFound)
			}
			continue
		}
		g := *ch.Grant
		if err := checkGrantPrincipal(g.Principal, ch.Principal.ID); err != nil {
			return fail(err)
		}
		if g.Database != "" && strings.TrimSpace(g.Database) != ch.Database {
			return fail(invalidGrant("database", "the grant names another database than the change"))
		}
		g.Database = ch.Database
		if err := normalizeGrant(&g); err != nil {
			return fail(err)
		}
		if err := checkGrantDatabase(ctx, tx, g.Database); err != nil {
			return fail(err)
		}
		g.Principal = ch.Principal
		if err := writeGrant(ctx, tx, g); err != nil {
			return err
		}
	}
	for _, id := range order {
		if err := bumpServerAccountRevision(ctx, tx, id); err != nil {
			return err
		}
	}
	return nil
}

// checkGrantDatabase refuses a named grant for a database that is not
// registered: a grant must name a database that exists when it is written.
func checkGrantDatabase(ctx context.Context, q queryer, database string) error {
	if database == AllDatabases {
		return nil
	}
	var n int
	if err := q.queryRow(ctx, `SELECT COUNT(1) FROM projects WHERE database_name = ?`, database).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		return invalidGrant("database", fmt.Sprintf("no database is named %q", database))
	}
	return nil
}

func writeGrant(ctx context.Context, tx *controlTx, g Grant) error {
	q := `
		INSERT INTO server_grants (` + grantColumns + `, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (principal_type, principal_id, database_name) DO UPDATE SET
			level = excluded.level, path_client = excluded.path_client, can_export = excluded.can_export,
			can_import = excluded.can_import, design = excluded.design, updated_at = excluded.updated_at`
	if tx.store.engine == dbal.EngineMariaDB {
		q = `
		INSERT INTO server_grants (` + grantColumns + `, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON DUPLICATE KEY UPDATE
			level = VALUES(level), path_client = VALUES(path_client), can_export = VALUES(can_export),
			can_import = VALUES(can_import), design = VALUES(design), updated_at = VALUES(updated_at)`
	}
	_, err := tx.exec(ctx, q,
		g.Principal.Type, g.Principal.ID, g.Database, g.Level, boolToInt(g.Paths.Client),
		boolToInt(g.Export), boolToInt(g.Import), boolToInt(g.Design), serverAccountNowText())
	return err
}

// ServerAccountReaches reports whether a server account of this name, active
// or not, reaches database: its effective level there is not none. The
// sign-in takes the server-account path only then; anywhere else the name is
// a database account name like any other (spec 3.1). The database name is
// compared exactly, as the rest of the server compares it. A failed read is
// an error, never false.
func (s *Store) ServerAccountReaches(ctx context.Context, name, database string) (bool, error) {
	if s == nil || s.db == nil {
		return false, errors.New("no control store")
	}
	_, key, err := normalizeServerAccountName(name)
	if err != nil {
		return false, nil
	}
	var id string
	err = s.queryRow(ctx, `SELECT id FROM server_accounts WHERE name_key = ?`, key).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	named, all, err := accountGrantsFor(ctx, s, id, database)
	if err != nil {
		return false, err
	}
	return LevelRank(Resolve(named, all).Level) > 0, nil
}

// SessionAccess is what a server-account session may do now: its stamp,
// the resolved grant of its database and whether the account administers
// the server.
type SessionAccess struct {
	Stamp            string
	Access           Access
	AdministerServer bool
}

// ServerAccountSession returns the state of the account with this id as
// stored now, for a session in database. It fails with
// ErrServerAccountNotFound when the account is gone or disabled, or when its
// grant there no longer opens a client session (level none or no client
// path), so such a session stops working on its next request.
func (s *Store) ServerAccountSession(ctx context.Context, accountID, database string) (SessionAccess, error) {
	if s == nil || s.db == nil {
		return SessionAccess{}, errors.New("no control store")
	}
	if accountID == "" {
		return SessionAccess{}, ErrServerAccountNotFound
	}
	var active int
	var revision int64
	err := s.queryRow(ctx,
		`SELECT is_active, revision FROM server_accounts WHERE id = ?`, accountID).Scan(&active, &revision)
	if errors.Is(err, sql.ErrNoRows) {
		return SessionAccess{}, ErrServerAccountNotFound
	}
	if err != nil {
		return SessionAccess{}, err
	}
	if active == 0 {
		return SessionAccess{}, ErrServerAccountNotFound
	}
	named, all, err := accountGrantsFor(ctx, s, accountID, database)
	if err != nil {
		return SessionAccess{}, err
	}
	access := Resolve(named, all)
	if LevelRank(access.Level) == 0 || !access.Paths.Client {
		return SessionAccess{}, ErrServerAccountNotFound
	}
	var admin int
	if err := s.queryRow(ctx,
		`SELECT COUNT(1) FROM server_account_roles WHERE account_id = ? AND role = ?`,
		accountID, RoleAdministerServer).Scan(&admin); err != nil {
		return SessionAccess{}, err
	}
	return SessionAccess{Stamp: serverAccountStamp(accountID, revision), Access: access, AdministerServer: admin > 0}, nil
}

// removeDatabaseGrants deletes the named grants of a database and raises the
// revision of each principal that held one, which ends their sessions there
// (spec 2.6). "*" grants are kept: they cover databases created later.
func removeDatabaseGrants(ctx context.Context, tx *controlTx, dbName string) error {
	for _, q := range []string{
		`UPDATE server_accounts SET revision = revision + 1
			WHERE id IN (SELECT principal_id FROM server_grants WHERE principal_type = 'account' AND database_name = ?)`,
		`DELETE FROM server_grants WHERE database_name = ? AND database_name <> '*'`,
	} {
		if _, err := tx.exec(ctx, q, dbName); err != nil {
			return err
		}
	}
	return nil
}

// RemoveDatabaseGrants deletes the grants naming a database. It runs before
// the database is dropped, so that a failure stops the drop rather than
// leave grants behind: a database created later under the name is not the
// old grants' (#190, 3).
func (s *Store) RemoveDatabaseGrants(ctx context.Context, databaseName string) error {
	if s == nil || s.db == nil {
		return nil
	}
	name := strings.TrimSpace(databaseName)
	if name == AllDatabases {
		return nil
	}
	return s.inTx(ctx, func(tx *controlTx) error { return removeDatabaseGrants(ctx, tx, name) })
}
