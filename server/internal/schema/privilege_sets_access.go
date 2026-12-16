package schema

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// errNoPrivilegeSet is returned for an account that has no privilege set. Every
// account that is not a server account mirror has one once EnsureSystemTables
// has run (see ensurePrivilegeSets).
var errNoPrivilegeSet = errors.New("account has no privilege set")

// The answers in this file come from the account's privilege set (privilege_sets.md 3.1, 3.2 and
// 5.2). The rows that predate sets are no longer read for access: the row routes
// keep the set in step with them (C1), and the set answers.

// TableAccess is the table access the account's privilege set gives: the
// table override, else the set's records_default.
func (s *Service) TableAccess(ctx context.Context, userID, tableName string) (string, error) {
	if IsServerAccountMirror(userID) {
		return mirrorAccess(ctx, userID), nil
	}
	st := privilegeSetStore{db: s.driver.DB(), engine: s.driver.Dialect().Engine()}
	setID, err := st.accountSetID(ctx, userID)
	if err != nil {
		return AccessNone, err
	}
	return st.tableLevel(ctx, setID, tableName)
}

// LayoutAccess is the layout access the account's privilege set gives, in
// the terms LayoutAccess uses: no_access is none; otherwise the records the
// layout gives (view only, or modifiable) decide read-only or read-write. A
// layout's design is not part of LayoutAccess.
func (s *Service) LayoutAccess(ctx context.Context, userID, layoutID string) (string, error) {
	if IsServerAccountMirror(userID) {
		return mirrorAccess(ctx, userID), nil
	}
	st := privilegeSetStore{db: s.driver.DB(), engine: s.driver.Dialect().Engine()}
	setID, err := st.accountSetID(ctx, userID)
	if err != nil {
		return AccessNone, err
	}
	return st.layoutLevel(ctx, setID, layoutID)
}

// accountSetID is the privilege set of an account.
func (st privilegeSetStore) accountSetID(ctx context.Context, userID string) (string, error) {
	var setID sql.NullString
	err := st.queryRow(ctx, `SELECT privilege_set_id FROM sys_users WHERE id = ?`, userID).Scan(&setID)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && !setID.Valid) {
		return "", errNoPrivilegeSet
	}
	if err != nil {
		return "", fmt.Errorf("failed reading the privilege set of account: %w", err)
	}
	return setID.String, nil
}

// tableLevel is the access the set gives a table: full_access gives everything,
// a table override gives what its rights say, and the rest gets records_default.
func (st privilegeSetStore) tableLevel(ctx context.Context, setID, tableName string) (string, error) {
	var fullAccess bool
	var recordsDefault string
	if err := st.queryRow(ctx, `SELECT full_access, records_default FROM sys_privilege_sets WHERE id = ?`, setID).
		Scan(&fullAccess, &recordsDefault); err != nil {
		return AccessNone, fmt.Errorf("failed reading privilege set: %w", err)
	}
	if fullAccess {
		return AccessReadWrite, nil
	}
	var tableID string
	err := st.queryRow(ctx, `SELECT id FROM sys_tables WHERE LOWER(name) = LOWER(?)`, tableName).Scan(&tableID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return AccessNone, fmt.Errorf("failed reading table: %w", err)
	}
	if err == nil {
		var view, edit, del string
		var create bool
		err := st.queryRow(ctx, `SELECT view_access, edit_access, delete_access, create_access
			FROM sys_privilege_set_tables WHERE set_id = ? AND table_id = ?`, setID, tableID).
			Scan(&view, &edit, &del, &create)
		if err == nil {
			return levelFromRights(view, edit, del, create), nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return AccessNone, fmt.Errorf("failed reading table override: %w", err)
		}
	}
	return effectiveAccess(recordsDefault), nil
}

// levelFromRights is the access level a table override states: no view is
// none; a view with any edit, delete or create is read-write; otherwise
// read-only. It is the inverse of recordRights.
func levelFromRights(view, edit, del string, create bool) string {
	if view != "yes" {
		return AccessNone
	}
	if edit == "yes" || del == "yes" || create {
		return AccessReadWrite
	}
	return AccessReadOnly
}

// layoutLevel is the access the set gives a layout: its override, else the
// set's layout defaults. The records through the layout decide the level.
func (st privilegeSetStore) layoutLevel(ctx context.Context, setID, layoutID string) (string, error) {
	var layoutAccess, recordsAccess string
	err := st.queryRow(ctx, `SELECT layout_access, records_access FROM sys_privilege_set_layouts
		WHERE set_id = ? AND layout_id = ?`, setID, layoutID).Scan(&layoutAccess, &recordsAccess)
	if errors.Is(err, sql.ErrNoRows) {
		err = st.queryRow(ctx, `SELECT layout_records_default FROM sys_privilege_sets WHERE id = ?`, setID).
			Scan(&recordsAccess)
	}
	if err != nil {
		return AccessNone, fmt.Errorf("failed reading layout access of privilege set: %w", err)
	}
	if layoutAccess == "no_access" {
		return AccessNone, nil
	}
	switch recordsAccess {
	case "modifiable":
		return AccessReadWrite, nil
	case "view_only":
		return AccessReadOnly, nil
	}
	return AccessNone, nil
}

