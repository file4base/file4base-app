package data_test

import (
	"errors"
	"sort"
	"testing"

	"github.com/file4base/file4base-app/server/internal/data"
	"github.com/file4base/file4base-app/server/internal/schema"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A find on a field of an occurrence two relationships away finds the records
// with a chain of related records ending in one the criterion matches (#194),
// as a field along the same path shows it.
func TestFindAlongPath(t *testing.T) {
	ctx, a, _ := twoSolutions(t, "xfindpath", "xfindpath_unused")
	_, groupsOcc, groupFields := a.table(t, ctx, "groups", [2]string{"code", "TEXT"})
	_, membersOcc, memberFields := a.table(t, ctx, "members", [2]string{"code", "TEXT"}, [2]string{"key", "TEXT"})
	_, itemsOcc, itemFields := a.table(t, ctx, "items", [2]string{"key", "TEXT"}, [2]string{"label", "TEXT"},
		[2]string{"rank", "NUMBER"})
	a.relate(t, ctx, schema.CreateRelationshipInput{Name: "groups_members",
		LeftOccurrenceID: groupsOcc, RightOccurrenceID: membersOcc,
		Predicates: []schema.RelationshipPredicate{{LeftColumnID: groupFields["code"], Operator: "=", RightColumnID: memberFields["code"]}}})
	a.relate(t, ctx, schema.CreateRelationshipInput{Name: "members_items",
		LeftOccurrenceID: membersOcc, RightOccurrenceID: itemsOcc,
		Predicates: []schema.RelationshipPredicate{{LeftColumnID: memberFields["key"], Operator: "=", RightColumnID: itemFields["key"]}}})
	svc := data.NewService(a.driver)
	insert := func(table string, record map[string]interface{}) {
		_, err := svc.InsertRow(ctx, table, record)
		require.NoError(t, err)
	}
	insert("members", map[string]interface{}{"code": "g", "key": "ma"})
	insert("members", map[string]interface{}{"code": "g", "key": "mb"})
	insert("members", map[string]interface{}{"code": "h", "key": "mc"})
	for i, item := range []struct {
		key  string
		rank int
	}{{"mb", 4}, {"ma", 3}, {"mb", 2}, {"ma", 2}, {"mc", 1}} {
		insert("items", map[string]interface{}{"key": item.key, "label": "i" + string(rune('1'+i)), "rank": item.rank})
	}
	insert("groups", map[string]interface{}{"code": "g"})
	insert("groups", map[string]interface{}{"code": "h"})
	insert("groups", map[string]interface{}{"code": "nobody"})

	// The criterion on items.label, reached from groups through members.
	along := func(op, value string) data.FindCriterion {
		return data.FindCriterion{FieldName: "label", Operator: op, Value: value,
			Occurrence: "groups", OccurrencePath: []string{"members", "items"}}
	}
	codesOf := func(requests ...data.FindRequest) []string {
		found, err := svc.ExecuteFind(ctx, "groups", requests, data.QueryOptions{})
		require.NoError(t, err)
		codes := []string{}
		for _, r := range found {
			codes = append(codes, r["code"].(string))
		}
		sort.Strings(codes)
		return codes
	}
	request := func(criteria ...data.FindCriterion) data.FindRequest {
		return data.FindRequest{Criteria: criteria}
	}

	t.Run("a criterion finds the records whose path reaches a matching record", func(t *testing.T) {
		assert.Equal(t, []string{"h"}, codesOf(request(along("==", "i5"))))
		assert.Equal(t, []string{"g", "h"}, codesOf(request(along("LIKE", "i%"))))
		assert.Empty(t, codesOf(request(along("==", "i9"))))
	})

	t.Run("a criterion along a path is ANDed with the record's own criteria in its request", func(t *testing.T) {
		own := data.FindCriterion{FieldName: "code", Operator: "==", Value: "g"}
		assert.Equal(t, []string{"g"}, codesOf(request(own, along("LIKE", "i%"))))
		assert.Empty(t, codesOf(request(own, along("==", "i5"))))
	})

	t.Run("an omitting request subtracts the records its path reaches", func(t *testing.T) {
		omit := request(along("==", "i5"))
		omit.Omit = true
		all := request(data.FindCriterion{FieldName: "code", Operator: "LIKE", Value: "%"})
		// Every group, less the one whose path reaches i5 (h); nobody has no
		// related items at all, so it stays.
		assert.Equal(t, []string{"g", "nobody"}, codesOf(all, omit))
	})

	t.Run("the field is checked against the table at the end of the path", func(t *testing.T) {
		bad := data.FindCriterion{FieldName: "nowhere", Operator: "==", Value: "x",
			Occurrence: "groups", OccurrencePath: []string{"members", "items"}}
		_, err := svc.ExecuteFind(ctx, "groups", []data.FindRequest{request(bad)}, data.QueryOptions{})
		assert.Error(t, err)
	})

	t.Run("the path is followed as given, never searched for", func(t *testing.T) {
		skipped := data.FindCriterion{FieldName: "label", Operator: "==", Value: "i1",
			Occurrence: "groups", OccurrencePath: []string{"items"}}
		_, err := svc.ExecuteFind(ctx, "groups", []data.FindRequest{request(skipped)}, data.QueryOptions{})
		assert.True(t, errors.Is(err, data.ErrRelationshipNotFound), "%v", err)
	})

	t.Run("a second relationship between two occurrences of the path is refused", func(t *testing.T) {
		a.relate(t, ctx, schema.CreateRelationshipInput{Name: "members_items_other",
			LeftOccurrenceID: membersOcc, RightOccurrenceID: itemsOcc,
			Predicates: []schema.RelationshipPredicate{{LeftColumnID: memberFields["code"], Operator: "=", RightColumnID: itemFields["label"]}}})
		_, err := svc.ExecuteFind(ctx, "groups", []data.FindRequest{request(along("==", "i5"))}, data.QueryOptions{})
		assert.True(t, errors.Is(err, data.ErrRelationshipNotFound), "%v", err)
	})
}
