package control

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func registerDatabases(t *testing.T, store *Store, names ...string) {
	t.Helper()
	for _, n := range names {
		require.NoError(t, store.UpsertProject(context.Background(), ProjectRecord{Database: n, Name: n}))
	}
}

func clientGrant(database, level string) Grant {
	return Grant{Database: database, Level: level, Paths: GrantPaths{Client: true}}
}

func TestGrant_NamedGrantReplacesTheDefaultAsAWhole(t *testing.T) {
	ctx := context.Background()
	store := newServerAccountStore(t)
	registerDatabases(t, store, "sales", "hr")
	acc := mustCreateAccount(t, store, "clerk", "clerk-pass-1")
	def := clientGrant(AllDatabases, LevelReadWrite)
	def.Export, def.Import = true, true
	require.NoError(t, store.PutAccountGrant(ctx, acc.ID, AnyRevision, def))
	require.NoError(t, store.PutAccountGrant(ctx, acc.ID, AnyRevision, clientGrant("hr", LevelReadOnly)))

	sales, sources, err := store.EffectiveAccess(ctx, acc.ID, "sales")
	require.NoError(t, err)
	assert.Equal(t, LevelReadWrite, sales.Level)
	assert.True(t, sales.Export)
	assert.Equal(t, AllDatabases, sales.Source)
	require.Len(t, sources, 1)
	assert.True(t, sources[0].Inherited)

	hr, _, err := store.EffectiveAccess(ctx, acc.ID, "hr")
	require.NoError(t, err)
	assert.Equal(t, LevelReadOnly, hr.Level)
	assert.False(t, hr.Export, "no field is inherited from *")
	assert.False(t, hr.Import)
	assert.Equal(t, "hr", hr.Source)

	// A database created later is covered by *.
	later, _, err := store.EffectiveAccess(ctx, acc.ID, "later")
	require.NoError(t, err)
	assert.Equal(t, LevelReadWrite, later.Level)

	// A none grant overrides * downwards.
	require.NoError(t, store.PutAccountGrant(ctx, acc.ID, AnyRevision, Grant{Database: "sales", Level: LevelNone}))
	reach, err := store.ServerAccountReaches(ctx, "clerk", "sales")
	require.NoError(t, err)
	assert.False(t, reach)

	// Deleting the named grant falls back to *.
	require.NoError(t, store.DeleteAccountGrant(ctx, acc.ID, AnyRevision, "sales"))
	reach, err = store.ServerAccountReaches(ctx, "clerk", "sales")
	require.NoError(t, err)
	assert.True(t, reach)
	assert.ErrorIs(t, store.DeleteAccountGrant(ctx, acc.ID, AnyRevision, "sales"), ErrGrantNotFound)
}

func TestGrant_NoGrantIsNoAccess(t *testing.T) {
	ctx := context.Background()
	store := newServerAccountStore(t)
	acc := mustCreateAccount(t, store, "clerk", "clerk-pass-1")
	access, sources, err := store.EffectiveAccess(ctx, acc.ID, "sales")
	require.NoError(t, err)
	assert.Equal(t, LevelNone, access.Level)
	assert.False(t, access.Paths.Client)
	assert.Empty(t, sources)
	reach, err := store.ServerAccountReaches(ctx, "clerk", "sales")
	require.NoError(t, err)
	assert.False(t, reach)
	_, err = store.ServerAccountSession(ctx, acc.ID, "sales")
	assert.ErrorIs(t, err, ErrServerAccountNotFound)
}

func TestGrant_FullImpliesDesignExportAndImport(t *testing.T) {
	ctx := context.Background()
	store := newServerAccountStore(t)
	registerDatabases(t, store, "sales")
	acc := mustCreateAccount(t, store, "dev", "dev-pass-1")
	require.NoError(t, store.PutAccountGrant(ctx, acc.ID, AnyRevision, clientGrant("sales", LevelFull)))
	grants, err := store.ListAccountGrants(ctx, acc.ID)
	require.NoError(t, err)
	require.Len(t, grants, 1)
	assert.True(t, grants[0].Design)
	assert.True(t, grants[0].Export)
	assert.True(t, grants[0].Import)
}

