package schema_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/file4base/file4base-app/server/internal/dbal"
	"github.com/file4base/file4base-app/server/internal/schema"
	"github.com/stretchr/testify/require"
)

func psString(s string) *string { return &s }
func psBool(b bool) *bool       { return &b }

// psFixture is a database with an owner, an admin and a user account, and a
// table to override.
type psFixture struct {
	driver                   dbal.DatabaseDriver
	svc                      *schema.Service
	ctx                      context.Context
	stamp                    int64
	ownerID, adminID, userID string
	tableID                  string
}

// newPSFixture gives a fixture, or nil when no database server is reachable.
func newPSFixture(t *testing.T) *psFixture {
	t.Helper()
	driver, ctx := privilegeSetsDriver(t)
	if driver == nil {
		return nil
	}
	svc := schema.NewService(driver)
	require.NoError(t, svc.EnsureSystemTables(ctx))
	stamp := time.Now().UnixNano()
	mk := func(label, role string) string {
		u, err := svc.CreateUser(ctx, fmt.Sprintf("ps_%s_%d", label, stamp), "password-123", role)
		require.NoError(t, err)
		return u.ID
	}
	f := &psFixture{driver: driver, svc: svc, ctx: ctx, stamp: stamp}
	f.ownerID = mk("owner", "owner")
	f.adminID = mk("admin", "admin")
	f.userID = mk("user", "user")
	tableName := fmt.Sprintf("ps_tbl_%d", stamp)
	tbl, err := svc.CreateTable(ctx, tableName, tableName)
	require.NoError(t, err)
	f.tableID = tbl.ID
	return f
}

func (f *psFixture) owner() schema.PrivilegeSetActor {
	return schema.PrivilegeSetActor{UserID: f.ownerID, Full: true}
}

func (f *psFixture) admin() schema.PrivilegeSetActor {
	return schema.PrivilegeSetActor{UserID: f.adminID}
}

func (f *psFixture) user() schema.PrivilegeSetActor {
	return schema.PrivilegeSetActor{UserID: f.userID}
}

// setNamed finds a set by name in the list the actor sees.
func (f *psFixture) setNamed(t *testing.T, actor schema.PrivilegeSetActor, name string) schema.PrivilegeSet {
	t.Helper()
	list, err := f.svc.ListPrivilegeSets(f.ctx, actor)
	require.NoError(t, err)
	for _, s := range list {
		if s.Name == name {
			return s.PrivilegeSet
		}
	}
	t.Fatalf("no privilege set named %s", name)
	return schema.PrivilegeSet{}
}

// fullAccounts lists the accounts whose set is [Full Access]-like (full_access).
func (f *psFixture) fullAccounts(t *testing.T) []string {
	t.Helper()
	rows, err := f.driver.DB().QueryContext(f.ctx, bindFor(f.driver,
		`SELECT u.id FROM sys_users u JOIN sys_privilege_sets p ON p.id = u.privilege_set_id WHERE p.full_access = ? ORDER BY u.username`), true)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	var ids []string
	for rows.Next() {
		var id string
		require.NoError(t, rows.Scan(&id))
		ids = append(ids, id)
	}
	require.NoError(t, rows.Err())
	return ids
}

