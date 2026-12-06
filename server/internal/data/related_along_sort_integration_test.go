package data_test

import (
	"fmt"
	"testing"

	"github.com/file4base/file4base-app/server/internal/data"
	"github.com/file4base/file4base-app/server/internal/schema"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A portal along a path sorted by its own order shows the first records in
// that order, not the first ones reached (#206): with more related records
// than RelatedAlong returns, the sort is applied to all of them before the
// first are taken.
func TestRelatedAlongSortsBeforeItPages(t *testing.T) {
	ctx, a, _ := twoSolutions(t, "xalongsort", "xalongsort_unused")
	_, groupsOcc, groupFields := a.table(t, ctx, "groups", [2]string{"code", "TEXT"})
	_, membersOcc, memberFields := a.table(t, ctx, "members", [2]string{"code", "TEXT"}, [2]string{"key", "TEXT"})
	_, itemsOcc, itemFields := a.table(t, ctx, "items", [2]string{"key", "TEXT"}, [2]string{"rank", "NUMBER"})
	a.relate(t, ctx, schema.CreateRelationshipInput{Name: "groups_members",
		LeftOccurrenceID: groupsOcc, RightOccurrenceID: membersOcc,
		Predicates: []schema.RelationshipPredicate{{LeftColumnID: groupFields["code"], Operator: "=", RightColumnID: memberFields["code"]}}})
	a.relate(t, ctx, schema.CreateRelationshipInput{Name: "members_items",
		LeftOccurrenceID: membersOcc, RightOccurrenceID: itemsOcc,
		Predicates: []schema.RelationshipPredicate{{LeftColumnID: memberFields["key"], Operator: "=", RightColumnID: itemFields["key"]}}})

	svc := data.NewService(a.driver)
	_, err := svc.InsertRow(ctx, "members", map[string]interface{}{"code": "g", "key": "ma"})
	require.NoError(t, err)
	g, err := svc.InsertRow(ctx, "groups", map[string]interface{}{"code": "g"})
	require.NoError(t, err)

	// More than MaxRecordsAlong items, created in the order of descending
	// rank: the first created is the highest, the last the lowest.
	const count = data.MaxRecordsAlong + 5
	for i := 0; i < count; i++ {
		_, err := svc.InsertRow(ctx, "items", map[string]interface{}{
			"key": "ma", "rank": count - i,
		})
		require.NoError(t, err)
	}
	groupID := fmt.Sprint(g["id"])

	t.Run("in the order reached, the first MaxRecordsAlong and more", func(t *testing.T) {
		all, more, err := svc.RelatedAlong(ctx, "groups", "groups", []string{"members", "items"}, groupID, nil)
		require.NoError(t, err)
		assert.True(t, more)
		require.Len(t, all, data.MaxRecordsAlong)
		assert.Equal(t, fmt.Sprint(count), fmt.Sprint(all[0]["rank"]), "the first created is the first reached")
	})

	t.Run("sorted, the first in the sort, not the first reached", func(t *testing.T) {
		sorted, more, err := svc.RelatedAlong(ctx, "groups", "groups", []string{"members", "items"}, groupID,
			[]data.SortField{{Field: "rank"}})
		require.NoError(t, err)
		assert.True(t, more)
		require.Len(t, sorted, data.MaxRecordsAlong)
		assert.Equal(t, "1", fmt.Sprint(sorted[0]["rank"]),
			"the lowest rank is last reached, and is the first of the portal in its sort")
		assert.Equal(t, fmt.Sprint(data.MaxRecordsAlong), fmt.Sprint(sorted[len(sorted)-1]["rank"]))
	})
}
