package schema

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/file4base/file4base-app/server/internal/dbal"
	"github.com/google/uuid"
)

// Privilege sets (docs/specs/privilege_sets.md, phase P1 part A): the tables
// of the sets and their overrides, the account column that points at a set,
// the built-in sets, and the upgrade of existing accounts (5.1).
//
// Nothing decides access from a set yet. The resolution still reads
// sys_user_permissions and sys_table_permissions, so no answer changes. A set
// is written beside those rows; a row changed later is not copied into the set
// until phase B reads sets.
//
// Two names differ from the spec. The table override's view, edit and delete
// columns are view_access, edit_access and delete_access, because delete is a
// keyword on PostgreSQL. And the spec's records_default cannot say "no delete",
// so the built-in [Data Entry Only] grants delete; question 9.1 of the spec
// is open for it.
const (
	privilegeSetFullAccess     = "[Full Access]"
	privilegeSetDataEntryOnly  = "[Data Entry Only]"
	privilegeSetReadOnlyAccess = "[Read-Only Access]"
	privilegeSetAdministrators = "Administrators"
	privilegeSetOwners         = "Owners"
	privilegeSetUsers          = "Users"
)

// privilegeSetDDL creates the sets, their overrides, and the account column
// that points at a set. An account of a server mirror (see
// ServerAccountIDPrefix) has no set: the column is NULL for it.
func privilegeSetDDL(ts string, engine dbal.EngineType) []string {
	userSetColumn := `ALTER TABLE sys_users ADD COLUMN IF NOT EXISTS privilege_set_id VARCHAR(36)
		CONSTRAINT fk_sys_users_privilege_set REFERENCES sys_privilege_sets(id) ON DELETE RESTRICT;`
	if engine == dbal.EngineMariaDB {
		userSetColumn = `ALTER TABLE sys_users ADD COLUMN IF NOT EXISTS privilege_set_id VARCHAR(36),
		ADD CONSTRAINT fk_sys_users_privilege_set FOREIGN KEY IF NOT EXISTS (privilege_set_id) REFERENCES sys_privilege_sets(id) ON DELETE RESTRICT;`
	}
	return []string{
		`CREATE TABLE IF NOT EXISTS sys_privilege_sets (
			id VARCHAR(36) PRIMARY KEY,
			name VARCHAR(128) NOT NULL,
			name_key VARCHAR(128) NOT NULL UNIQUE,
			description TEXT NOT NULL,
			builtin VARCHAR(32) NOT NULL,
			full_access BOOLEAN NOT NULL,
			design BOOLEAN NOT NULL,
			manage_accounts VARCHAR(16) NOT NULL,
			records_default VARCHAR(16) NOT NULL,
			layouts_default VARCHAR(16) NOT NULL,
			layout_records_default VARCHAR(16) NOT NULL,
			value_lists_default VARCHAR(16) NOT NULL,
			scripts_default VARCHAR(16) NOT NULL,
			bulk_export BOOLEAN NOT NULL,
			bulk_import BOOLEAN NOT NULL,
			fmrest BOOLEAN NOT NULL,
			fmapp BOOLEAN NOT NULL,
			fmwebdirect BOOLEAN NOT NULL,
			fmodata BOOLEAN NOT NULL,
			fmxdbc BOOLEAN NOT NULL,
			allow_print BOOLEAN NOT NULL,
			allow_override_validation BOOLEAN NOT NULL,
			change_own_password BOOLEAN NOT NULL,
			idle_disconnect BOOLEAN NOT NULL,
			min_password_length INT NOT NULL,
			revision INT NOT NULL,
			created_at ` + ts + `,
			updated_at ` + ts + `
		);`,
		`CREATE TABLE IF NOT EXISTS sys_privilege_set_tables (
			set_id VARCHAR(36) NOT NULL,
			table_id VARCHAR(36) NOT NULL,
			view_access VARCHAR(8) NOT NULL,
			edit_access VARCHAR(8) NOT NULL,
			delete_access VARCHAR(8) NOT NULL,
			create_access BOOLEAN NOT NULL,
			fields_default VARCHAR(16) NOT NULL,
			view_calc TEXT,
			edit_calc TEXT,
			delete_calc TEXT,
			PRIMARY KEY (set_id, table_id),
			FOREIGN KEY (set_id) REFERENCES sys_privilege_sets(id) ON DELETE CASCADE
		);`,
		`CREATE TABLE IF NOT EXISTS sys_privilege_set_fields (
			set_id VARCHAR(36) NOT NULL,
			field_id VARCHAR(36) NOT NULL,
			access VARCHAR(16) NOT NULL,
			PRIMARY KEY (set_id, field_id),
			FOREIGN KEY (set_id) REFERENCES sys_privilege_sets(id) ON DELETE CASCADE
		);`,
		`CREATE TABLE IF NOT EXISTS sys_privilege_set_layouts (
			set_id VARCHAR(36) NOT NULL,
			layout_id VARCHAR(36) NOT NULL,
			layout_access VARCHAR(16) NOT NULL,
			records_access VARCHAR(16) NOT NULL,
			PRIMARY KEY (set_id, layout_id),
			FOREIGN KEY (set_id) REFERENCES sys_privilege_sets(id) ON DELETE CASCADE
		);`,
		`CREATE TABLE IF NOT EXISTS sys_privilege_set_value_lists (
			set_id VARCHAR(36) NOT NULL,
			value_list_id VARCHAR(36) NOT NULL,
			access VARCHAR(16) NOT NULL,
			PRIMARY KEY (set_id, value_list_id),
			FOREIGN KEY (set_id) REFERENCES sys_privilege_sets(id) ON DELETE CASCADE
		);`,
		`CREATE TABLE IF NOT EXISTS sys_privilege_set_scripts (
			set_id VARCHAR(36) NOT NULL,
			script_id VARCHAR(36) NOT NULL,
			access VARCHAR(16) NOT NULL,
			full_access BOOLEAN NOT NULL,
			PRIMARY KEY (set_id, script_id),
			FOREIGN KEY (set_id) REFERENCES sys_privilege_sets(id) ON DELETE CASCADE
		);`,
		userSetColumn,
	}
}