func TestGrant_Validation(t *testing.T) {
	ctx := context.Background()
	store := newServerAccountStore(t)
	registerDatabases(t, store, "sales")
	acc := mustCreateAccount(t, store, "clerk", "clerk-pass-1")
	for name, g := range map[string]Grant{
		"unknown level":           {Database: "sales", Level: "owner"},
		"design on read only":     {Database: "sales", Level: LevelReadOnly, Design: true},
		"design without a level":  {Database: "sales", Design: true},
		"unknown database":        {Database: "nowhere", Level: LevelReadOnly},
		"no database":             {Level: LevelReadOnly},
		"bad data_api":            {Database: "sales", Level: LevelReadOnly, Paths: GrantPaths{DataAPI: "yes"}},
		"overrides on *":          {Database: AllDatabases, Level: LevelReadOnly, Tables: map[string]json.RawMessage{"t1": json.RawMessage(`{}`)}},
		"another account's grant": {Principal: Principal{Type: PrincipalAccount, ID: "someone-else"}, Database: "sales", Level: LevelReadOnly},
	} {
		err := store.PutAccountGrant(ctx, acc.ID, AnyRevision, g)
		assert.ErrorIs(t, err, ErrInvalidGrant, name)
	}
	grants, err := store.ListAccountGrants(ctx, acc.ID)
	require.NoError(t, err)
	assert.Empty(t, grants)
}

// Principle 1.3: a write that sets something not enforced yet answers
// ReservedError and stores nothing; the default value is accepted.
func TestGrant_ReservedFieldsAreRefused(t *testing.T) {
	ctx := context.Background()
	store := newServerAccountStore(t)
	registerDatabases(t, store, "sales")
	acc := mustCreateAccount(t, store, "clerk", "clerk-pass-1")
	cases := map[string]struct {
		grant Grant
		field string
	}{
		"data_api ro": {Grant{Database: "sales", Level: LevelReadOnly, Paths: GrantPaths{DataAPI: PathRO}}, "paths.data_api"},
		"data_api rw": {Grant{Database: "sales", Level: LevelReadOnly, Paths: GrantPaths{DataAPI: PathRW}}, "paths.data_api"},
		"odata":       {Grant{Database: "sales", Level: LevelReadOnly, Paths: GrantPaths{OData: PathRO}}, "paths.odata"},
		"run_scripts": {Grant{Database: "sales", Level: LevelReadOnly, RunScripts: true}, "run_scripts"},
		"tables":      {Grant{Database: "sales", Level: LevelReadOnly, Tables: map[string]json.RawMessage{"t1": json.RawMessage(`{"access":"none"}`)}}, "tables"},
		"layouts":     {Grant{Database: "sales", Level: LevelReadOnly, Layouts: map[string]json.RawMessage{"l1": json.RawMessage(`"none"`)}}, "layouts"},
	}
	for name, c := range cases {
		err := store.PutAccountGrant(ctx, acc.ID, AnyRevision, c.grant)
		var reserved *ReservedError
		require.ErrorAs(t, err, &reserved, name)
		assert.Equal(t, []string{c.field}, reserved.Fields, name)
	}
	grants, err := store.ListAccountGrants(ctx, acc.ID)
	require.NoError(t, err)
	assert.Empty(t, grants)

	defaults := Grant{Database: "sales", Level: LevelReadOnly, Paths: GrantPaths{Client: true, DataAPI: PathOff, OData: PathOff}}
	require.NoError(t, store.PutAccountGrant(ctx, acc.ID, AnyRevision, defaults))

	err = store.ApplyGrantChanges(ctx, []GrantChange{{Principal: Principal{Type: PrincipalGroup, ID: "g1"}, Database: "sales",
		Grant: &Grant{Level: LevelReadOnly}, Revision: AnyRevision}})
	var reserved *ReservedError
	require.ErrorAs(t, err, &reserved)
	assert.Equal(t, []string{"principal.type"}, reserved.Fields)
}

