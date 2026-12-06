package schema

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"
)

// syncAccountSet points an account at the set its rows give (privilege_sets.md
// 3.2). An account with no rows has its role's set. An account with rows gets
// a set of its own for them: a set it shares with other accounts is never
// changed (copy on write), and the set it had goes when nothing uses it any
// more. The rows stay the source of the answers until API 5.2 (part C3).
func (s *Service) syncAccountSet(ctx context.Context, userID string) error {
	if IsServerAccountMirror(userID) {
		return nil
	}
	st := privilegeSetStore{db: s.driver.DB(), engine: s.driver.Dialect().Engine()}
	var role string
	var oldSet sql.NullString
	if err := st.queryRow(ctx, `SELECT role, privilege_set_id FROM sys_users WHERE id = ?`, userID).
		Scan(&role, &oldSet); err != nil {
		return fmt.Errorf("failed reading account %s for its privilege set: %w", userID, err)
	}
	tRows, err := st.accountTableRows(ctx, userID)
	if err != nil {
		return err
	}
	lRows, err := st.accountLayoutRows(ctx, userID)
	if err != nil {
		return err
	}
	var setID string
	if accountPermissionKey(tRows, lRows) == "" {
		setID, err = st.setForRole(ctx, role)
	} else {
		tables, terr := st.catalogTables(ctx)
		if terr != nil {
			return terr
		}
		setID, err = st.convertedGroupSet(ctx, role, tables, tRows, lRows)
	}
	if err != nil {
		return fmt.Errorf("failed building the privilege set of account %s: %w", userID, err)
	}
	if err := st.exec(ctx, `UPDATE sys_users SET privilege_set_id = ? WHERE id = ?`, setID, userID); err != nil {
		return fmt.Errorf("failed assigning privilege set to account %s: %w", userID, err)
	}
	if oldSet.Valid && oldSet.String != setID {
		return st.deleteIfUnused(ctx, oldSet.String)
	}
	return nil
}

// accountTableRows reads one account's rows of sys_table_permissions.
func (st privilegeSetStore) accountTableRows(ctx context.Context, userID string) ([]tableGrant, error) {
	rows, err := st.query(ctx, `SELECT user_id, table_name, access_level, can_create, can_edit, can_delete, can_modify_schema
		FROM sys_table_permissions WHERE user_id = ?`, userID)
	if err != nil {
		return nil, fmt.Errorf("failed listing table permissions: %w", err)
	}
	defer rows.Close()
	var out []tableGrant
	for rows.Next() {
		var g tableGrant
		if err := rows.Scan(&g.userID, &g.tableName, &g.accessLevel, &g.canCreate, &g.canEdit, &g.canDelete, &g.canMod); err != nil {
			return nil, fmt.Errorf("failed reading table permissions: %w", err)
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

// accountLayoutRows reads one account's rows of sys_user_permissions, by layout.
func (st privilegeSetStore) accountLayoutRows(ctx context.Context, userID string) (map[string]string, error) {
	rows, err := st.query(ctx, `SELECT layout_id, access_level FROM sys_user_permissions WHERE user_id = ?`, userID)
	if err != nil {
		return nil, fmt.Errorf("failed listing layout permissions: %w", err)
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var layoutID, level string
		if err := rows.Scan(&layoutID, &level); err != nil {
			return nil, fmt.Errorf("failed reading layout permissions: %w", err)
		}
		out[layoutID] = level
	}
	return out, rows.Err()
}

// deleteIfUnused removes a set that no account uses, unless it is one of the
// role sets (Administrators and Users) or a built-in set. Its overrides go with it.
func (st privilegeSetStore) deleteIfUnused(ctx context.Context, setID string) error {
	return st.exec(ctx, `DELETE FROM sys_privilege_sets WHERE id = ? AND builtin = '' AND name NOT IN (?, ?)
		AND NOT EXISTS (SELECT 1 FROM sys_users WHERE privilege_set_id = ?)`,
		setID, privilegeSetAdministrators, privilegeSetUsers, setID)
}

// roleSetBase is the name of the sets 5.1 made for a role's accounts. The
// owner's sets are not synced: an owner holds every capability whatever its
// set says.
func roleSetBase(role string) string {
	switch role {
	case roleAdmin:
		return privilegeSetAdministrators
	case roleUser:
		return privilegeSetUsers
	}
	return ""
}

// isConvertedSetName reports whether name is the base name of a role's
// converted sets, or that name with a number, as nextSetName gives them.
func isConvertedSetName(name, base string) bool {
	if name == base {
		return true
	}
	rest, ok := strings.CutPrefix(name, base+" ")
	if !ok || rest == "" {
		return false
	}
	for _, r := range rest {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// syncRoleSets gives the converted sets of a role the role's capabilities (5.2),
// so that the sets answer what the role's privileges say after a write of
// SetRolePrivileges. It runs in the transaction of that write. Only the sets
// whose capabilities differ are written, and each write counts as a change (3.3).
func (st privilegeSetStore) syncRoleSets(ctx context.Context, role string, now time.Time) error {
	base := roleSetBase(role)
	if base == "" {
		return nil
	}
	caps, err := st.rolePrivileges(ctx, role)
	if err != nil {
		return err
	}
	type convertedSet struct {
		id, name                 string
		export, imports, restAPI bool
	}
	var sets []convertedSet
	err = st.eachRow(ctx, `SELECT id, name, bulk_export, bulk_import, fmrest FROM sys_privilege_sets`,
		func(rows *sql.Rows) error {
			var c convertedSet
			if err := rows.Scan(&c.id, &c.name, &c.export, &c.imports, &c.restAPI); err != nil {
				return fmt.Errorf("failed reading privilege sets: %w", err)
			}
			if isConvertedSetName(c.name, base) {
				sets = append(sets, c)
			}
			return nil
		})
	if err != nil {
		return err
	}
	for _, c := range sets {
		if c.export == caps.bulkExport && c.imports == caps.bulkImport && c.restAPI == caps.fmrest {
			continue
		}
		if err := st.exec(ctx, `UPDATE sys_privilege_sets SET bulk_export = ?, bulk_import = ?, fmrest = ?
			WHERE id = ?`, caps.bulkExport, caps.bulkImport, caps.fmrest, c.id); err != nil {
			return fmt.Errorf("failed updating privilege set %s: %w", c.name, err)
		}
		if err := st.bumpRevision(ctx, c.id, now); err != nil {
			return err
		}
	}
	return nil
}
