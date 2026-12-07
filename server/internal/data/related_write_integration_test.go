package data_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/file4base/file4base-app/server/internal/data"
	"github.com/file4base/file4base-app/server/internal/dbal"
	"github.com/file4base/file4base-app/server/internal/schema"
	"github.com/file4base/file4base-app/server/internal/testdb"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A field several relationships away is written to the record it shows, in one
// transaction with the read that found that record (#206): a write to the
// first related record is made when it is still the one the person saw, and
// refused, with nothing written, when another record is first now.
func TestUpdateFirstRelatedAlongWritesInATransaction(t *testing.T) {
	mgr, err := dbal.NewMultiDatabaseManager(testdb.Engine(), testdb.AdminDSN())
	if err != nil {
		testdb.Unavailable(t, "database not available:", err)
	}
	t.Cleanup(func() { _ = mgr.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Second)
	t.Cleanup(cancel)
	if err := mgr.Ping(ctx); err != nil {
		testdb.Unavailable(t, "database ping failed:", err)
	}
	name := fmt.Sprintf("f4b_write_%d", uniqueTestStamp())
	require.NoError(t, mgr.CreateDatabase(ctx, name))
	t.Cleanup(func() { _ = mgr.DropDatabase(context.Background(), name) })
	plain, err := mgr.DriverFor(ctx, name)
	require.NoError(t, err)
	require.NoError(t, schema.NewService(plain).EnsureSystemTables(ctx))
	a := &solution{name: name, driver: plain, schema: schema.NewService(plain)}

	_, groupsOcc, groupFields := a.table(t, ctx, "groups", [2]string{"code", "TEXT"})
	_, membersOcc, memberFields := a.table(t, ctx, "members", [2]string{"code", "TEXT"}, [2]string{"key", "TEXT"})
	_, itemsOcc, itemFields := a.table(t, ctx, "items", [2]string{"key", "TEXT"}, [2]string{"rank", "NUMBER"})
	a.relate(t, ctx, schema.CreateRelationshipInput{Name: "groups_members",
		LeftOccurrenceID: groupsOcc, RightOccurrenceID: membersOcc,
		Predicates: []schema.RelationshipPredicate{{LeftColumnID: groupFields["code"], Operator: "=", RightColumnID: memberFields["code"]}}})
	a.relate(t, ctx, schema.CreateRelationshipInput{Name: "members_items",
		LeftOccurrenceID: membersOcc, RightOccurrenceID: itemsOcc,
		Predicates: []schema.RelationshipPredicate{{LeftColumnID: memberFields["key"], Operator: "=", RightColumnID: itemFields["key"]}}})

	svc := data.NewService(plain)
	_, err = svc.InsertRow(ctx, "members", map[string]interface{}{"code": "g", "key": "ma"})
	require.NoError(t, err)
	g, err := svc.InsertRow(ctx, "groups", map[string]interface{}{"code": "g"})
	require.NoError(t, err)
	first, err := svc.InsertRow(ctx, "items", map[string]interface{}{"key": "ma", "rank": 1})
	require.NoError(t, err)
	second, err := svc.InsertRow(ctx, "items", map[string]interface{}{"key": "ma", "rank": 2})
	require.NoError(t, err)
	groupID, firstID, secondID := fmt.Sprint(g["id"]), fmt.Sprint(first["id"]), fmt.Sprint(second["id"])
	path := []string{"members", "items"}
	rankOf := func(id string) string {
		row, err := svc.GetRow(ctx, "items", id)
		require.NoError(t, err)
		return fmt.Sprint(row["rank"])
	}

	t.Run("the first record read is written, when it is still first", func(t *testing.T) {
		tx, err := mgr.OpenWriteTransaction(ctx, name)
		require.NoError(t, err)
		defer func() { _ = tx.Rollback() }()
		txSvc := svc.OnTransaction(tx)

		updated, current, err := txSvc.UpdateFirstRelatedAlong(ctx, "groups", "groups", path, groupID, firstID,
			map[string]interface{}{"rank": 10})
		require.NoError(t, err)
		assert.Equal(t, firstID, fmt.Sprint(current["id"]))
		assert.Equal(t, "10", fmt.Sprint(updated["rank"]))
		require.NoError(t, tx.Commit(ctx))

		assert.Equal(t, "10", rankOf(firstID))
		assert.Equal(t, "2", rankOf(secondID), "the other related record is left alone")
	})

	t.Run("a record that is no longer first is not written, and the one first now is returned", func(t *testing.T) {
		tx, err := mgr.OpenWriteTransaction(ctx, name)
		require.NoError(t, err)
		defer func() { _ = tx.Rollback() }()
		txSvc := svc.OnTransaction(tx)

		// The person saw the second record; the first is the one there now.
		_, current, err := txSvc.UpdateFirstRelatedAlong(ctx, "groups", "groups", path, groupID, secondID,
			map[string]interface{}{"rank": 99})
		require.ErrorIs(t, err, data.ErrFirstRelatedChanged)
		assert.Equal(t, firstID, fmt.Sprint(current["id"]))
		require.NoError(t, tx.Commit(ctx))

		assert.Equal(t, "10", rankOf(firstID), "nothing was written")
		assert.Equal(t, "2", rankOf(secondID), "nothing was written")
	})

	t.Run("a write rolled back leaves the record as it was", func(t *testing.T) {
		tx, err := mgr.OpenWriteTransaction(ctx, name)
		require.NoError(t, err)
		txSvc := svc.OnTransaction(tx)

		_, _, err = txSvc.UpdateFirstRelatedAlong(ctx, "groups", "groups", path, groupID, firstID,
			map[string]interface{}{"rank": 77})
		require.NoError(t, err)
		require.NoError(t, tx.Rollback())

		assert.Equal(t, "10", rankOf(firstID))
	})
}
