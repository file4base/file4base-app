package control

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestStore_ProjectsUsersAndPermissions(t *testing.T) {
	ctx := context.Background()
	dbFile := filepath.Join(t.TempDir(), "control_test.db")

	store, err := NewStore(dbFile)
	require.NoError(t, err)
	defer store.Close()

	// 1. Upsert & Get Project
	err = store.UpsertProject(ctx, ProjectRecord{
		Database:     "invoices_db",
		Name:         "Invoices Solution",
		Engine:       "postgres",
		DesignLocked: false,
		FileOptions:  map[string]interface{}{"default_layout": "Invoice Form"},
		PageSetup:    map[string]interface{}{"paper_size": "A4"},
	})
	require.NoError(t, err)

	proj, err := store.GetProject(ctx, "invoices_db")
	require.NoError(t, err)
	assert.Equal(t, "Invoices Solution", proj.Name)
	assert.Equal(t, "postgres", proj.Engine)
	assert.False(t, proj.DesignLocked)
	assert.Equal(t, "Invoice Form", proj.FileOptions["default_layout"])
	assert.Equal(t, "A4", proj.PageSetup["paper_size"])

	// Partial update preserves existing options
	err = store.UpsertProject(ctx, ProjectRecord{
		Database:     "invoices_db",
		Name:         "Invoices Pro",
		Engine:       "postgres",
		DesignLocked: true,
	})
	require.NoError(t, err)

	proj, err = store.GetProject(ctx, "invoices_db")
	require.NoError(t, err)
	assert.Equal(t, "Invoices Pro", proj.Name)
	assert.True(t, proj.DesignLocked)
	assert.Equal(t, "Invoice Form", proj.FileOptions["default_layout"])

	projects, err := store.ListProjects(ctx)
	require.NoError(t, err)
	require.Len(t, projects, 1)

	// 2. Sync Users
	err = store.SyncUsers(ctx, "invoices_db", []UserRecord{
		{ID: "u-1", Username: "admin", Role: "owner", IsActive: true},
		{ID: "u-2", Username: "clerk", Role: "user", IsActive: true},
	})
	require.NoError(t, err)

	users, err := store.ListUsers(ctx, "invoices_db")
	require.NoError(t, err)
	require.Len(t, users, 2)
	assert.Equal(t, "admin", users[0].Username)
	assert.Equal(t, "clerk", users[1].Username)

	// 3. Table Permissions
	err = store.SetTablePermissions(ctx, "invoices_db", "u-2", []TablePermissionRecord{
		{
			UserID:          "u-2",
			TableName:       "invoices",
			AccessLevel:     "read_write",
			CanCreate:       true,
			CanEdit:         true,
			CanDelete:       false,
			CanModifySchema: false,
		},
		{
			UserID:          "u-2",
			TableName:       "audit_log",
			AccessLevel:     "read_only",
			CanCreate:       false,
			CanEdit:         false,
			CanDelete:       false,
			CanModifySchema: false,
		},
	})
	require.NoError(t, err)

	tPerms, err := store.GetTablePermissions(ctx, "invoices_db", "u-2")
	require.NoError(t, err)
	require.Len(t, tPerms, 2)
	assert.Equal(t, "audit_log", tPerms[0].TableName)
	assert.Equal(t, "read_only", tPerms[0].AccessLevel)
	assert.False(t, tPerms[0].CanCreate)
	assert.Equal(t, "invoices", tPerms[1].TableName)
	assert.True(t, tPerms[1].CanCreate)
	assert.True(t, tPerms[1].CanEdit)
	assert.False(t, tPerms[1].CanDelete)

	// 4. Layout Permissions
	err = store.SetLayoutPermissions(ctx, "invoices_db", "u-2", []LayoutPermissionRecord{
		{
			UserID:      "u-2",
			LayoutID:    "lay-1",
			LayoutName:  "Invoice Entry",
			AccessLevel: "read_write",
		},
	})
	require.NoError(t, err)

	lPerms, err := store.GetLayoutPermissions(ctx, "invoices_db", "u-2")
	require.NoError(t, err)
	require.Len(t, lPerms, 1)
	assert.Equal(t, "lay-1", lPerms[0].LayoutID)
	assert.Equal(t, "read_write", lPerms[0].AccessLevel)

	// 5. Delete Project cascades cleanup
	require.NoError(t, store.DeleteProject(ctx, "invoices_db"))
	_, err = store.GetProject(ctx, "invoices_db")
	assert.ErrorIs(t, err, ErrProjectNotFound)
}