// privilegeSetDB is what the set statements run on: a transaction or the pool.
type privilegeSetDB interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// privilegeSetStore runs the set statements, written with ? placeholders.
type privilegeSetStore struct {
	db     privilegeSetDB
	engine dbal.EngineType
}

func (st privilegeSetStore) exec(ctx context.Context, q string, args ...any) error {
	_, err := st.db.ExecContext(ctx, rebindPlaceholders(st.engine, q), args...)
	return err
}

func (st privilegeSetStore) queryRow(ctx context.Context, q string, args ...any) *sql.Row {
	return st.db.QueryRowContext(ctx, rebindPlaceholders(st.engine, q), args...)
}

func (st privilegeSetStore) query(ctx context.Context, q string, args ...any) (*sql.Rows, error) {
	return st.db.QueryContext(ctx, rebindPlaceholders(st.engine, q), args...)
}

// rebindPlaceholders writes ? as PostgreSQL's $n; the other engines keep ?.
func rebindPlaceholders(engine dbal.EngineType, q string) string {
	if engine != dbal.EnginePostgres {
		return q
	}
	var b strings.Builder
	n := 0
	for _, r := range q {
		if r == '?' {
			n++
			fmt.Fprintf(&b, "$%d", n)
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// privilegeSetDef is a set as the sets table holds it.
type privilegeSetDef struct {
	name, description, builtin          string
	fullAccess, design                  bool
	manageAccounts, records, layouts    string
	layoutRecords, valueLists, scripts  string
	bulkExport, bulkImport, fmrest      bool
	allowPrint, allowOverrideValidation bool
	changeOwnPassword                   bool
}

// roleCapabilities are the sys_privileges of a role that a set carries.
type roleCapabilities struct {
	bulkExport, bulkImport, fmrest bool
}

func fullAccessDef() privilegeSetDef {
	return privilegeSetDef{
		name: privilegeSetFullAccess, description: "Everything, and no override is read.", builtin: "full_access",
		fullAccess: true, design: true, manageAccounts: "full",
		records: "read_write", layouts: "modifiable", layoutRecords: "modifiable", valueLists: "modifiable", scripts: "modifiable",
		bulkExport: true, bulkImport: true, fmrest: true,
		allowPrint: true, allowOverrideValidation: true, changeOwnPassword: true,
	}
}

func dataEntryOnlyDef() privilegeSetDef {
	return privilegeSetDef{
		name: privilegeSetDataEntryOnly, description: "Creates, views and edits records; the layouts are view only.", builtin: "data_entry_only",
		manageAccounts: "none", records: "read_write", layouts: "view_only", layoutRecords: "modifiable",
		valueLists: "view_only", scripts: "executable",
		bulkExport: true, bulkImport: true,
		allowPrint: true, changeOwnPassword: true,
	}
}

func readOnlyAccessDef() privilegeSetDef {
	return privilegeSetDef{
		name: privilegeSetReadOnlyAccess, description: "Views records; no change to records, the layouts or the database.", builtin: "read_only_access",
		manageAccounts: "none", records: "read_only", layouts: "view_only", layoutRecords: "view_only",
		valueLists: "view_only", scripts: "executable",
		allowPrint: true, changeOwnPassword: true,
	}
}

// administratorsDef is the set the admin role converts to (5.1).
func administratorsDef(caps roleCapabilities) privilegeSetDef {
	return privilegeSetDef{
		name: privilegeSetAdministrators, description: "Manages the database: design, layouts, scripts and accounts of other sets.", builtin: "",
		design: true, manageAccounts: "limited",
		records: "read_write", layouts: "modifiable", layoutRecords: "modifiable", valueLists: "modifiable", scripts: "modifiable",
		bulkExport: caps.bulkExport, bulkImport: caps.bulkImport, fmrest: caps.fmrest,
		allowPrint: true, allowOverrideValidation: true, changeOwnPassword: true,
	}
}

// usersDef is a set the user role converts to (5.1), or the set of a new
// user account, whose name is Users for an account with no rows.
func usersDef(name string, caps roleCapabilities) privilegeSetDef {
	return privilegeSetDef{
		name: name, description: "Records as the account's table and layout rows allowed before privilege sets.", builtin: "",
		manageAccounts: "none", records: "read_write", layouts: "view_only", layoutRecords: "modifiable",
		valueLists: "view_only", scripts: "executable",
		bulkExport: caps.bulkExport, bulkImport: caps.bulkImport, fmrest: caps.fmrest,
		allowPrint: true, changeOwnPassword: true,
	}
}

// rolePrivileges reads a role's sys_privileges. The owner holds everything;
// a role without a row holds the bulk capabilities but not the Data API.
func (st privilegeSetStore) rolePrivileges(ctx context.Context, role string) (roleCapabilities, error) {
	if role == roleOwner {
		return roleCapabilities{bulkExport: true, bulkImport: true, fmrest: true}, nil
	}
	caps := roleCapabilities{}
	err := st.queryRow(ctx, `SELECT bulk_export, bulk_import, fmrest FROM sys_privileges WHERE role = ?`, role).
		Scan(&caps.bulkExport, &caps.bulkImport, &caps.fmrest)
	if errors.Is(err, sql.ErrNoRows) {
		return roleCapabilities{bulkExport: true, bulkImport: true}, nil
	}
	if err != nil {
		return roleCapabilities{}, fmt.Errorf("failed reading privileges of role %s: %w", role, err)
	}
	return caps, nil
}

// ensureSet returns the id of the set with the def's name, creating it when
// it does not exist. Names are unique ignoring case.
func (st privilegeSetStore) ensureSet(ctx context.Context, def privilegeSetDef) (string, error) {
	key := strings.ToLower(def.name)
	var id string
	err := st.queryRow(ctx, `SELECT id FROM sys_privilege_sets WHERE name_key = ?`, key).Scan(&id)
	if err == nil {
		return id, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("failed reading privilege set %s: %w", def.name, err)
	}
	id = uuid.NewString()
	now := time.Now().UTC()
	err = st.exec(ctx, `INSERT INTO sys_privilege_sets (id, name, name_key, description, builtin, full_access, design,
		manage_accounts, records_default, layouts_default, layout_records_default, value_lists_default, scripts_default,
		bulk_export, bulk_import, fmrest, fmapp, fmwebdirect, fmodata, fmxdbc, allow_print, allow_override_validation,
		change_own_password, idle_disconnect, min_password_length, revision, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, FALSE, FALSE, FALSE, FALSE, ?, ?, ?, FALSE, 0, 1, ?, ?)`,
		id, def.name, key, def.description, def.builtin, def.fullAccess, def.design,
		def.manageAccounts, def.records, def.layouts, def.layoutRecords, def.valueLists, def.scripts,
		def.bulkExport, def.bulkImport, def.fmrest,
		def.allowPrint, def.allowOverrideValidation, def.changeOwnPassword, now, now)
	if err != nil {
		return "", fmt.Errorf("failed creating privilege set %s: %w", def.name, err)
	}
	return id, nil
}

// setForRole is the set an account of a role holds: [Full Access] for the
// owner, Administrators for an admin, and Users for any other role (5.1).
func (st privilegeSetStore) setForRole(ctx context.Context, role string) (string, error) {
	switch role {
	case roleOwner:
		return st.ensureSet(ctx, fullAccessDef())
	case roleAdmin:
		caps, err := st.rolePrivileges(ctx, roleAdmin)
		if err != nil {
			return "", err
		}
		return st.ensureSet(ctx, administratorsDef(caps))
	default:
		caps, err := st.rolePrivileges(ctx, roleUser)
		if err != nil {
			return "", err
		}
		return st.ensureSet(ctx, usersDef(privilegeSetUsers, caps))
	}
}

// privilegeSetFor is the set an account of role holds when it is created or
// its role changes (see setForRole).
func (s *Service) privilegeSetFor(ctx context.Context, db privilegeSetDB, role string) (string, error) {
	return privilegeSetStore{db: db, engine: s.driver.Dialect().Engine()}.setForRole(ctx, role)
}

// ensurePrivilegeSets creates the built-in sets and gives every account that
// has no set one, converting the accounts of a database that predates sets
// (5.1). It runs in one transaction and changes nothing once every account
// has a set.
func (s *Service) ensurePrivilegeSets(ctx context.Context) error {
	tx, err := s.driver.DB().BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("failed starting the privilege set upgrade: %w", err)
	}
	defer tx.Rollback()
	st := privilegeSetStore{db: tx, engine: s.driver.Dialect().Engine()}
	if err := st.convertAccounts(ctx); err != nil {
		return fmt.Errorf("failed upgrading privilege sets: %w", err)
	}
	return tx.Commit()
}

// convertAccount is an account with no privilege set yet.
type convertAccount struct {
	id, role  string
	createdAt time.Time
}

// tableGrant is a row of sys_table_permissions.
type tableGrant struct {
	userID, tableName, accessLevel        string
	canCreate, canEdit, canDelete, canMod bool
}

// catalogTable is a base table with the ids of the layouts built on it.
type catalogTable struct {
	id, name string
	layouts  []string
}

// convertAccounts gives every account with no set one. Owners get [Full
// Access] and admins Administrators. A user account is grouped by the exact
// content of its rows: the account with no rows shares Users, and each other
// group becomes Users 2, Users 3, ... in the order of its oldest account.
func (st privilegeSetStore) convertAccounts(ctx context.Context) error {
	for _, def := range []privilegeSetDef{fullAccessDef(), dataEntryOnlyDef(), readOnlyAccessDef()} {
		if _, err := st.ensureSet(ctx, def); err != nil {
			return err
		}
	}
	accounts, err := st.accountsWithoutSet(ctx)
	if err != nil || len(accounts) == 0 {
		return err
	}
	tables, err := st.catalogTables(ctx)
	if err != nil {
		return err
	}
	tableRows, layoutRows, err := st.permissionRows(ctx)
	if err != nil {
		return err
	}
	groups := map[string]string{}
	for _, a := range accounts {
		var setID string
		// The rows decide the set. No rows gives the role's set; accounts of one
		// role with the same rows share a converted set (5.1). Rows reach owners
		// too (the row routes do not check the target's role), so owners with rows
		// are grouped as admins are.
		key := accountPermissionKey(tableRows[a.id], layoutRows[a.id])
		existing, seen := groups[a.role+"\x1d"+key]
		switch {
		case key == "":
			setID, err = st.setForRole(ctx, a.role)
		case seen:
			setID = existing
		default:
			setID, err = st.convertedGroupSet(ctx, a.role, tables, tableRows[a.id], layoutRows[a.id])
			groups[a.role+"\x1d"+key] = setID
		}
		if err != nil {
			return err
		}
		if err := st.exec(ctx, `UPDATE sys_users SET privilege_set_id = ? WHERE id = ?`, setID, a.id); err != nil {
			return fmt.Errorf("failed assigning privilege set to account %s: %w", a.id, err)
		}
	}
	return nil
}

// convertedGroupSet creates the set of one group of accounts of a role that
// have the same rows, with the overrides that reproduce those rows. Users get
// Users 2, Users 3, ...; admins with rows get Administrators 2, ...
func (st privilegeSetStore) convertedGroupSet(ctx context.Context, role string, tables []catalogTable, tRows []tableGrant, lRows map[string]string) (string, error) {
	base, def := privilegeSetUsers, usersDef
	switch role {
	case roleAdmin:
		base = privilegeSetAdministrators
		def = func(name string, caps roleCapabilities) privilegeSetDef {
			d := administratorsDef(caps)
			d.name = name
			return d
		}
	case roleOwner:
		// Full access without the flag, so that the overrides of the rows apply.
		// The owner's other privileges are the role's, as they are today.
		base = privilegeSetOwners
		def = func(name string, caps roleCapabilities) privilegeSetDef {
			d := fullAccessDef()
			d.name, d.builtin, d.fullAccess = name, "", false
			return d
		}
	}
	name, err := st.nextSetName(ctx, base)
	if err != nil {
		return "", err
	}
	caps, err := st.rolePrivileges(ctx, role)
	if err != nil {
		return "", err
	}
	setID, err := st.ensureSet(ctx, def(name, caps))
	if err != nil {
		return "", err
	}
	tableOverrides, layoutOverrides := ruleOverrides(tables, tRows, lRows)
	for _, o := range tableOverrides {
		if err := st.exec(ctx, `INSERT INTO sys_privilege_set_tables (set_id, table_id, view_access, edit_access, delete_access,
			create_access, fields_default, view_calc, edit_calc, delete_calc) VALUES (?, ?, ?, ?, ?, ?, 'modifiable', NULL, NULL, NULL)`,
			setID, o.tableID, o.view, o.edit, o.delete, o.create); err != nil {
			return "", fmt.Errorf("failed writing table override: %w", err)
		}
	}
	for _, o := range layoutOverrides {
		if err := st.exec(ctx, `INSERT INTO sys_privilege_set_layouts (set_id, layout_id, layout_access, records_access)
			VALUES (?, ?, ?, ?)`, setID, o.layoutID, o.layout, o.records); err != nil {
			return "", fmt.Errorf("failed writing layout override: %w", err)
		}
	}
	return setID, nil
}

// nextSetName is the first of base 2, base 3, ... that no set has.
func (st privilegeSetStore) nextSetName(ctx context.Context, base string) (string, error) {
	for n := 2; ; n++ {
		name := fmt.Sprintf("%s %d", base, n)
		var one int
		err := st.queryRow(ctx, `SELECT 1 FROM sys_privilege_sets WHERE name_key = ?`, strings.ToLower(name)).Scan(&one)
		if errors.Is(err, sql.ErrNoRows) {
			return name, nil
		}
		if err != nil {
			return "", fmt.Errorf("failed reading privilege set names: %w", err)
		}
	}
}

// accountsWithoutSet lists the accounts that have no set, oldest first. A
// server account mirror is left out: it has no set (see privilegeSetDDL).
func (st privilegeSetStore) accountsWithoutSet(ctx context.Context) ([]convertAccount, error) {
	rows, err := st.query(ctx, `SELECT id, role, created_at FROM sys_users WHERE privilege_set_id IS NULL ORDER BY created_at, id`)
	if err != nil {
		return nil, fmt.Errorf("failed listing accounts without a privilege set: %w", err)
	}
	defer rows.Close()
	var out []convertAccount
	for rows.Next() {
		var a convertAccount
		if err := rows.Scan(&a.id, &a.role, &a.createdAt); err != nil {
			return nil, fmt.Errorf("failed reading accounts without a privilege set: %w", err)
		}
		if !IsServerAccountMirror(a.id) {
			out = append(out, a)
		}
	}
	return out, rows.Err()
}

// catalogTables lists the base tables, each with the layouts built on it.
func (st privilegeSetStore) catalogTables(ctx context.Context) ([]catalogTable, error) {
	rows, err := st.query(ctx, `SELECT id, name FROM sys_tables ORDER BY name`)
	if err != nil {
		return nil, fmt.Errorf("failed listing tables: %w", err)
	}
	var tables []catalogTable
	for rows.Next() {
		var t catalogTable
		if err := rows.Scan(&t.id, &t.name); err != nil {
			rows.Close()
			return nil, fmt.Errorf("failed reading tables: %w", err)
		}
		tables = append(tables, t)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	layouts, err := st.query(ctx, `SELECT l.id, o.base_table_id FROM sys_layouts l
		JOIN sys_table_occurrences o ON o.id = l.table_occurrence_id ORDER BY l.id`)
	if err != nil {
		return nil, fmt.Errorf("failed listing layouts: %w", err)
	}
	defer layouts.Close()
	onTable := map[string][]string{}
	for layouts.Next() {
		var layoutID, tableID string
		if err := layouts.Scan(&layoutID, &tableID); err != nil {
			return nil, fmt.Errorf("failed reading layouts: %w", err)
		}
		onTable[tableID] = append(onTable[tableID], layoutID)
	}
	if err := layouts.Err(); err != nil {
		return nil, err
	}
	for i := range tables {
		tables[i].layouts = onTable[tables[i].id]
	}
	return tables, nil
}

// permissionRows reads every account's rows of sys_table_permissions and
// sys_user_permissions, keyed by account.
func (st privilegeSetStore) permissionRows(ctx context.Context) (map[string][]tableGrant, map[string]map[string]string, error) {
	tables := map[string][]tableGrant{}
	rows, err := st.query(ctx, `SELECT user_id, table_name, access_level, can_create, can_edit, can_delete, can_modify_schema
		FROM sys_table_permissions`)
	if err != nil {
		return nil, nil, fmt.Errorf("failed listing table permissions: %w", err)
	}
	for rows.Next() {
		var g tableGrant
		if err := rows.Scan(&g.userID, &g.tableName, &g.accessLevel, &g.canCreate, &g.canEdit, &g.canDelete, &g.canMod); err != nil {
			rows.Close()
			return nil, nil, fmt.Errorf("failed reading table permissions: %w", err)
		}
		tables[g.userID] = append(tables[g.userID], g)
	}
	if err := rows.Close(); err != nil {
		return nil, nil, err
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	layouts := map[string]map[string]string{}
	lrows, err := st.query(ctx, `SELECT user_id, layout_id, access_level FROM sys_user_permissions`)
	if err != nil {
		return nil, nil, fmt.Errorf("failed listing layout permissions: %w", err)
	}
	defer lrows.Close()
	for lrows.Next() {
		var userID, layoutID, level string
		if err := lrows.Scan(&userID, &layoutID, &level); err != nil {
			return nil, nil, fmt.Errorf("failed reading layout permissions: %w", err)
		}
		if layouts[userID] == nil {
			layouts[userID] = map[string]string{}
		}
		layouts[userID][layoutID] = level
	}
	return tables, layouts, lrows.Err()
}

// accountPermissionKey is the exact content of an account's rows, so accounts
// with the same rows share one converted set. An account with no rows has the
// empty key.
func accountPermissionKey(tables []tableGrant, layouts map[string]string) string {
	var parts []string
	for _, g := range tables {
		parts = append(parts, fmt.Sprintf("t\x1f%s\x1f%s\x1f%t\x1f%t\x1f%t\x1f%t",
			strings.ToLower(g.tableName), g.accessLevel, g.canCreate, g.canEdit, g.canDelete, g.canMod))
	}
	for id, level := range layouts {
		parts = append(parts, fmt.Sprintf("l\x1f%s\x1f%s", id, level))
	}
	sort.Strings(parts)
	return strings.Join(parts, "\x1e")
}

// tableOverride is one row of sys_privilege_set_tables.
type tableOverride struct {
	tableID, view, edit, delete string
	create                      bool
}

// layoutOverride is one row of sys_privilege_set_layouts.
type layoutOverride struct {
	layoutID, layout, records string
}

// ruleOverrides turns one account's rows into the overrides that reproduce its
// access under the set's defaults (records_default read_write, layouts
// view_only with records modifiable). A table or layout the rows leave alone
// needs no override.
func ruleOverrides(tables []catalogTable, tRows []tableGrant, lRows map[string]string) ([]tableOverride, []layoutOverride) {
	var tOut []tableOverride
	for _, t := range tables {
		var explicit *tableGrant
		for i := range tRows {
			if strings.EqualFold(tRows[i].tableName, t.name) {
				explicit = &tRows[i]
				break
			}
		}
		levels := make([]string, 0, len(t.layouts))
		for _, layoutID := range t.layouts {
			level, ok := lRows[layoutID]
			if !ok {
				level = AccessReadWrite
			}
			levels = append(levels, effectiveAccess(level))
		}
		level := tableAccessLevel(explicit, levels)
		view, edit, del, create := recordRights(level, explicit)
		if view == "yes" && edit == "yes" && del == "yes" && create {
			continue
		}
		tOut = append(tOut, tableOverride{tableID: t.id, view: view, edit: edit, delete: del, create: create})
	}
	var lOut []layoutOverride
	ids := make([]string, 0, len(lRows))
	for id := range lRows {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		switch effectiveAccess(lRows[id]) {
		case AccessNone:
			lOut = append(lOut, layoutOverride{layoutID: id, layout: "no_access", records: "view_only"})
		case AccessReadOnly:
			lOut = append(lOut, layoutOverride{layoutID: id, layout: "view_only", records: "view_only"})
		}
	}
	return tOut, lOut
}

// effectiveAccess is the level a stored layout level answers: one that is not
// a level at all answers none, as LayoutAccess does.
func effectiveAccess(level string) string {
	if !isValidAccessLevel(level) {
		return AccessNone
	}
	return level
}

// tableAccessLevel is TableAccess's answer for one account, given its explicit
// row on the table (nil when there is none) and the level of each layout on the
// table (a layout with no row is read-write).
func tableAccessLevel(explicit *tableGrant, layoutLevels []string) string {
	if explicit != nil {
		if !isValidAccessLevel(explicit.accessLevel) {
			return AccessNone
		}
		if explicit.accessLevel == AccessReadWrite && !explicit.canCreate && !explicit.canEdit && !explicit.canDelete {
			return AccessReadOnly
		}
		return explicit.accessLevel
	}
	rank := map[string]int{AccessNone: 0, AccessReadOnly: 1, AccessReadWrite: 2}
	best := -1
	for _, level := range layoutLevels {
		if r := rank[level]; r > best {
			best = r
		}
	}
	switch best {
	case -1, 2:
		return AccessReadWrite
	case 1:
		return AccessReadOnly
	default:
		return AccessNone
	}
}

// recordRights are the record privileges a table level and its explicit row
// give: what the data routes allow (see recordPrivileges in the api package).
// An account with no explicit row on a read-write table may do everything.
func recordRights(level string, explicit *tableGrant) (view, edit, del string, create bool) {
	switch level {
	case AccessReadWrite:
		if explicit == nil {
			return "yes", "yes", "yes", true
		}
		return "yes", yesNo(explicit.canEdit), yesNo(explicit.canDelete), explicit.canCreate
	case AccessReadOnly:
		return "yes", "no", "no", false
	default:
		return "no", "no", "no", false
	}
}

func yesNo(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}