func TestPrivilegeSetsManageSets(t *testing.T) {
	f := newPSFixture(t)
	if f == nil {
		return
	}
	owner := f.owner()

	sales, err := f.svc.CreatePrivilegeSet(f.ctx, owner, schema.PrivilegeSetChanges{
		Name: psString("Sales"), RecordsDefault: psString("read_only"), BulkExport: psBool(true),
	})
	require.NoError(t, err)
	require.Equal(t, 1, sales.Revision)
	require.Equal(t, "none", sales.ManageAccounts, "a set takes the most restrictive value of what is left out")
	require.Equal(t, "read_only", sales.RecordsDefault)

	_, err = f.svc.CreatePrivilegeSet(f.ctx, owner, schema.PrivilegeSetChanges{Name: psString("sales")})
	require.ErrorIs(t, err, schema.ErrPrivilegeSetNameTaken)
	_, err = f.svc.CreatePrivilegeSet(f.ctx, owner, schema.PrivilegeSetChanges{Name: psString("Bad"), RecordsDefault: psString("everything")})
	require.ErrorIs(t, err, schema.ErrPrivilegeSetInvalid)
	_, err = f.svc.CreatePrivilegeSet(f.ctx, owner, schema.PrivilegeSetChanges{Name: psString("Full"), ManageAccounts: psString("full")})
	require.ErrorIs(t, err, schema.ErrPrivilegeSetInvalid, "manage_accounts full needs [Full Access]")
	_, err = f.svc.CreatePrivilegeSet(f.ctx, owner, schema.PrivilegeSetChanges{Name: psString("Layouts"), LayoutsDefault: psString("modifiable")})
	require.ErrorIs(t, err, schema.ErrPrivilegeSetInvalid, "a modifiable layout needs design")

	patched, err := f.svc.UpdatePrivilegeSet(f.ctx, owner, sales.ID, schema.PrivilegeSetChanges{Description: psString("Sales staff")})
	require.NoError(t, err)
	require.Equal(t, 2, patched.Revision)
	require.Equal(t, "read_only", patched.RecordsDefault, "a setting left out keeps its value")

	full := f.setNamed(t, owner, "[Full Access]")
	_, err = f.svc.UpdatePrivilegeSet(f.ctx, owner, full.ID, schema.PrivilegeSetChanges{Description: psString("changed")})
	require.ErrorIs(t, err, schema.ErrPrivilegeSetBuiltIn)
	require.ErrorIs(t, f.svc.DeletePrivilegeSet(f.ctx, owner, full.ID), schema.ErrPrivilegeSetBuiltIn)

	copied, err := f.svc.DuplicatePrivilegeSet(f.ctx, owner, sales.ID)
	require.NoError(t, err)
	require.Equal(t, "Sales 2", copied.Name)
	require.Equal(t, "read_only", copied.RecordsDefault)
	require.Equal(t, 1, copied.Revision)

	// A copy of [Full Access] is a set with design, not a second full access.
	copyFull, err := f.svc.DuplicatePrivilegeSet(f.ctx, owner, full.ID)
	require.NoError(t, err)
	require.False(t, copyFull.FullAccess)
	require.True(t, copyFull.Design)
	require.Equal(t, "limited", copyFull.ManageAccounts)

	require.NoError(t, f.svc.DeletePrivilegeSet(f.ctx, owner, copied.ID))
}

func TestPrivilegeSetsAssignAndDelete(t *testing.T) {
	f := newPSFixture(t)
	if f == nil {
		return
	}
	owner := f.owner()
	sales, err := f.svc.CreatePrivilegeSet(f.ctx, owner, schema.PrivilegeSetChanges{Name: psString("Sales")})
	require.NoError(t, err)

	require.NoError(t, f.svc.AssignPrivilegeSet(f.ctx, owner, f.userID, sales.ID))
	list, err := f.svc.ListPrivilegeSets(f.ctx, owner)
	require.NoError(t, err)
	for _, s := range list {
		if s.ID == sales.ID {
			require.Equal(t, 1, s.Accounts)
		}
	}

	err = f.svc.DeletePrivilegeSet(f.ctx, owner, sales.ID)
	var inUse *schema.PrivilegeSetInUseError
	require.ErrorAs(t, err, &inUse)
	require.ErrorIs(t, err, schema.ErrPrivilegeSetInUse)
	require.Equal(t, []string{fmt.Sprintf("ps_user_%d", f.stamp)}, inUse.Accounts)

	users := f.setNamed(t, owner, "Users")
	require.NoError(t, f.svc.AssignPrivilegeSet(f.ctx, owner, f.userID, users.ID))
	require.NoError(t, f.svc.DeletePrivilegeSet(f.ctx, owner, sales.ID))

	require.ErrorIs(t, f.svc.AssignPrivilegeSet(f.ctx, owner, f.userID, "missing-set"), schema.ErrPrivilegeSetNotFound)
	require.ErrorIs(t, f.svc.AssignPrivilegeSet(f.ctx, owner, "missing-account", users.ID), schema.ErrPrivilegeAccountNotFound)
}