// The control file and the directory made for it are readable by their
// owner only: the store holds password hashes.
func TestNewStore_ControlFileIsPrivate(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	path := filepath.Join(dir, "control.db")
	s, err := NewStore(path)
	require.NoError(t, err)
	require.NoError(t, s.Close())
	for want, p := range map[os.FileMode]string{0o700: dir, 0o600: path} {
		info, err := os.Stat(p)
		require.NoError(t, err)
		assert.Equal(t, want, info.Mode().Perm(), p)
	}

	// A file an earlier version left readable is restricted.
	require.NoError(t, os.Chmod(path, 0o644))
	s, err = NewStore(path)
	require.NoError(t, err)
	require.NoError(t, s.Close())
	info, err := os.Stat(path)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
}

// The control file is private also when its path is a "file:" URI or has
// options after "?".
func TestNewStore_ControlFileIsPrivateWhateverItsSpelling(t *testing.T) {
	dir := t.TempDir()
	for _, spelling := range []func(string) string{
		func(p string) string { return "file:" + p },
		func(p string) string { return "file:" + p + "?cache=shared" },
		func(p string) string { return p + "?_pragma=busy_timeout(1000)" },
	} {
		path := filepath.Join(dir, fmt.Sprintf("control-%d.db", len(spelling(""))))
		s, err := NewStore(spelling(path))
		require.NoError(t, err, spelling(path))
		require.NoError(t, s.Close())
		info, err := os.Stat(path)
		require.NoError(t, err, spelling(path))
		assert.Equal(t, os.FileMode(0o600), info.Mode().Perm(), spelling(path))
	}
	for _, c := range []struct {
		dsn, file string
		create    bool
	}{
		{":memory:", "", false},
		{"file::memory:?cache=shared", "", false},
		{"file:held?mode=memory", "", false},
		{"control.db?mode=memory", "control.db", true}, // options of a path change no file
		{"file:///data/control.db", "/data/control.db", true},
		{"file://localhost/data/control.db", "/data/control.db", true},
		{"file:/data/control.db?mode=rw", "/data/control.db", false},
		{"file:/data/my%20control.db", "/data/my control.db", true},
	} {
		file, create, err := FilePath(c.dsn)
		require.NoError(t, err, c.dsn)
		assert.Equal(t, c.file, file, c.dsn)
		assert.Equal(t, c.create, create, c.dsn)
	}
	for _, refused := range []string{
		"file://elsewhere/data/control.db",
		"file:/data/control.db?vfs=memdb",
		"control.db?vfs=memdb",
		"file:/data/control.db#part",
		"file:/data/control.db?cache=shared#anchor&vfs=memdb",
		"file:/data/control.db?mode=rwc&mode=memory",
		"file:/data/control.db?nolock=1",
		"file:/data/control.db?immutable=1",
		"control.db?_txlock=deferred",
		"file:/data/control.db?mode=readonly",
	} {
		_, _, err := FilePath(refused)
		assert.Error(t, err, refused)
	}
	_, err := NewStore("file:" + filepath.Join(dir, "nolock.db") + "?nolock=1")
	assert.Error(t, err, "a store refused by FilePath is not opened")

	// A URI that does not create the file does not make one.
	missing := filepath.Join(dir, "missing.db")
	_, _ = NewStore("file:" + missing + "?mode=rw")
	_, err = os.Stat(missing)
	assert.ErrorIs(t, err, os.ErrNotExist)
}
