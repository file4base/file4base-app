package api_test

import (
	"net/http"
	"testing"

	"github.com/file4base/file4base-app/server/internal/api"
	"github.com/file4base/file4base-app/server/internal/schema"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestAPI_FieldAccessOnTheRecordRoutes checks the field access of a privilege
// set (privilege_sets.md 3.1, 3.2) on the table's own record routes: a hidden
// field is left out of what is read, a field the account may only view refuses
// a write, a find or a sort on a hidden field is refused, and a route that does
// not check fields does not run on such a table.
func TestAPI_FieldAccessOnTheRecordRoutes(t *testing.T) {
	h := newAPIHarness(t, api.Options{AllowPublicDatabaseCreation: true})
	db := uniqueDB("f4b_fields")
	h.createDatabase(db, "alice", "alice-secret")
	owner := h.login(db, "alice", "alice-secret")

	var tbl struct {
		ID string `json:"id"`
	}
	rec := h.do(http.MethodPost, "/api/v1/schemas/tables", owner,
		map[string]string{"display_name": "Members", "custom_name": "members"}, &tbl)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	for _, col := range []map[string]interface{}{
		{"display_name": "Full Name", "name": "full_name", "field_type": "TEXT"},
		{"display_name": "Salary", "name": "salary", "field_type": "TEXT", "is_nullable": true, "max_repetitions": 3},
		{"display_name": "Note", "name": "note", "field_type": "TEXT", "is_nullable": true},
	} {
		rec = h.do(http.MethodPost, "/api/v1/schemas/tables/"+tbl.ID+"/columns", owner, col, nil)
		require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	}
	var inserted map[string]interface{}
	rec = h.do(http.MethodPost, "/api/v1/data/members", owner,
		map[string]string{"full_name": "Sophie", "salary": "1200", "salary[2]": "1300", "note": "first"}, &inserted)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	rowID := inserted["id"].(string)

	var created struct {
		ID string `json:"id"`
	}
	rec = h.do(http.MethodPost, "/api/v1/security/users", owner,
		map[string]interface{}{"username": "carla", "password": "carla-secret-pw", "role": "user"}, &created)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	carla := h.login(db, "carla", "carla-secret-pw")

	// A set that reads and writes the records, hides the salary and makes the
	// note view-only, given to carla.
	driver, err := h.mgr.DriverFor(t.Context(), db)
	require.NoError(t, err)
	actor := schema.PrivilegeSetActor{Full: true}
	svc := schema.NewService(driver)
	name, readWrite := "Reception", "read_write"
	set, err := svc.CreatePrivilegeSet(t.Context(), actor, schema.PrivilegeSetChanges{Name: &name, RecordsDefault: &readWrite})
	require.NoError(t, err)
	fieldIDs := map[string]string{}
	cols, err := driver.DB().QueryContext(t.Context(), `SELECT name, id FROM sys_columns WHERE table_id = '`+tbl.ID+`'`)
	require.NoError(t, err)
	for cols.Next() {
		var colName, colID string
		require.NoError(t, cols.Scan(&colName, &colID))
		fieldIDs[colName] = colID
	}
	require.NoError(t, cols.Close())
	require.NoError(t, svc.ReplacePrivilegeSetFields(t.Context(), actor, set.ID, []schema.PrivilegeSetFieldRule{
		{FieldID: fieldIDs["salary"], Access: schema.FieldNoAccess},
		{FieldID: fieldIDs["note"], Access: schema.FieldViewOnly},
	}))
	require.NoError(t, svc.AssignPrivilegeSet(t.Context(), actor, created.ID, set.ID))

	// Reads leave the hidden field out and keep the others, the view-only one too.
	var listed []map[string]interface{}
	rec = h.do(http.MethodGet, "/api/v1/data/members", carla, nil, &listed)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Len(t, listed, 1)
	assert.NotContains(t, listed[0], "salary")
	assert.NotContains(t, listed[0], "salary[2]", "a repetition of a hidden field is hidden too")
	assert.Equal(t, "first", listed[0]["note"])
	assert.Equal(t, "Sophie", listed[0]["full_name"])

	var one map[string]interface{}
	rec = h.do(http.MethodGet, "/api/v1/data/members/"+rowID, carla, nil, &one)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.NotContains(t, one, "salary")
	assert.NotContains(t, one, "salary[2]")

	// A find or a sort on the hidden field is refused: it would show what it hides.
	assert.Equal(t, http.StatusForbidden, h.do(http.MethodGet, "/api/v1/data/members?sort_by=salary", carla, nil, nil).Code)
	rec = h.do(http.MethodPost, "/api/v1/data/members/find", carla, map[string]interface{}{
		"requests": []map[string]interface{}{{"criteria": []map[string]interface{}{{"field_name": "salary", "operator": "=", "value": "1200"}}}},
	}, nil)
	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	rec = h.do(http.MethodPost, "/api/v1/data/members/find", carla, map[string]interface{}{
		"requests": []map[string]interface{}{},
		"options":  map[string]interface{}{"sort": []map[string]interface{}{{"field": "salary"}}},
	}, nil)
	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	var found []map[string]interface{}
	rec = h.do(http.MethodPost, "/api/v1/data/members/find", carla, map[string]interface{}{
		"requests": []map[string]interface{}{{"criteria": []map[string]interface{}{{"field_name": "note", "operator": "=", "value": "first"}}}},
	}, &found)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Len(t, found, 1)
	assert.NotContains(t, found[0], "salary")

	// A write to a hidden or view-only field is refused, and nothing is written.
	assert.Equal(t, http.StatusForbidden, h.do(http.MethodPost, "/api/v1/data/members", carla,
		map[string]string{"full_name": "Ana", "salary": "1"}, nil).Code)
	assert.Equal(t, http.StatusForbidden, h.do(http.MethodPost, "/api/v1/data/members", carla,
		map[string]string{"full_name": "Ana", "note": "x"}, nil).Code)
	assert.Equal(t, http.StatusForbidden, h.do(http.MethodPut, "/api/v1/data/members/"+rowID, carla,
		map[string]string{"salary": "5"}, nil).Code)
	assert.Equal(t, http.StatusForbidden, h.do(http.MethodPut, "/api/v1/data/members/"+rowID, carla,
		map[string]string{"note": "x"}, nil).Code)

	// A repetition key names its field: "note[1]" is the note, and "salary[2]" a
	// repetition of the salary, so they are refused as the fields are.
	for _, key := range []string{"note[1]", "salary[1]", "salary[2]", "Members::note", "Members::salary[2]"} {
		assert.Equal(t, http.StatusForbidden, h.do(http.MethodPut, "/api/v1/data/members/"+rowID, carla,
			map[string]string{key: "x"}, nil).Code, key)
		assert.Equal(t, http.StatusForbidden, h.do(http.MethodPost, "/api/v1/data/members", carla,
			map[string]string{"full_name": "Ana", key: "x"}, nil).Code, key)
	}
	assert.Equal(t, http.StatusForbidden, h.do(http.MethodGet, "/api/v1/data/members?sort_by=salary%5B2%5D", carla, nil, nil).Code)
	assert.Equal(t, http.StatusForbidden, h.do(http.MethodGet, "/api/v1/data/members?sort_by=Members::salary%5B2%5D", carla, nil, nil).Code)
	for _, fieldName := range []string{"salary[1]", "salary[2]", " Salary[2] "} {
		rec = h.do(http.MethodPost, "/api/v1/data/members/find", carla, map[string]interface{}{
			"requests": []map[string]interface{}{{"criteria": []map[string]interface{}{{"field_name": fieldName, "operator": "=", "value": "1200"}}}},
		}, nil)
		assert.Equal(t, http.StatusForbidden, rec.Code, fieldName)
	}
	var kept map[string]interface{}
	rec = h.do(http.MethodGet, "/api/v1/data/members/"+rowID, owner, nil, &kept)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, "first", kept["note"])
	assert.Equal(t, "1200", kept["salary"])
	assert.Equal(t, "1300", kept["salary[2]"])

	// A write to the modifiable field goes through, and the answer leaves the hidden one out.
	var inserted2 map[string]interface{}
	rec = h.do(http.MethodPost, "/api/v1/data/members", carla, map[string]string{"full_name": "Ana"}, &inserted2)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	assert.NotContains(t, inserted2, "salary")
	var updated map[string]interface{}
	rec = h.do(http.MethodPut, "/api/v1/data/members/"+rowID, carla, map[string]string{"full_name": "Sophie T"}, &updated)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.NotContains(t, updated, "salary")

	// A route with no field check does not run on the table: the summary and the
	// export would show the hidden field, and the owner keeps the route.
	assert.Equal(t, http.StatusForbidden, h.do(http.MethodPost, "/api/v1/data/members/summary", carla, map[string]interface{}{}, nil).Code)
	assert.NotEqual(t, http.StatusForbidden, h.do(http.MethodPost, "/api/v1/data/members/summary", owner, map[string]interface{}{}, nil).Code)

	// A delete writes no field, so it is not refused for the hidden field.
	assert.Equal(t, http.StatusNoContent, h.do(http.MethodDelete, "/api/v1/data/members/"+rowID, carla, nil, nil).Code)

	// The owner reads every field.
	var all []map[string]interface{}
	rec = h.do(http.MethodGet, "/api/v1/data/members", owner, nil, &all)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.NotEmpty(t, all)
	assert.Contains(t, all[0], "salary")
}