func TestGrant_BatchIsAllOrNothing(t *testing.T) {
	ctx := context.Background()
	store := newServerAccountStore(t)
	registerDatabases(t, store, "sales", "hr")
	ann := mustCreateAccount(t, store, "ann", "ann-pass-1")
	ben := mustCreateAccount(t, store, "ben", "ben-pass-1")
	account := func(a *ServerAccount) Principal { return Principal{Type: PrincipalAccount, ID: a.ID} }
	ro := clientGrant("", LevelReadOnly)

	err := store.ApplyGrantChanges(ctx, []GrantChange{
		{Principal: account(ann), Database: "sales", Grant: &ro, Revision: AnyRevision},
		{Principal: account(ben), Database: "hr", Grant: &ro, Revision: AnyRevision},
		{Principal: account(ben), Database: "nowhere", Grant: &ro, Revision: AnyRevision},
	})
	var change *GrantChangeError
	require.ErrorAs(t, err, &change)
	assert.Equal(t, 2, change.Index)
	assert.ErrorIs(t, err, ErrInvalidGrant)
	for _, a := range []*ServerAccount{ann, ben} {
		grants, err := store.ListAccountGrants(ctx, a.ID)
		require.NoError(t, err)
		assert.Empty(t, grants, "nothing of a failed batch is stored")
		now, err := store.GetServerAccount(ctx, a.ID)
		require.NoError(t, err)
		assert.Equal(t, a.Revision, now.Revision)
	}

	require.NoError(t, store.ApplyGrantChanges(ctx, []GrantChange{
		{Principal: account(ann), Database: "sales", Grant: &ro, Revision: ann.Revision},
		{Principal: account(ann), Database: "hr", Grant: &ro, Revision: ann.Revision},
		{Principal: account(ben), Database: "hr", Grant: &ro, Revision: AnyRevision},
		{Principal: account(ben), Database: "sales", Grant: nil, Revision: AnyRevision},
	}))
	now, err := store.GetServerAccount(ctx, ann.ID)
	require.NoError(t, err)
	assert.Equal(t, ann.Revision+1, now.Revision, "one revision per account and batch")

	err = store.ApplyGrantChanges(ctx, []GrantChange{
		{Principal: account(ann), Database: "sales", Grant: nil, Revision: ann.Revision},
	})
	assert.ErrorIs(t, err, ErrRevisionMismatch, "a stale revision refuses the batch")
	err = store.ApplyGrantChanges(ctx, []GrantChange{
		{Principal: account(ann), Database: "sales", Grant: nil, Revision: AnyRevision},
		{Principal: account(ann), Database: "sales", Grant: &ro, Revision: AnyRevision},
	})
	assert.ErrorIs(t, err, ErrInvalidGrant, "the same cell twice is ambiguous")
}

func TestGrant_ReplaceSetIsAtomic(t *testing.T) {
	ctx := context.Background()
	store := newServerAccountStore(t)
	registerDatabases(t, store, "sales", "hr")
	acc := mustCreateAccount(t, store, "clerk", "clerk-pass-1")
	require.NoError(t, store.ReplaceAccountGrants(ctx, acc.ID, AnyRevision, []Grant{
		clientGrant("hr", LevelReadOnly), clientGrant(AllDatabases, LevelReadWrite),
	}))
	grants, err := store.ListAccountGrants(ctx, acc.ID)
	require.NoError(t, err)
	require.Len(t, grants, 2)
	assert.Equal(t, AllDatabases, grants[0].Database, "* first")

	err = store.ReplaceAccountGrants(ctx, acc.ID, AnyRevision, []Grant{
		clientGrant("sales", LevelReadOnly), {Database: "hr", Level: LevelReadOnly, RunScripts: true},
	})
	var reserved *ReservedError
	require.ErrorAs(t, err, &reserved)
	after, err := store.ListAccountGrants(ctx, acc.ID)
	require.NoError(t, err)
	assert.Equal(t, grants, after, "a refused replace keeps the old set")

	require.NoError(t, store.ReplaceAccountGrants(ctx, acc.ID, AnyRevision, nil))
	after, err = store.ListAccountGrants(ctx, acc.ID)
	require.NoError(t, err)
	assert.Empty(t, after)
}

