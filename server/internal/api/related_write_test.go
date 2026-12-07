package api_test

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/file4base/file4base-app/server/internal/api"
	"github.com/file4base/file4base-app/server/internal/dbal"
	"github.com/file4base/file4base-app/server/internal/schema"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A field several relationships away is written through the API only when the
// record it shows is still the one the person saw (#206): the check and the
// write run in one transaction, and a record that is no longer first is
// answered with the one there now, and nothing is written.
func TestAPI_RelatedFirstUpdateWritesOnlyTheRecordSeen(t *testing.T) {
	h := newAPIHarness(t, api.Options{AllowPublicDatabaseCreation: true})
	db := uniqueDB("f4b_relwrite")
	h.createDatabase(db, "alice", "alice-secret")
	owner := h.login(db, "alice", "alice-secret")

	driver, err := h.mgr.DriverFor(t.Context(), db)
	require.NoError(t, err)
	svc := schema.NewService(driver)
	ctx := t.Context()

	// makeTable creates a table with text or number fields, and returns the
	// ids of its occurrence and of its fields.
	makeTable := func(name string, fields ...[2]string) (string, map[string]string) {
		tbl, err := svc.CreateTable(ctx, name, name)
		require.NoError(t, err)
		ids := map[string]string{}
		for _, f := range fields {
			col, err := svc.AddColumn(ctx, tbl.ID, schema.ColumnMetadata{Name: f[0], DisplayName: f[0],
				FieldType: dbal.AgnosticFieldType(f[1]), IsNullable: true})
			require.NoError(t, err)
			ids[f[0]] = col.ID
		}
		occs, err := svc.ListTableOccurrences(ctx)
		require.NoError(t, err)
		for _, o := range occs {
			if o.BaseTableID == tbl.ID {
				return o.ID, ids
			}
		}
		t.Fatalf("table %s has no occurrence", name)
		return "", nil
	}
	groupsOcc, groupFields := makeTable("groups", [2]string{"code", "TEXT"})
	membersOcc, memberFields := makeTable("members", [2]string{"code", "TEXT"}, [2]string{"key", "TEXT"})
	itemsOcc, itemFields := makeTable("items", [2]string{"key", "TEXT"}, [2]string{"rank", "NUMBER"})
	_, err = svc.CreateRelationship(ctx, schema.CreateRelationshipInput{Name: "groups_members",
		LeftOccurrenceID: groupsOcc, RightOccurrenceID: membersOcc,
		Predicates: []schema.RelationshipPredicate{{LeftColumnID: groupFields["code"], Operator: "=", RightColumnID: memberFields["code"]}}})
	require.NoError(t, err)
	_, err = svc.CreateRelationship(ctx, schema.CreateRelationshipInput{Name: "members_items",
		LeftOccurrenceID: membersOcc, RightOccurrenceID: itemsOcc,
		Predicates: []schema.RelationshipPredicate{{LeftColumnID: memberFields["key"], Operator: "=", RightColumnID: itemFields["key"]}}})
	require.NoError(t, err)

	insert := func(table string, values map[string]interface{}) string {
		var out map[string]interface{}
		rec := h.do(http.MethodPost, "/api/v1/data/"+table, owner, values, &out)
		require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
		return fmt.Sprint(out["id"])
	}
	insert("members", map[string]interface{}{"code": "g", "key": "ma"})
	groupID := insert("groups", map[string]interface{}{"code": "g"})
	firstID := insert("items", map[string]interface{}{"key": "ma", "rank": 1})
	secondID := insert("items", map[string]interface{}{"key": "ma", "rank": 2})
	rankOf := func(id string) string {
		var row map[string]interface{}
		rec := h.do(http.MethodGet, "/api/v1/data/items/"+id, owner, nil, &row)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		return fmt.Sprint(row["rank"])
	}
	target := "/api/v1/data/groups/related-first/update"

	t.Run("the record seen is written and answered", func(t *testing.T) {
		var out map[string]interface{}
		rec := h.do(http.MethodPost, target, owner, map[string]interface{}{
			"context": "groups", "path": []string{"members", "items"},
			"record_id": groupID, "expect_id": firstID, "record": map[string]interface{}{"rank": 10},
		}, &out)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		assert.Equal(t, "10", fmt.Sprint(out["rank"]))
		assert.Equal(t, "10", rankOf(firstID))
		assert.Equal(t, "2", rankOf(secondID), "the other related record is left alone")
	})

	t.Run("a record that is no longer first is refused, and the one first now is answered", func(t *testing.T) {
		var out struct {
			Type    string                 `json:"type"`
			Current map[string]interface{} `json:"current"`
		}
		rec := h.do(http.MethodPost, target, owner, map[string]interface{}{
			"context": "groups", "path": []string{"members", "items"},
			"record_id": groupID, "expect_id": secondID, "record": map[string]interface{}{"rank": 99},
		}, &out)
		require.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())
		assert.Equal(t, "related_changed", out.Type)
		assert.Equal(t, firstID, fmt.Sprint(out.Current["id"]))
		assert.Equal(t, "10", rankOf(firstID), "nothing was written")
		assert.Equal(t, "2", rankOf(secondID), "nothing was written")
	})

	t.Run("a request with no path is refused", func(t *testing.T) {
		rec := h.do(http.MethodPost, target, owner, map[string]interface{}{
			"context": "groups", "record_id": groupID, "expect_id": firstID, "record": map[string]interface{}{"rank": 5},
		}, nil)
		assert.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
	})
}