func TestPrivilegeSetsDelegationStaysWithinTheActorsSet(t *testing.T) {
	f := newPSFixture(t)
	if f == nil {
		return
	}
	owner, admin := f.owner(), f.admin()

	clerk, err := f.svc.CreatePrivilegeSet(f.ctx, owner, schema.PrivilegeSetChanges{Name: psString("Clerk"), RecordsDefault: psString("read_only")})
	require.NoError(t, err)
	// The admin's set designs and manages accounts, and reads and writes records.
	_, err = f.svc.CreatePrivilegeSet(f.ctx, admin, schema.PrivilegeSetChanges{Name: psString("Helpers"), RecordsDefault: psString("read_write"), ManageAccounts: psString("limited")})
	require.NoError(t, err)

	// A set that manages accounts without design, reading records only.
	desk, err := f.svc.CreatePrivilegeSet(f.ctx, owner, schema.PrivilegeSetChanges{Name: psString("Desk"), ManageAccounts: psString("limited"), RecordsDefault: psString("read_only")})
	require.NoError(t, err)
	require.NoError(t, f.svc.AssignPrivilegeSet(f.ctx, owner, f.userID, desk.ID))
	deskActor := f.user()

	_, err = f.svc.CreatePrivilegeSet(f.ctx, deskActor, schema.PrivilegeSetChanges{Name: psString("Too Much"), RecordsDefault: psString("read_write")})
	require.ErrorIs(t, err, schema.ErrPrivilegeSetForbidden)
	_, err = f.svc.CreatePrivilegeSet(f.ctx, deskActor, schema.PrivilegeSetChanges{Name: psString("Designs"), Design: psBool(true)})
	require.ErrorIs(t, err, schema.ErrPrivilegeSetForbidden)
	_, err = f.svc.CreatePrivilegeSet(f.ctx, deskActor, schema.PrivilegeSetChanges{Name: psString("Reads"), RecordsDefault: psString("read_only")})
	require.NoError(t, err)

	// An account never changes its own set, nor assigns itself.
	_, err = f.svc.UpdatePrivilegeSet(f.ctx, deskActor, desk.ID, schema.PrivilegeSetChanges{Description: psString("mine")})
	require.ErrorIs(t, err, schema.ErrPrivilegeSetForbidden)
	require.ErrorIs(t, f.svc.AssignPrivilegeSet(f.ctx, deskActor, f.userID, clerk.ID), schema.ErrPrivilegeSetForbidden)

	// A delegating account cannot move an account whose set is more than its own:
	// the admin holds Administrators, which the desk does not, and the owner holds
	// [Full Access].
	require.ErrorIs(t, f.svc.AssignPrivilegeSet(f.ctx, deskActor, f.adminID, clerk.ID), schema.ErrPrivilegeSetForbidden)
	require.ErrorIs(t, f.svc.AssignPrivilegeSet(f.ctx, admin, f.ownerID, clerk.ID), schema.ErrPrivilegeSetForbidden)
	require.ErrorIs(t, f.svc.AssignPrivilegeSet(f.ctx, admin, f.adminID, clerk.ID), schema.ErrPrivilegeSetForbidden)

	// The admin may write table overrides within its own set, but not layout ones.
	require.NoError(t, f.svc.ReplacePrivilegeSetTables(f.ctx, admin, clerk.ID, []schema.PrivilegeSetTableRule{
		{TableID: f.tableID, View: "yes", Edit: "no", Delete: "no", FieldsDefault: "modifiable"},
	}))
	require.ErrorIs(t, f.svc.ReplacePrivilegeSetLayouts(f.ctx, admin, clerk.ID, []schema.PrivilegeSetLayoutRule{
		{LayoutID: "any", Layout: "view_only", Records: "view_only"},
	}), schema.ErrPrivilegeSetForbidden)
	// The desk may not give more table access than it has.
	require.ErrorIs(t, f.svc.ReplacePrivilegeSetTables(f.ctx, deskActor, clerk.ID, []schema.PrivilegeSetTableRule{
		{TableID: f.tableID, View: "yes", Edit: "yes", Delete: "no", FieldsDefault: "modifiable"},
	}), schema.ErrPrivilegeSetForbidden)

	// Reading: an admin may read the sets, an account that neither designs nor
	// manages accounts may not.
	_, err = f.svc.ListPrivilegeSets(f.ctx, admin)
	require.NoError(t, err)
	_, err = f.svc.ListPrivilegeSets(f.ctx, f.user())
	require.NoError(t, err, "the desk manages accounts, so it may read")

	// The admin may not edit its own set.
	administrators := f.setNamed(t, owner, "Administrators")
	_, err = f.svc.UpdatePrivilegeSet(f.ctx, admin, administrators.ID, schema.PrivilegeSetChanges{Description: psString("mine")})
	require.ErrorIs(t, err, schema.ErrPrivilegeSetForbidden)
}

