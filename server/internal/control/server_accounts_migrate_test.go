package control

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"
)

// writeLegacyStore writes a control store in a shape of the unreleased
// #187/#189/#190 versions: accounts keyed by name_key with super_owner,
// all_databases and, from #189 on, a role, an id and a revision.
func writeLegacyStore(t *testing.T, withRoleAndID bool) string {
	t.Helper()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "legacy.db")
	db, err := sql.Open("sqlite", path)
	require.NoError(t, err)
	defer db.Close()
	hash, err := bcrypt.GenerateFromPassword([]byte("legacy-pass-1"), bcrypt.MinCost)
	require.NoError(t, err)
	extra, extraCols, extraVals := "", "", func(role, id string) string { return "" }
	if withRoleAndID {
		extra = `, role TEXT NOT NULL DEFAULT 'user', id TEXT, revision INTEGER NOT NULL DEFAULT 0`
		extraCols = ", role, id, revision"
		extraVals = func(role, id string) string { return ", '" + role + "', '" + id + "', 3" }
	}
	stmts := []string{
		`CREATE TABLE server_accounts (
			name_key TEXT PRIMARY KEY, name TEXT NOT NULL, password_hash TEXT NOT NULL,
			is_active INTEGER NOT NULL DEFAULT 1, super_owner INTEGER NOT NULL DEFAULT 0,
			all_databases INTEGER NOT NULL DEFAULT 0, updated_at TEXT NOT NULL` + extra + `)`,
		`CREATE TABLE server_account_databases (
			name_key TEXT NOT NULL REFERENCES server_accounts(name_key) ON DELETE CASCADE,
			database_name TEXT NOT NULL, PRIMARY KEY (name_key, database_name))`,
		`CREATE TABLE projects (
			database_name TEXT PRIMARY KEY, project_name TEXT NOT NULL, engine TEXT NOT NULL DEFAULT 'postgres',
			design_locked INTEGER NOT NULL DEFAULT 0, file_options_json TEXT NOT NULL DEFAULT '{}',
			page_setup_json TEXT NOT NULL DEFAULT '{}', updated_at TEXT NOT NULL)`,
		`INSERT INTO projects (database_name, project_name, updated_at) VALUES
			('sales', 'Sales', '2026-11-25T00:00:00Z'), ('hr', 'HR', '2026-11-25T00:00:00Z')`,
	}
	rows := []struct {
		key, name, role, id string
		super, all, active  int
	}{
		{"root", "Root", "owner", "11111111111111111111111111111111", 1, 1, 1},
		{"dev", "Dev", "admin", "22222222222222222222222222222222", 0, 0, 1},
		{"clerk", "Clerk", "user", "33333333333333333333333333333333", 0, 0, 0},
		{"odd", "Odd", "auditor", "44444444444444444444444444444444", 0, 0, 1},
	}
	for _, r := range rows {
		stmts = append(stmts, `INSERT INTO server_accounts (name_key, name, password_hash, is_active, super_owner, all_databases, updated_at`+
			extraCols+`) VALUES ('`+r.key+`', '`+r.name+`', '`+string(hash)+`', `+itoa(r.active)+`, `+itoa(r.super)+`, `+itoa(r.all)+
			`, '2026-11-25T00:00:00Z'`+extraVals(r.role, r.id)+`)`)
	}
	stmts = append(stmts,
		`INSERT INTO server_account_databases VALUES ('dev', 'sales'), ('dev', 'hr'), ('clerk', 'sales'),
			('clerk', '*'), ('clerk', 'gone'), ('odd', 'sales')`)
	for _, stmt := range stmts {
		_, err := db.ExecContext(ctx, stmt)
		require.NoError(t, err, stmt)
	}
	return path
}

func itoa(n int) string { return string(rune('0' + n)) }