func TestGrant_SessionNeedsTheClientPathAndAnActiveAccount(t *testing.T) {
	ctx := context.Background()
	store := newServerAccountStore(t)
	registerDatabases(t, store, "sales")
	acc := mustCreateAccount(t, store, "clerk", "clerk-pass-1", RoleAdministerServer)
	require.NoError(t, store.PutAccountGrant(ctx, acc.ID, AnyRevision, Grant{Database: "sales", Level: LevelReadWrite}))
	_, err := store.ServerAccountSession(ctx, acc.ID, "sales")
	assert.ErrorIs(t, err, ErrServerAccountNotFound, "no client path, no client session")

	require.NoError(t, store.PutAccountGrant(ctx, acc.ID, AnyRevision, clientGrant("sales", LevelReadWrite)))
	sess, err := store.ServerAccountSession(ctx, acc.ID, "sales")
	require.NoError(t, err)
	assert.Equal(t, LevelReadWrite, sess.Access.Level)
	assert.True(t, sess.AdministerServer)

	mustCreateAccount(t, store, "root", "root-pass-1", RoleAdministerServer)
	off := false
	_, err = store.UpdateServerAccount(ctx, acc.ID, AnyRevision, ServerAccountChanges{Active: &off})
	require.NoError(t, err)
	_, err = store.ServerAccountSession(ctx, acc.ID, "sales")
	assert.ErrorIs(t, err, ErrServerAccountNotFound)
}

// Spec 2.6 and #190, 3: dropping a database deletes its grants and raises
// the revision of their holders in the same transaction, so a database
// created again under the name is not reached by the old grants. "*" stays.
func TestGrant_DroppedDatabaseLosesItsGrants(t *testing.T) {
	ctx := context.Background()
	store := newServerAccountStore(t)
	registerDatabases(t, store, "sales")
	named := mustCreateAccount(t, store, "named", "named-pass-1")
	def := mustCreateAccount(t, store, "default", "default-pass-1")
	require.NoError(t, store.PutAccountGrant(ctx, named.ID, AnyRevision, clientGrant("sales", LevelReadWrite)))
	require.NoError(t, store.PutAccountGrant(ctx, def.ID, AnyRevision, clientGrant(AllDatabases, LevelReadOnly)))
	before, err := store.GetServerAccount(ctx, named.ID)
	require.NoError(t, err)

	require.NoError(t, store.DeleteProject(ctx, "sales"))
	registerDatabases(t, store, "sales")
	reach, err := store.ServerAccountReaches(ctx, "named", "sales")
	require.NoError(t, err)
	assert.False(t, reach, "the re-created database is not the old grant's")
	after, err := store.GetServerAccount(ctx, named.ID)
	require.NoError(t, err)
	assert.Greater(t, after.Revision, before.Revision)
	reach, err = store.ServerAccountReaches(ctx, "default", "sales")
	require.NoError(t, err)
	assert.True(t, reach, "* covers databases created later")

	require.NoError(t, store.PutAccountGrant(ctx, named.ID, AnyRevision, clientGrant("sales", LevelReadWrite)))
	require.NoError(t, store.RemoveDatabaseGrants(ctx, "sales"))
	reach, err = store.ServerAccountReaches(ctx, "named", "sales")
	require.NoError(t, err)
	assert.False(t, reach)
}

func TestGrant_DatabaseNamesCompareExactly(t *testing.T) {
	ctx := context.Background()
	store := newServerAccountStore(t)
	registerDatabases(t, store, "Sales")
	acc := mustCreateAccount(t, store, "clerk", "clerk-pass-1")
	require.NoError(t, store.PutAccountGrant(ctx, acc.ID, AnyRevision, clientGrant("Sales", LevelReadWrite)))
	reach, err := store.ServerAccountReaches(ctx, "clerk", "sales")
	require.NoError(t, err)
	assert.False(t, reach)
}

// A failed read of the store is an error, never "no access" (fail closed).
func TestGrant_ReadErrorsAreErrors(t *testing.T) {
	ctx := context.Background()
	store, err := NewStore(filepath.Join(t.TempDir(), "closed.db"))
	require.NoError(t, err)
	acc := mustCreateAccount(t, store, "clerk", "clerk-pass-1")
	require.NoError(t, store.Close())
	_, err = store.ServerAccountReaches(ctx, "clerk", "sales")
	assert.Error(t, err)
	_, err = store.ServerAccountSession(ctx, acc.ID, "sales")
	assert.Error(t, err)
	assert.NotErrorIs(t, err, ErrServerAccountNotFound)
}
