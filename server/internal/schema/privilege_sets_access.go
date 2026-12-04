package schema

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
)

// errNoPrivilegeSet is returned for an account that has no privilege set. Every
// account that is not a server account mirror has one once EnsureSystemTables
// has run (see ensurePrivilegeSets).
var errNoPrivilegeSet = errors.New("account has no privilege set")

// The answers in this file are the access an account's privilege set gives
// (privilege_sets.md 3.1 and 3.2). Until API 5.2 writes permissions to the sets,
// the rows stay the source of TableAccess and LayoutAccess. The set answers run
// beside them as a shadow: a difference is logged, and nothing is returned
// from the set.

// SetTableAccess is the table access the account's privilege set gives: the
// table override, else the set's records_default.
func (s *Service) SetTableAccess(ctx context.Context, userID, tableName string) (string, error) {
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

// SetLayoutAccess is the layout access the account's privilege set gives, in
// the terms LayoutAccess uses: no_access is none; otherwise the records the
// layout gives (view only, or modifiable) decide read-only or read-write. A
// layout's design is not part of LayoutAccess.
func (s *Service) SetLayoutAccess(ctx context.Context, userID, layoutID string) (string, error) {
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

// shadowTableAccess compares the row answer with the set's and logs a difference.
func (s *Service) shadowTableAccess(ctx context.Context, userID, tableName, rowLevel string) {
	if IsServerAccountMirror(userID) {
		return
	}
	setLevel, err := s.SetTableAccess(ctx, userID, tableName)
	if err != nil {
		log.Printf("privilege set shadow: table access of account %s on %s not resolved: %v", userID, tableName, err)
		return
	}
	if setLevel != rowLevel {
		log.Printf("privilege set shadow: table access of account %s on %s differs: rows %s, set %s", userID, tableName, rowLevel, setLevel)
	}
}

// shadowLayoutAccess is shadowTableAccess for a layout.
func (s *Service) shadowLayoutAccess(ctx context.Context, userID, layoutID, rowLevel string) {
	if IsServerAccountMirror(userID) {
		return
	}
	setLevel, err := s.SetLayoutAccess(ctx, userID, layoutID)
	if err != nil {
		log.Printf("privilege set shadow: layout access of account %s on layout %s not resolved: %v", userID, layoutID, err)
		return
	}
	if setLevel != rowLevel {
		log.Printf("privilege set shadow: layout access of account %s on layout %s differs: rows %s, set %s", userID, layoutID, rowLevel, setLevel)
	}
}