// TableRights are the record privileges an account has on a table it may read
// and write: create, edit and delete. A table override gives its own; without
// one, records_default gives all three when it is read-write. [Full Access]
// gives all three on every table.
func (s *Service) TableRights(ctx context.Context, userID, tableName string) (create, edit, del bool, err error) {
	if IsServerAccountMirror(userID) {
		return true, true, true, nil
	}
	st := s.privilegeSetStore()
	setID, err := st.accountSetID(ctx, userID)
	if err != nil {
		return false, false, false, err
	}
	var fullAccess bool
	var recordsDefault string
	if err := st.queryRow(ctx, `SELECT full_access, records_default FROM sys_privilege_sets WHERE id = ?`, setID).
		Scan(&fullAccess, &recordsDefault); err != nil {
		return false, false, false, fmt.Errorf("failed reading privilege set: %w", err)
	}
	if fullAccess {
		return true, true, true, nil
	}
	var tableID string
	err = st.queryRow(ctx, `SELECT id FROM sys_tables WHERE LOWER(name) = LOWER(?)`, tableName).Scan(&tableID)
	if errors.Is(err, sql.ErrNoRows) {
		all := recordsDefault == "read_write"
		return all, all, all, nil
	}
	if err != nil {
		return false, false, false, fmt.Errorf("failed reading table: %w", err)
	}
	var editAccess, deleteAccess string
	var createAccess bool
	err = st.queryRow(ctx, `SELECT edit_access, delete_access, create_access FROM sys_privilege_set_tables
		WHERE set_id = ? AND table_id = ?`, setID, tableID).Scan(&editAccess, &deleteAccess, &createAccess)
	if errors.Is(err, sql.ErrNoRows) {
		all := recordsDefault == "read_write"
		return all, all, all, nil
	}
	if err != nil {
		return false, false, false, fmt.Errorf("failed reading table override: %w", err)
	}
	return createAccess, editAccess == "yes", deleteAccess == "yes", nil
}

// AccountCapabilities lists the capabilities an account holds (5.2): those its
// privilege set gives. An owner holds all of them, whatever its set says, as
// the role always has.
func (s *Service) AccountCapabilities(ctx context.Context, userID string) ([]string, error) {
	out := []string{}
	if IsServerAccountMirror(userID) {
		return out, nil
	}
	st := s.privilegeSetStore()
	var role string
	if err := st.queryRow(ctx, `SELECT role FROM sys_users WHERE id = ?`, userID).Scan(&role); err != nil {
		return nil, fmt.Errorf("failed reading account: %w", err)
	}
	if role == roleOwner {
		return append(out, Capabilities()...), nil
	}
	setID, err := st.accountSetID(ctx, userID)
	if err != nil {
		return nil, err
	}
	var export, imports, rest bool
	if err := st.queryRow(ctx, `SELECT bulk_export, bulk_import, fmrest FROM sys_privilege_sets WHERE id = ?`, setID).
		Scan(&export, &imports, &rest); err != nil {
		return nil, fmt.Errorf("failed reading privilege set: %w", err)
	}
	if export {
		out = append(out, CapabilityBulkExport)
	}
	if imports {
		out = append(out, CapabilityBulkImport)
	}
	if rest {
		out = append(out, CapabilityFMRest)
	}
	return out, nil
}

// AccountAllows reports whether an account holds a capability through its
// privilege set (AccountCapabilities).
func (s *Service) AccountAllows(ctx context.Context, userID, capability string) (bool, error) {
	if !isCapability(capability) {
		return false, fmt.Errorf("%w: %s", ErrUnknownCapability, capability)
	}
	held, err := s.AccountCapabilities(ctx, userID)
	if err != nil {
		return false, err
	}
	for _, c := range held {
		if c == capability {
			return true, nil
		}
	}
	return false, nil
}

// Field access values (privilege_sets.md 2.2). A field that is modifiable is
// not listed by RestrictedFields.
const (
	FieldViewOnly = "view_only"
	FieldNoAccess = "no_access"
)

