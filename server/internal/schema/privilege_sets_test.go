package schema_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/file4base/file4base-app/server/internal/dbal"
	"github.com/file4base/file4base-app/server/internal/schema"
	"github.com/file4base/file4base-app/server/internal/testdb"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

// privilegeSetsDriver gives the test a database of its own, created for this
// test and dropped after it. Other packages run against the shared scratch
// database at the same time, and they convert accounts too, so the test's
// accounts must not live there. It skips the test when no server is reachable.
func privilegeSetsDriver(t *testing.T) (dbal.DatabaseDriver, context.Context) {
	t.Helper()
	mgr, err := dbal.NewMultiDatabaseManager(testdb.Engine(), testdb.AdminDSN())
	if err != nil {
		testdb.Unavailable(t, "database not available:", err)
		return nil, nil
	}
	t.Cleanup(func() { _ = mgr.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	t.Cleanup(cancel)
	if err := mgr.Ping(ctx); err != nil {
		testdb.Unavailable(t, "database ping failed:", err)
		return nil, nil
	}
	name := fmt.Sprintf("f4b_ps_%d", time.Now().UnixNano())
	require.NoError(t, mgr.CreateDatabase(ctx, name))
	t.Cleanup(func() { _ = mgr.DropDatabase(context.Background(), name) })
	driver, err := mgr.DriverFor(ctx, name)
	require.NoError(t, err)
	t.Cleanup(func() { _ = driver.Close() })
	return driver, ctx
}

// bindFor writes ? as the engine's placeholders.
func bindFor(driver dbal.DatabaseDriver, q string) string {
	if driver.Dialect().Engine() != dbal.EnginePostgres {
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

func execSQL(t *testing.T, driver dbal.DatabaseDriver, q string, args ...any) {
	t.Helper()
	_, err := driver.DB().ExecContext(context.Background(), bindFor(driver, q), args...)
	require.NoError(t, err, q)
}

func queryString(t *testing.T, driver dbal.DatabaseDriver, q string, args ...any) string {
	t.Helper()
	var s string
	require.NoError(t, driver.DB().QueryRowContext(context.Background(), bindFor(driver, q), args...).Scan(&s), q)
	return s
}

// tableGrant is the table access a row gives an account, with the explicit
// permission when it is read-write (nil when there is none).
type tableGrant struct {
	level string
	tp    *schema.UserTablePermission
}

// rights are the record privileges a table gives: the spec's view, edit and
// delete, and create.
type rights struct {
	view, edit, delete string
	create             bool
}

// expectedRights is what the data routes allow for an account, given the
// level TableAccess answers and its explicit table row (nil when there is none).
func expectedRights(level string, tp *schema.UserTablePermission) rights {
	switch level {
	case schema.AccessReadWrite:
		if tp == nil {
			return rights{"yes", "yes", "yes", true}
		}
		return rights{"yes", yesNo(tp.CanEdit), yesNo(tp.CanDelete), tp.CanCreate}
	case schema.AccessReadOnly:
		return rights{"yes", "no", "no", false}
	default:
		return rights{"no", "no", "no", false}
	}
}

func yesNo(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}

// setRights is what the set gives for a table: its table override, else the
// set's records_default.
func setRights(t *testing.T, driver dbal.DatabaseDriver, setID, tableID string) rights {
	t.Helper()
	var r rights
	err := driver.DB().QueryRowContext(context.Background(), bindFor(driver,
		`SELECT view_access, edit_access, delete_access, create_access FROM sys_privilege_set_tables WHERE set_id = ? AND table_id = ?`),
		setID, tableID).Scan(&r.view, &r.edit, &r.delete, &r.create)
	if err == nil {
		return r
	}
	require.True(t, errors.Is(err, sql.ErrNoRows), "reading a table override: %v", err)
	switch queryString(t, driver, `SELECT records_default FROM sys_privilege_sets WHERE id = ?`, setID) {
	case schema.AccessReadWrite:
		return rights{"yes", "yes", "yes", true}
	case schema.AccessReadOnly:
		return rights{"yes", "no", "no", false}
	default:
		return rights{"no", "no", "no", false}
	}
}

// layoutAccess is a layout's level and the level of its records, as the set
// gives them: its layout override, else the set's defaults.
type layoutAccess struct {
	layout, records string
}

// expectedLayoutAccess is what LayoutAccess governs, in the set's values: a
// layout with no access is no_access, a read-only layout views its records,
// and a read-write layout changes them. LayoutAccess says nothing of a layout's
// design, so a read-write layout leaves the layout column unchecked (""): the
// set's layouts default decides it (view only for Users, modifiable for
// Administrators).
func expectedLayoutAccess(level string) layoutAccess {
	switch level {
	case schema.AccessNone:
		return layoutAccess{"no_access", "view_only"}
	case schema.AccessReadOnly:
		return layoutAccess{"view_only", "view_only"}
	default:
		return layoutAccess{"", "modifiable"}
	}
}

func setLayoutAccess(t *testing.T, driver dbal.DatabaseDriver, setID, layoutID string) layoutAccess {
	t.Helper()
	var a layoutAccess
	err := driver.DB().QueryRowContext(context.Background(), bindFor(driver,
		`SELECT layout_access, records_access FROM sys_privilege_set_layouts WHERE set_id = ? AND layout_id = ?`),
		setID, layoutID).Scan(&a.layout, &a.records)
	if err == nil {
		return a
	}
	require.True(t, errors.Is(err, sql.ErrNoRows), "reading a layout override: %v", err)
	var def layoutAccess
	require.NoError(t, driver.DB().QueryRowContext(context.Background(), bindFor(driver,
		`SELECT layouts_default, layout_records_default FROM sys_privilege_sets WHERE id = ?`), setID).Scan(&def.layout, &def.records))
	return def
}

// TestPrivilegeSetsUpgradeKeepsEveryAccountsAccess converts accounts that
// predate privilege sets, each with the rows that shape its access, and checks
// that the sets answer every table and layout as today's rows do. A second run
// changes nothing.
func TestPrivilegeSetsUpgradeKeepsEveryAccountsAccess(t *testing.T) {
	driver, ctx := privilegeSetsDriver(t)
	if driver == nil {
		return
	}
	svc := schema.NewService(driver)
	require.NoError(t, svc.EnsureSystemTables(ctx))

	stamp := time.Now().UnixNano()

	// Sets this test's accounts get on conversion. Removed last, and only
	// while no account uses them: a shared set, such as Users, stays.
	var usedSets []string
	t.Cleanup(func() {
		for _, id := range usedSets {
			_, _ = driver.DB().ExecContext(context.Background(), bindFor(driver,
				`DELETE FROM sys_privilege_sets WHERE id = ? AND NOT EXISTS (SELECT 1 FROM sys_users WHERE privilege_set_id = ?)`),
				id, id)
		}
	})

	staffName := fmt.Sprintf("ps_staff_%d", stamp)
	ordersName := fmt.Sprintf("ps_orders_%d", stamp)
	staff, err := svc.CreateTable(ctx, staffName, staffName)
	require.NoError(t, err)
	t.Cleanup(func() { _ = svc.DeleteTable(context.Background(), staff.ID) })
	orders, err := svc.CreateTable(ctx, ordersName, ordersName)
	require.NoError(t, err)
	t.Cleanup(func() { _ = svc.DeleteTable(context.Background(), orders.ID) })

	occurrences, err := svc.ListTableOccurrences(ctx)
	require.NoError(t, err)
	occurrenceOf := func(tableID string) string {
		for _, o := range occurrences {
			if o.BaseTableID == tableID {
				return o.ID
			}
		}
		return ""
	}
	require.NotEmpty(t, occurrenceOf(staff.ID))
	require.NotEmpty(t, occurrenceOf(orders.ID))
	staffLayout, err := svc.CreateLayout(ctx, fmt.Sprintf("ps_staff_layout_%d", stamp), occurrenceOf(staff.ID), []byte(`{"objects":[]}`))
	require.NoError(t, err)
	ordersLayout, err := svc.CreateLayout(ctx, fmt.Sprintf("ps_orders_layout_%d", stamp), occurrenceOf(orders.ID), []byte(`{"objects":[]}`))
	require.NoError(t, err)

	seq := 0
	accounts := map[string]string{}
	newAccount := func(label, role string) string {
		seq++
		u, err := svc.CreateUser(ctx, fmt.Sprintf("ps_%d_%d", stamp, seq), "password-123", role)
		require.NoError(t, err)
		accounts[label] = u.ID
		// An account that predates privilege sets has none yet.
		execSQL(t, driver, `UPDATE sys_users SET privilege_set_id = NULL WHERE id = ?`, u.ID)
		return u.ID
	}
	t.Cleanup(func() {
		for _, id := range accounts {
			_, _ = driver.DB().ExecContext(context.Background(), bindFor(driver, `DELETE FROM sys_users WHERE id = ?`), id)
		}
	})
	// The rows the test grants, as they stand today: the sets must answer what
	// they say.
	tableRows := map[string]map[string]tableGrant{}
	layoutRows := map[string]map[string]string{}
	grantTable := func(user, table, level string, create, edit, del bool) {
		execSQL(t, driver, `INSERT INTO sys_table_permissions (id, user_id, table_name, access_level, can_create, can_edit, can_delete, can_modify_schema, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, FALSE, ?)`, uuid.NewString(), user, table, level, create, edit, del, time.Now().UTC())
		if tableRows[user] == nil {
			tableRows[user] = map[string]tableGrant{}
		}
		tg := tableGrant{level: level}
		if level == schema.AccessReadWrite {
			tg.tp = &schema.UserTablePermission{CanCreate: create, CanEdit: edit, CanDelete: del}
		}
		tableRows[user][table] = tg
	}
	grantLayout := func(user, layout, level string) {
		execSQL(t, driver, `INSERT INTO sys_user_permissions (id, user_id, layout_id, access_level, created_at) VALUES (?, ?, ?, ?, ?)`,
			uuid.NewString(), user, layout, level, time.Now().UTC())
		if layoutRows[user] == nil {
			layoutRows[user] = map[string]string{}
		}
		layoutRows[user][layout] = level
	}
	// wantTable is the table access the rows give: the table row, else the
	// layout row on the table (no row is read-write). A read-write row with no
	// right is read-only.
	wantTable := func(user, table, layout string) tableGrant {
		if g, ok := tableRows[user][table]; ok {
			if g.tp != nil && !g.tp.CanCreate && !g.tp.CanEdit && !g.tp.CanDelete {
				return tableGrant{level: schema.AccessReadOnly}
			}
			return g
		}
		if l, ok := layoutRows[user][layout]; ok {
			return tableGrant{level: l}
		}
		return tableGrant{level: schema.AccessReadWrite}
	}
	// wantLayout is the layout access the rows give: the row, else read-write.
	wantLayout := func(user, layout string) string {
		if l, ok := layoutRows[user][layout]; ok {
			return l
		}
		return schema.AccessReadWrite
	}

	newAccount("plain", "user")
	newAccount("plainToo", "user")
	newAccount("readOnly", "user")
	newAccount("createOnly", "user")
	newAccount("flagsOff", "user")
	newAccount("layoutNone", "user")
	newAccount("layoutReadOnly", "user")
	newAccount("explicitOrders", "user")
	newAccount("admin", "admin")
	newAccount("adminRows", "admin")
	newAccount("ownerRows", "owner")
	newAccount("owner", "owner")

	grantTable(accounts["readOnly"], staffName, "read_only", false, false, false)
	grantTable(accounts["adminRows"], staffName, "read_only", false, false, false)
	grantTable(accounts["ownerRows"], staffName, "read_only", false, false, false)
	grantTable(accounts["createOnly"], staffName, "read_write", true, false, false)
	grantTable(accounts["flagsOff"], staffName, "read_write", false, false, false)
	grantLayout(accounts["layoutNone"], staffLayout.ID, "none")
	grantLayout(accounts["layoutReadOnly"], staffLayout.ID, "read_only")
	grantTable(accounts["explicitOrders"], ordersName, "read_write", true, true, true)
	grantLayout(accounts["explicitOrders"], ordersLayout.ID, "read_only")

	require.NoError(t, svc.EnsureSystemTables(ctx))

	setOf := func(user string) string {
		return queryString(t, driver, `SELECT privilege_set_id FROM sys_users WHERE id = ?`, user)
	}
	nameOf := func(setID string) string {
		return queryString(t, driver, `SELECT name FROM sys_privilege_sets WHERE id = ?`, setID)
	}
	for _, id := range accounts {
		usedSets = append(usedSets, setOf(id))
	}

	require.Equal(t, "Users", nameOf(setOf(accounts["plain"])))
	require.Equal(t, setOf(accounts["plain"]), setOf(accounts["plainToo"]), "accounts with no rows share a set")
	require.NotEqual(t, setOf(accounts["plain"]), setOf(accounts["readOnly"]))
	require.Equal(t, "Administrators", nameOf(setOf(accounts["admin"])))
	require.Equal(t, "[Full Access]", nameOf(setOf(accounts["owner"])))

	for label, user := range accounts {
		for _, table := range []struct{ name, id, layout string }{
			{staffName, staff.ID, staffLayout.ID}, {ordersName, orders.ID, ordersLayout.ID},
		} {
			want := wantTable(user, table.name, table.layout)
			level, err := svc.TableAccess(ctx, user, table.name)
			require.NoError(t, err)
			require.Equal(t, want.level, level, "%s on %s: the set's table access", label, table.name)
			require.Equal(t, expectedRights(want.level, want.tp), setRights(t, driver, setOf(user), table.id),
				"%s on %s (today %s)", label, table.name, want.level)
		}
		for _, layout := range []string{staffLayout.ID, ordersLayout.ID} {
			level, err := svc.LayoutAccess(ctx, user, layout)
			require.NoError(t, err)
			require.Equal(t, wantLayout(user, layout), level, "%s on layout %s: the set's layout access", label, layout)
			want, got := expectedLayoutAccess(level), setLayoutAccess(t, driver, setOf(user), layout)
			if want.layout != "" {
				require.Equal(t, want.layout, got.layout, "%s on layout %s (today %s)", label, layout, level)
			}
			require.Equal(t, want.records, got.records, "%s on layout %s records (today %s)", label, layout, level)
		}
	}

	// A second run changes no account's set and creates no set.
	before := map[string]string{}
	for label, user := range accounts {
		before[label] = setOf(user)
	}
	setCount := queryString(t, driver, `SELECT COUNT(*) FROM sys_privilege_sets`)
	require.NoError(t, svc.EnsureSystemTables(ctx))
	for label, user := range accounts {
		require.Equal(t, before[label], setOf(user), label)
	}
	require.Equal(t, setCount, queryString(t, driver, `SELECT COUNT(*) FROM sys_privilege_sets`))

	// A row written outside the API changes neither the set nor the access the
	// set gives: the set answers, and the routes that write rows keep it in step
	// (TestPrivilegeSetsFollowTheRowWrites).
	setBefore := setOf(accounts["plain"])
	grantTable(accounts["plain"], staffName, "read_only", false, false, false)
	level, err := svc.TableAccess(ctx, accounts["plain"], staffName)
	require.NoError(t, err)
	require.Equal(t, schema.AccessReadWrite, level)
	require.Equal(t, setBefore, setOf(accounts["plain"]))
}

// TestPrivilegeSetsFollowTheRowWrites checks that the rows the existing routes
// write give the account a set with the same answers (3.2). An account that
// shares its set with others leaves them on it, and a set nobody uses goes.
func TestPrivilegeSetsFollowTheRowWrites(t *testing.T) {
	driver, ctx := privilegeSetsDriver(t)
	if driver == nil {
		return
	}
	svc := schema.NewService(driver)
	require.NoError(t, svc.EnsureSystemTables(ctx))

	stamp := time.Now().UnixNano()
	tableName := fmt.Sprintf("pw_tbl_%d", stamp)
	tbl, err := svc.CreateTable(ctx, tableName, tableName)
	require.NoError(t, err)
	occurrences, err := svc.ListTableOccurrences(ctx)
	require.NoError(t, err)
	var occurrenceID string
	for _, o := range occurrences {
		if o.BaseTableID == tbl.ID {
			occurrenceID = o.ID
		}
	}
	require.NotEmpty(t, occurrenceID)
	layout, err := svc.CreateLayout(ctx, fmt.Sprintf("pw_layout_%d", stamp), occurrenceID, []byte(`{"objects":[]}`))
	require.NoError(t, err)

	newUser := func(label, role string) string {
		u, err := svc.CreateUser(ctx, fmt.Sprintf("pw_%s_%d", label, stamp), "password-123", role)
		require.NoError(t, err)
		return u.ID
	}
	a := newUser("a", "user")
	b := newUser("b", "user")
	c := newUser("c", "user")
	setOf := func(user string) string {
		return queryString(t, driver, `SELECT privilege_set_id FROM sys_users WHERE id = ?`, user)
	}
	setCount := func() string {
		return queryString(t, driver, `SELECT COUNT(*) FROM sys_privilege_sets`)
	}
	sameAnswers := func(label, user, wantTable, wantLayout string) {
		t.Helper()
		table, err := svc.TableAccess(ctx, user, tableName)
		require.NoError(t, err)
		require.Equal(t, wantTable, table, "%s: table", label)
		lay, err := svc.LayoutAccess(ctx, user, layout.ID)
		require.NoError(t, err)
		require.Equal(t, wantLayout, lay, "%s: layout", label)
	}

	require.Equal(t, setOf(a), setOf(b), "accounts with no rows share a set")
	sets := setCount()

	// A row gives A a set of its own; B keeps the set they shared.
	require.NoError(t, svc.SetUserTablePermissions(ctx, a, []schema.UserTablePermission{
		{TableName: tableName, AccessLevel: schema.AccessReadOnly},
	}))
	require.NoError(t, svc.SetUserPermissions(ctx, a, []schema.UserLayoutPermission{
		{LayoutID: layout.ID, AccessLevel: schema.AccessNone},
	}))
	sameAnswers("A with rows", a, schema.AccessReadOnly, schema.AccessNone)
	require.NotEqual(t, setOf(a), setOf(b))
	sameAnswers("B beside A", b, schema.AccessReadWrite, schema.AccessReadWrite)

	// Without rows A has its role's set again, and the set it had is gone.
	require.NoError(t, svc.SetUserTablePermissions(ctx, a, nil))
	require.NoError(t, svc.SetUserPermissions(ctx, a, nil))
	require.Equal(t, setOf(b), setOf(a))
	require.Equal(t, sets, setCount())
	sameAnswers("A without rows", a, schema.AccessReadWrite, schema.AccessReadWrite)

	// C has a row and is promoted: the row keeps its answer under the new role.
	require.NoError(t, svc.SetUserTablePermissions(ctx, c, []schema.UserTablePermission{
		{TableName: tableName, AccessLevel: schema.AccessReadOnly},
	}))
	require.NoError(t, svc.UpdateUser(ctx, c, "", "admin"))
	sameAnswers("C promoted to admin", c, schema.AccessReadOnly, schema.AccessReadWrite)
	require.True(t, strings.HasPrefix(queryString(t, driver, `SELECT name FROM sys_privilege_sets WHERE id = ?`, setOf(c)), "Administrators"))
}