func TestPrivilegeSetsRulesAreChecked(t *testing.T) {
	f := newPSFixture(t)
	if f == nil {
		return
	}
	owner := f.owner()

	designers, err := f.svc.CreatePrivilegeSet(f.ctx, owner, schema.PrivilegeSetChanges{
		Name: psString("Designers"), Design: psBool(true), LayoutsDefault: psString("modifiable"), ScriptsDefault: psString("modifiable"),
	})
	require.NoError(t, err)
	require.ErrorIs(t, f.svc.ReplacePrivilegeSetTables(f.ctx, owner, designers.ID, []schema.PrivilegeSetTableRule{
		{TableID: f.tableID, View: "limited", Edit: "yes", Delete: "no", FieldsDefault: "modifiable"},
	}), schema.ErrPrivilegeSetReserved, "record access by calculation is reserved (2.2)")
	require.ErrorIs(t, f.svc.ReplacePrivilegeSetScripts(f.ctx, owner, designers.ID, []schema.PrivilegeSetScriptRule{
		{ScriptID: "s1", Access: "executable", FullAccess: true},
	}), schema.ErrPrivilegeSetReserved)
	require.NoError(t, f.svc.ReplacePrivilegeSetLayouts(f.ctx, owner, designers.ID, []schema.PrivilegeSetLayoutRule{
		{LayoutID: "l1", Layout: "modifiable", Records: "modifiable"},
	}))

	plain, err := f.svc.CreatePrivilegeSet(f.ctx, owner, schema.PrivilegeSetChanges{Name: psString("Plain")})
	require.NoError(t, err)
	require.ErrorIs(t, f.svc.ReplacePrivilegeSetLayouts(f.ctx, owner, plain.ID, []schema.PrivilegeSetLayoutRule{
		{LayoutID: "l1", Layout: "modifiable", Records: "modifiable"},
	}), schema.ErrPrivilegeSetInvalid, "a modifiable layout needs design")
	require.ErrorIs(t, f.svc.ReplacePrivilegeSetTables(f.ctx, owner, plain.ID, []schema.PrivilegeSetTableRule{
		{TableID: f.tableID, View: "yes", Edit: "yes", Delete: "yes", FieldsDefault: "modifiable"},
		{TableID: f.tableID, View: "no", Edit: "no", Delete: "no", FieldsDefault: "modifiable"},
	}), schema.ErrPrivilegeSetInvalid, "a table listed twice is refused")

	require.NoError(t, f.svc.ReplacePrivilegeSetTables(f.ctx, owner, plain.ID, []schema.PrivilegeSetTableRule{
		{TableID: f.tableID, View: "yes", Edit: "no", Delete: "no", Create: false, FieldsDefault: "view_only"},
	}))
	rules, err := f.svc.GetPrivilegeSetRules(f.ctx, owner, plain.ID)
	require.NoError(t, err)
	require.Len(t, rules.Tables, 1)
	require.Equal(t, "no", rules.Tables[0].Edit)
	require.Equal(t, "view_only", rules.Tables[0].FieldsDefault)

	after, err := f.svc.GetPrivilegeSet(f.ctx, owner, plain.ID)
	require.NoError(t, err)
	require.Equal(t, 2, after.Revision, "a change to the overrides counts as a change to the set (2.1)")

	full := f.setNamed(t, owner, "[Full Access]")
	require.ErrorIs(t, f.svc.ReplacePrivilegeSetTables(f.ctx, owner, full.ID, nil), schema.ErrPrivilegeSetBuiltIn)
}

func TestPrivilegeSetsKeepAnOwner(t *testing.T) {
	f := newPSFixture(t)
	if f == nil {
		return
	}
	owner := f.owner()
	users := f.setNamed(t, owner, "Users")

	full := f.fullAccounts(t)
	require.NotEmpty(t, full)
	for _, id := range full[:len(full)-1] {
		require.NoError(t, f.svc.AssignPrivilegeSet(f.ctx, owner, id, users.ID))
	}
	require.ErrorIs(t, f.svc.AssignPrivilegeSet(f.ctx, owner, full[len(full)-1], users.ID), schema.ErrPrivilegeSetLastOwner)
}