func TestMigration_LegacyStoreMovesToRolesAndGrants(t *testing.T) {
	ctx := context.Background()
	path := writeLegacyStore(t, true)
	store, err := NewStore(path)
	require.NoError(t, err)
	defer store.Close()

	root, err := store.GetServerAccountByName(ctx, "root")
	require.NoError(t, err)
	assert.Equal(t, "11111111111111111111111111111111", root.ID, "ids are kept")
	assert.Equal(t, []string{RoleAdministerServer}, root.Roles, "super_owner becomes administer_server")
	assert.Greater(t, root.Revision, int64(3), "revisions never go back")
	grants, err := store.ListAccountGrants(ctx, root.ID)
	require.NoError(t, err)
	require.Len(t, grants, 1)
	assert.Equal(t, Grant{Principal: Principal{Type: PrincipalAccount, ID: root.ID}, Database: AllDatabases, Level: LevelFull,
		Paths: GrantPaths{Client: true, DataAPI: PathOff, OData: PathOff}, Export: true, Import: true, Design: true}, grants[0],
		"all_databases and owner become a full * grant")

	dev, err := store.GetServerAccountByName(ctx, "dev")
	require.NoError(t, err)
	assert.Empty(t, dev.Roles)
	grants, err = store.ListAccountGrants(ctx, dev.ID)
	require.NoError(t, err)
	require.Len(t, grants, 2)
	for _, g := range grants {
		assert.Equal(t, LevelReadWrite, g.Level, "admin becomes read_write + design")
		assert.True(t, g.Design && g.Export && g.Import && g.Paths.Client)
	}
	assert.Equal(t, []string{"hr", "sales"}, []string{grants[0].Database, grants[1].Database})

	clerk, err := store.GetServerAccountByName(ctx, "clerk")
	require.NoError(t, err)
	assert.False(t, clerk.Active, "the active state is kept")
	grants, err = store.ListAccountGrants(ctx, clerk.ID)
	require.NoError(t, err)
	require.Len(t, grants, 1, "a listed * and a database no longer registered are not migrated")
	assert.Equal(t, "sales", grants[0].Database)
	assert.Equal(t, LevelReadWrite, grants[0].Level)
	assert.False(t, grants[0].Design, "user becomes read_write without design")
	assert.True(t, grants[0].Export && grants[0].Import && grants[0].Paths.Client)

	odd, err := store.GetServerAccountByName(ctx, "odd")
	require.NoError(t, err)
	grants, err = store.ListAccountGrants(ctx, odd.ID)
	require.NoError(t, err)
	assert.Empty(t, grants, "an unknown role gives no grant")

	_, err = store.AuthenticateServerAccount(ctx, "Root", "legacy-pass-1")
	require.NoError(t, err, "the password hash is kept")
	has, err := store.hasTable(ctx, "server_account_databases")
	require.NoError(t, err)
	assert.False(t, has)
	require.NoError(t, store.Close())

	// Opening it again changes nothing.
	again, err := NewStore(path)
	require.NoError(t, err)
	defer again.Close()
	reopened, err := again.GetServerAccountByName(ctx, "root")
	require.NoError(t, err)
	assert.Equal(t, root.Revision, reopened.Revision)
	grants, err = again.ListAccountGrants(ctx, dev.ID)
	require.NoError(t, err)
	assert.Len(t, grants, 2)
}

// The first shape (#187) had no role, id or revision: accounts get an id and
// become users.
func TestMigration_FirstLegacyShapeGetsIDs(t *testing.T) {
	ctx := context.Background()
	store, err := NewStore(writeLegacyStore(t, false))
	require.NoError(t, err)
	defer store.Close()
	root, err := store.GetServerAccountByName(ctx, "root")
	require.NoError(t, err)
	dev, err := store.GetServerAccountByName(ctx, "dev")
	require.NoError(t, err)
	assert.Len(t, root.ID, 32)
	assert.NotEqual(t, root.ID, dev.ID)
	grants, err := store.ListAccountGrants(ctx, root.ID)
	require.NoError(t, err)
	require.Len(t, grants, 1)
	assert.Equal(t, LevelReadWrite, grants[0].Level, "no role was a user")
	assert.True(t, root.HasRole(RoleAdministerServer))
}