// RestrictedFields are the fields of a table that the account's privilege set
// restricts (3.1): the field override, else the table override's fields_default,
// else modifiable. Only the restricted fields are returned, by column name, with
// their access. A full-access set restricts nothing, and so does a server account.
func (s *Service) RestrictedFields(ctx context.Context, userID, tableName string) (map[string]string, error) {
	out := map[string]string{}
	if IsServerAccountMirror(userID) {
		return out, nil
	}
	st := s.privilegeSetStore()
	setID, err := st.accountSetID(ctx, userID)
	if err != nil {
		return nil, err
	}
	var fullAccess bool
	if err := st.queryRow(ctx, `SELECT full_access FROM sys_privilege_sets WHERE id = ?`, setID).Scan(&fullAccess); err != nil {
		return nil, fmt.Errorf("failed reading privilege set: %w", err)
	}
	if fullAccess {
		return out, nil
	}
	var tableID string
	err = st.queryRow(ctx, `SELECT id FROM sys_tables WHERE LOWER(name) = LOWER(?)`, tableName).Scan(&tableID)
	if errors.Is(err, sql.ErrNoRows) {
		return out, nil
	}
	if err != nil {
		return nil, fmt.Errorf("failed reading table: %w", err)
	}
	fieldsDefault := "modifiable"
	err = st.queryRow(ctx, `SELECT fields_default FROM sys_privilege_set_tables WHERE set_id = ? AND table_id = ?`, setID, tableID).
		Scan(&fieldsDefault)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("failed reading table override: %w", err)
	}
	if err := st.eachRow(ctx, `SELECT c.name, COALESCE(f.access, ?) FROM sys_columns c
		LEFT JOIN sys_privilege_set_fields f ON f.field_id = c.id AND f.set_id = ?
		WHERE c.table_id = ?`,
		func(rows *sql.Rows) error {
			var name, access string
			if err := rows.Scan(&name, &access); err != nil {
				return fmt.Errorf("failed reading field access: %w", err)
			}
			if access != "modifiable" {
				out[name] = access
			}
			return nil
		}, fieldsDefault, setID, tableID); err != nil {
		return nil, err
	}
	return out, nil
}

// AccountPrivilegeSetName returns the display name of the privilege set assigned
// to userID, falling back to "[Full Access]" for owner accounts or mirrors.
func (s *Service) AccountPrivilegeSetName(ctx context.Context, userID string) (string, error) {
	if IsServerAccountMirror(userID) {
		return privilegeSetFullAccess, nil
	}
	st := s.privilegeSetStore()
	var role string
	var setID sql.NullString
	if err := st.queryRow(ctx, `SELECT role, privilege_set_id FROM sys_users WHERE id = ?`, userID).
		Scan(&role, &setID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "", nil
		}
		return "", fmt.Errorf("failed reading account privilege set: %w", err)
	}
	if setID.Valid && setID.String != "" {
		var name string
		err := st.queryRow(ctx, `SELECT name FROM sys_privilege_sets WHERE id = ?`, setID.String).Scan(&name)
		if err == nil && name != "" {
			return name, nil
		}
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return "", fmt.Errorf("failed reading privilege set name: %w", err)
		}
	}
	if role == roleOwner {
		return privilegeSetFullAccess, nil
	}
	if role == roleAdmin {
		return privilegeSetAdministrators, nil
	}
	return privilegeSetUsers, nil
}

// ScriptAccess returns the privilege access ("modifiable", "executable", or
// "none") that userID has on scriptID.
func (s *Service) ScriptAccess(ctx context.Context, userID, scriptID string) (string, error) {
	if IsServerAccountMirror(userID) {
		return "modifiable", nil
	}
	st := s.privilegeSetStore()
	setID, err := st.accountSetID(ctx, userID)
	if err != nil {
		if errors.Is(err, errNoPrivilegeSet) {
			return "executable", nil
		}
		return "none", err
	}
	var fullAccess bool
	var scriptsDefault string
	if err := st.queryRow(ctx, `SELECT full_access, scripts_default FROM sys_privilege_sets WHERE id = ?`, setID).
		Scan(&fullAccess, &scriptsDefault); err != nil {
		return "none", fmt.Errorf("failed reading script default privilege: %w", err)
	}
	if fullAccess {
		return "modifiable", nil
	}
	if scriptID != "" {
		var access string
		err := st.queryRow(ctx, `SELECT access FROM sys_privilege_set_scripts WHERE set_id = ? AND script_id = ?`, setID, scriptID).
			Scan(&access)
		if err == nil && access != "" {
			return access, nil
		}
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return "none", fmt.Errorf("failed reading script override: %w", err)
		}
	}
	if scriptsDefault == "" {
		return "executable", nil
	}
	return scriptsDefault, nil
}

// AccountAllowsFMOData reports whether userID holds the FileMaker OData
// extended privilege (fmodata) via its privilege set or owner role.
// Server account mirrors always return false.
func (s *Service) AccountAllowsFMOData(ctx context.Context, userID string) (bool, error) {
	if IsServerAccountMirror(userID) {
		return false, nil
	}
	st := s.privilegeSetStore()
	var role string
	if err := st.queryRow(ctx, `SELECT role FROM sys_users WHERE id = ?`, userID).Scan(&role); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		return false, fmt.Errorf("failed reading account: %w", err)
	}
	if role == roleOwner {
		return true, nil
	}
	setID, err := st.accountSetID(ctx, userID)
	if err != nil {
		if errors.Is(err, errNoPrivilegeSet) {
			return false, nil
		}
		return false, err
	}
	var fullAccess, fmodata bool
	if err := st.queryRow(ctx, `SELECT full_access, fmodata FROM sys_privilege_sets WHERE id = ?`, setID).
		Scan(&fullAccess, &fmodata); err != nil {
		return false, fmt.Errorf("failed reading privilege set: %w", err)
	}
	return fullAccess || fmodata, nil
}
