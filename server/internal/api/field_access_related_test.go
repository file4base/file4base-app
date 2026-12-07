package api_test

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/file4base/file4base-app/server/internal/api"
	"github.com/file4base/file4base-app/server/internal/fmdapi"
	"github.com/file4base/file4base-app/server/internal/schema"
	"github.com/file4base/file4base-app/server/internal/transfer"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestAPI_FieldAccessRelatedCalcsSQLValueListsSerialsTransfers exercises
// privilege-set field restrictions (#233) across related reads/writes/finds,
// same-table & related calculations, /evaluate, ExecuteSQL, value lists,
// serial number endpoints, and transfers.
func TestAPI_FieldAccessRelatedCalcsSQLValueListsSerialsTransfers(t *testing.T) {
	h := newAPIHarness(t, api.Options{AllowPublicDatabaseCreation: true})
	db := uniqueDB("f4b_fa_rel")
	h.createDatabase(db, "alice", "alice-secret")
	owner := h.login(db, "alice", "alice-secret")

	// Parent table: companies (id, cname, secret_note [no_access], calc_self_secret, calc_rel_secret, calc_sql_star, calc_sql_col)
	var compTbl struct {
		ID string `json:"id"`
	}
	rec := h.do(http.MethodPost, "/api/v1/schemas/tables", owner,
		map[string]string{"display_name": "Companies", "custom_name": "companies"}, &compTbl)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())

	// Child table: contacts (id, company_id, contact_name, salary [no_access], badge [view_only], serial_code)
	var contTbl struct {
		ID string `json:"id"`
	}
	rec = h.do(http.MethodPost, "/api/v1/schemas/tables", owner,
		map[string]string{"display_name": "Contacts", "custom_name": "contacts"}, &contTbl)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())

	for _, col := range []map[string]interface{}{
		{"display_name": "Company Name", "name": "cname", "field_type": "TEXT"},
		{"display_name": "Secret Note", "name": "secret_note", "field_type": "TEXT", "is_nullable": true},
	} {
		rec = h.do(http.MethodPost, "/api/v1/schemas/tables/"+compTbl.ID+"/columns", owner, col, nil)
		require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	}

	for _, col := range []map[string]interface{}{
		{"display_name": "Company ID", "name": "company_id", "field_type": "TEXT"},
		{"display_name": "Contact Name", "name": "contact_name", "field_type": "TEXT"},
		{"display_name": "Salary", "name": "salary", "field_type": "NUMBER", "is_nullable": true},
		{"display_name": "Badge", "name": "badge", "field_type": "TEXT", "is_nullable": true},
		{
			"display_name": "Serial Code",
			"name":         "serial_code",
			"field_type":   "TEXT",
			"is_nullable":  true,
			"default_value": `{"serial_enabled":true,"serial_next":"C-001","serial_increment":1}`,
		},
	} {
		rec = h.do(http.MethodPost, "/api/v1/schemas/tables/"+contTbl.ID+"/columns", owner, col, nil)
		require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	}

	// Table occurrences and relationship Companies -> Contacts on cname = company_id
	var occs []schema.TableOccurrence
	require.Equal(t, http.StatusOK, h.do(http.MethodGet, "/api/v1/occurrences", owner, nil, &occs).Code)
	occByTable := map[string]string{}
	for _, o := range occs {
		occByTable[o.BaseTableID] = o.ID
	}
	compOccID := occByTable[compTbl.ID]
	contOccID := occByTable[contTbl.ID]
	require.NotEmpty(t, compOccID)
	require.NotEmpty(t, contOccID)

	driver, err := h.mgr.DriverFor(t.Context(), db)
	require.NoError(t, err)
	schemaSvc := schema.NewService(driver)
	colIDs := map[string]string{}
	rows, err := driver.DB().QueryContext(t.Context(), `SELECT name, id FROM sys_columns`)
	require.NoError(t, err)
	for rows.Next() {
		var name, id string
		require.NoError(t, rows.Scan(&name, &id))
		colIDs[name] = id
	}
	require.NoError(t, rows.Close())

	var rel struct {
		ID string `json:"id"`
	}
	rec = h.do(http.MethodPost, "/api/v1/schemas/relationships", owner, map[string]interface{}{
		"left_occurrence_id":  compOccID,
		"right_occurrence_id": contOccID,
		"left_column_id":      colIDs["cname"],
		"right_column_id":     colIDs["company_id"],
		"allow_creation":      true,
	}, &rel)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())

	// Unstored calculations on Companies reading restricted fields.
	for _, col := range []map[string]interface{}{
		{
			"display_name":        "Calc Own Secret",
			"name":                "calc_own_secret",
			"field_type":          "CALCULATION",
			"is_nullable":         true,
			"calculation_formula": `{"formula":"Upper ( secret_note )","result_type":"text","stored":false}`,
		},
		{
			"display_name":        "Calc Rel Salary",
			"name":                "calc_rel_salary",
			"field_type":          "CALCULATION",
			"is_nullable":         true,
			"calculation_formula": `{"formula":"List ( Contacts::salary )","result_type":"text","stored":false}`,
		},
		{
			"display_name":        "Calc Rel Name",
			"name":                "calc_rel_name",
			"field_type":          "CALCULATION",
			"is_nullable":         true,
			"calculation_formula": `{"formula":"List ( Contacts::contact_name )","result_type":"text","stored":false}`,
		},
		{
			"display_name":        "Calc SQL Col",
			"name":                "calc_sql_col",
			"field_type":          "CALCULATION",
			"is_nullable":         true,
			"calculation_formula": `{"formula":"ExecuteSQL ( \"SELECT salary FROM Contacts\" ; \"\" ; \"\" )","result_type":"text","stored":false}`,
		},
		{
			"display_name":        "Calc SQL Star",
			"name":                "calc_sql_star",
			"field_type":          "CALCULATION",
			"is_nullable":         true,
			"calculation_formula": `{"formula":"ExecuteSQL ( \"SELECT * FROM Contacts ORDER BY contact_name\" ; \"|\" ; \"\" )","result_type":"text","stored":false}`,
		},
	} {
		rec = h.do(http.MethodPost, "/api/v1/schemas/tables/"+compTbl.ID+"/columns", owner, col, nil)
		require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	}

	// Value list on Contacts.salary (hidden) and Contacts.contact_name (visible).
	var hiddenVL, visibleVL struct {
		ID string `json:"id"`
	}

	rec = h.do(http.MethodPost, "/api/v1/value-lists", owner, map[string]interface{}{
		"name":             "Salaries",
		"kind":             "field",
		"source_table_id":  contTbl.ID,
		"source_column_id": colIDs["salary"],
	}, &hiddenVL)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	rec = h.do(http.MethodPost, "/api/v1/value-lists", owner, map[string]interface{}{
		"name":             "ContactNames",
		"kind":             "field",
		"source_table_id":  contTbl.ID,
		"source_column_id": colIDs["contact_name"],
	}, &visibleVL)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())

	// Seed records as owner.
	var comp map[string]interface{}
	rec = h.do(http.MethodPost, "/api/v1/data/companies", owner,
		map[string]string{"cname": "Acme", "secret_note": "top-secret"}, &comp)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	compID := fmt.Sprint(comp["id"])

	var cont1 map[string]interface{}
	rec = h.do(http.MethodPost, "/api/v1/data/contacts", owner,
		map[string]interface{}{"company_id": "Acme", "contact_name": "Bob", "salary": "95000", "badge": "B-10"}, &cont1)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	cont1ID := fmt.Sprint(cont1["id"])

	// Create restricted user carla and grant bulk_export + bulk_import via custom privilege set.
	var carlaUser struct {
		ID string `json:"id"`
	}
	rec = h.do(http.MethodPost, "/api/v1/security/users", owner,
		map[string]interface{}{"username": "carla", "password": "carla-secret-pw", "role": "user"}, &carlaUser)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	carla := h.login(db, "carla", "carla-secret-pw")

	actor := schema.PrivilegeSetActor{Full: true}
	setName, readWrite := "Staff", "read_write"
	yes := true
	set, err := schemaSvc.CreatePrivilegeSet(t.Context(), actor, schema.PrivilegeSetChanges{
		Name: &setName, RecordsDefault: &readWrite, BulkExport: &yes, BulkImport: &yes,
	})
	require.NoError(t, err)
	require.NoError(t, schemaSvc.ReplacePrivilegeSetFields(t.Context(), actor, set.ID, []schema.PrivilegeSetFieldRule{
		{FieldID: colIDs["secret_note"], Access: schema.FieldNoAccess},
		{FieldID: colIDs["salary"], Access: schema.FieldNoAccess},
		{FieldID: colIDs["badge"], Access: schema.FieldViewOnly},
	}))
	require.NoError(t, schemaSvc.AssignPrivilegeSet(t.Context(), actor, carlaUser.ID, set.ID))

	// 1. Unstored calculations + ExecuteSQL respect field access.
	var compAsOwner, compAsCarla map[string]interface{}
	require.Equal(t, http.StatusOK, h.do(http.MethodGet, "/api/v1/data/companies/"+compID, owner, nil, &compAsOwner).Code)
	assert.Equal(t, "TOP-SECRET", compAsOwner["calc_own_secret"])
	assert.Equal(t, "95000", fmt.Sprint(compAsOwner["calc_rel_salary"]))
	assert.Equal(t, "95000", compAsOwner["calc_sql_col"])

	require.Equal(t, http.StatusOK, h.do(http.MethodGet, "/api/v1/data/companies/"+compID, carla, nil, &compAsCarla).Code)
	assert.NotContains(t, compAsCarla, "secret_note")
	assert.Nil(t, compAsCarla["calc_own_secret"], "unstored calc reading own no_access field must evaluate to empty")
	assert.Nil(t, compAsCarla["calc_rel_salary"], "unstored calc reading related no_access field must evaluate to empty")
	assert.Equal(t, "Bob", compAsCarla["calc_rel_name"], "unstored calc reading permitted related field still succeeds")
	assert.Equal(t, "?", compAsCarla["calc_sql_col"], "ExecuteSQL naming a no_access column must answer ?")
	assert.NotContains(t, fmt.Sprint(compAsCarla["calc_sql_star"]), "95000", "ExecuteSQL SELECT * must omit no_access columns")

	// 2. /evaluate works on tables with no_access fields while enforcing access on referenced fields.
	var evalResp struct {
		Results []map[string]interface{} `json:"results"`
	}
	rec = h.do(http.MethodPost, "/api/v1/data/companies/evaluate", carla, map[string]interface{}{
		"record_id":  compID,
		"expression": "cname",
	}, &evalResp)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Len(t, evalResp.Results, 1)
	assert.Equal(t, "Acme", evalResp.Results[0]["text"])

	rec = h.do(http.MethodPost, "/api/v1/data/companies/evaluate", carla, map[string]interface{}{
		"record_id":  compID,
		"expression": "secret_note",
	}, &evalResp)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Len(t, evalResp.Results, 1)
	assert.Contains(t, fmt.Sprint(evalResp.Results[0]["error"]), "<No Access>")

	// 3. Related reads succeed despite no_access fields, stripping hidden fields and refusing hidden sorts.
	var relatedList []map[string]interface{}
	rec = h.do(http.MethodGet, "/api/v1/data/companies/"+compID+"/related?relationship="+rel.ID, carla, nil, &relatedList)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Len(t, relatedList, 1)
	assert.Equal(t, "Bob", relatedList[0]["contact_name"])
	assert.Equal(t, "B-10", relatedList[0]["badge"])
	assert.NotContains(t, relatedList[0], "salary")

	assert.Equal(t, http.StatusForbidden,
		h.do(http.MethodGet, "/api/v1/data/companies/"+compID+"/related?relationship="+rel.ID+"&sort=salary", carla, nil, nil).Code)

	var batchResp struct {
		Records map[string][]map[string]interface{} `json:"records"`
	}
	rec = h.do(http.MethodPost, "/api/v1/data/companies/related", carla, map[string]interface{}{
		"relationship": rel.ID,
		"record_ids":   []string{compID},
	}, &batchResp)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Len(t, batchResp.Records[compID], 1)
	assert.NotContains(t, batchResp.Records[compID][0], "salary")

	// FirstRelatedAlong + RelatedAlong + 409 related_changed stripping.
	var firstAlong struct {
		Records map[string]map[string]interface{} `json:"records"`
	}
	rec = h.do(http.MethodPost, "/api/v1/data/companies/related-first", carla, map[string]interface{}{
		"path":       []string{"Contacts"},
		"record_ids": []string{compID},
	}, &firstAlong)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.NotNil(t, firstAlong.Records[compID])
	assert.NotContains(t, firstAlong.Records[compID], "salary")

	var alongResp struct {
		Records []map[string]interface{} `json:"records"`
	}
	rec = h.do(http.MethodPost, "/api/v1/data/companies/related-along", carla, map[string]interface{}{
		"path":      []string{"Contacts"},
		"record_id": compID,
	}, &alongResp)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Len(t, alongResp.Records, 1)
	assert.NotContains(t, alongResp.Records[0], "salary")
	assert.Equal(t, http.StatusForbidden, h.do(http.MethodPost, "/api/v1/data/companies/related-along", carla, map[string]interface{}{
		"path":      []string{"Contacts"},
		"record_id": compID,
		"sort":      []string{"salary"},
	}, nil).Code)

	// 4. Related create/update enforce field access and 409 related_changed strips hidden current fields.
	assert.Equal(t, http.StatusForbidden, h.do(http.MethodPost, "/api/v1/data/companies/"+compID+"/related?relationship="+rel.ID, carla,
		map[string]interface{}{"contact_name": "Eva", "salary": "10"}, nil).Code)
	assert.Equal(t, http.StatusForbidden, h.do(http.MethodPost, "/api/v1/data/companies/"+compID+"/related?relationship="+rel.ID, carla,
		map[string]interface{}{"contact_name": "Eva", "badge": "X"}, nil).Code)

	var createdRel map[string]interface{}
	rec = h.do(http.MethodPost, "/api/v1/data/companies/"+compID+"/related?relationship="+rel.ID, carla,
		map[string]interface{}{"contact_name": "Eva"}, &createdRel)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	assert.NotContains(t, createdRel, "salary")

	var changedBody map[string]interface{}
	rec = h.do(http.MethodPost, "/api/v1/data/companies/related-first/update", carla, map[string]interface{}{
		"path":      []string{"Contacts"},
		"record_id": compID,
		"expect_id": "00000000-0000-0000-0000-000000000000",
		"record":    map[string]interface{}{"contact_name": "Bobby"},
	}, &changedBody)
	require.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())
	currentRec, ok := changedBody["current"].(map[string]interface{})
	require.True(t, ok)
	assert.NotContains(t, currentRec, "salary")

	// Update allowed field through related-first/update works.
	rec = h.do(http.MethodPost, "/api/v1/data/companies/related-first/update", carla, map[string]interface{}{
		"path":      []string{"Contacts"},
		"record_id": compID,
		"expect_id": cont1ID,
		"record":    map[string]interface{}{"contact_name": "Bobby"},
	}, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	// 5. Related find criteria refuse no_access target fields (single-hop and occurrence_path), allow permitted ones.
	assert.Equal(t, http.StatusForbidden, h.do(http.MethodPost, "/api/v1/data/companies/find", carla, map[string]interface{}{
		"requests": []map[string]interface{}{{
			"criteria": []map[string]interface{}{{
				"field_name":      "salary",
				"operator":        "=",
				"value":           "95000",
				"relationship_id": rel.ID,
			}},
		}},
	}, nil).Code)
	assert.Equal(t, http.StatusForbidden, h.do(http.MethodPost, "/api/v1/data/companies/find", carla, map[string]interface{}{
		"requests": []map[string]interface{}{{
			"criteria": []map[string]interface{}{{
				"field_name":      "salary",
				"operator":        "=",
				"value":           "95000",
				"occurrence_path": []string{"Contacts"},
			}},
		}},
	}, nil).Code)
	var foundByRel []map[string]interface{}
	rec = h.do(http.MethodPost, "/api/v1/data/companies/find", carla, map[string]interface{}{
		"requests": []map[string]interface{}{{
			"criteria": []map[string]interface{}{{
				"field_name":      "contact_name",
				"operator":        "=",
				"value":           "Bobby",
				"relationship_id": rel.ID,
			}},
		}},
	}, &foundByRel)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Len(t, foundByRel, 1)
	assert.NotContains(t, foundByRel[0], "secret_note")

	// 6. Value lists return empty items for hidden fields, real items for visible fields.
	var vlResp struct {
		Items []interface{} `json:"items"`
	}
	rec = h.do(http.MethodGet, "/api/v1/value-lists/"+hiddenVL.ID+"/values", carla, nil, &vlResp)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Empty(t, vlResp.Items)

	rec = h.do(http.MethodGet, "/api/v1/value-lists/"+visibleVL.ID+"/values", carla, nil, &vlResp)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.NotEmpty(t, vlResp.Items)

	// 7. Serial endpoints check field access (allowed on visible, 403 on view-only write / hidden read).
	var serialResp map[string]interface{}
	rec = h.do(http.MethodGet, "/api/v1/data/contacts/serials/serial_code", carla, nil, &serialResp)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, "C-003", serialResp["next_value"])
	assert.Equal(t, http.StatusForbidden, h.do(http.MethodPut, "/api/v1/data/contacts/serials/badge", carla,
		map[string]interface{}{"next_value": "B-99"}, nil).Code)
	assert.Equal(t, http.StatusForbidden, h.do(http.MethodGet, "/api/v1/data/contacts/serials/salary", carla, nil, nil).Code)

	// 8. Transfer CheckEnd refuses tables with restricted fields for non-admins.
	err = transfer.CheckEnd(t.Context(), driver, transfer.Account{ID: carlaUser.ID, Role: "user", Name: "carla"},
		db, "bulk_export", "contacts", false)
	require.ErrorIs(t, err, transfer.ErrNotAuthorized)
}

// TestDataAPI_LayoutMetadataEmitsNoAccess verifies that GET /fmi/data/{version}/databases/{db}/layouts/{layout}
// emits FileMaker Server's exact <No Access> metadata object in both fieldMetaData
// and portalMetaData when a field is restricted to no_access (#233).
func TestDataAPI_LayoutMetadataEmitsNoAccess(t *testing.T) {
	db := uniqueDB("f4b_dapi_noacc")
	h := newAPIHarness(t, api.Options{
		AllowPublicDatabaseCreation: true,
		DataAPI: &fmdapi.Config{Databases: []fmdapi.DatabaseAlias{
			{Name: db, Database: db},
		}},
	})
	h.createDatabase(db, "alice", "alice-secret")
	owner := h.login(db, "alice", "alice-secret")

	var compTbl, contTbl struct {
		ID string `json:"id"`
	}
	require.Equal(t, http.StatusCreated, h.do(http.MethodPost, "/api/v1/schemas/tables", owner,
		map[string]string{"display_name": "Companies", "custom_name": "companies"}, &compTbl).Code)
	require.Equal(t, http.StatusCreated, h.do(http.MethodPost, "/api/v1/schemas/tables", owner,
		map[string]string{"display_name": "Contacts", "custom_name": "contacts"}, &contTbl).Code)
	for _, col := range []map[string]interface{}{
		{"display_name": "Name", "name": "cname", "field_type": "TEXT"},
		{"display_name": "SecretNote", "name": "secret_note", "field_type": "TEXT", "is_nullable": true},
	} {
		require.Equal(t, http.StatusCreated, h.do(http.MethodPost, "/api/v1/schemas/tables/"+compTbl.ID+"/columns", owner, col, nil).Code)
	}
	for _, col := range []map[string]interface{}{
		{"display_name": "CompanyID", "name": "company_id", "field_type": "TEXT"},
		{"display_name": "Salary", "name": "salary", "field_type": "TEXT", "is_nullable": true},
	} {
		require.Equal(t, http.StatusCreated, h.do(http.MethodPost, "/api/v1/schemas/tables/"+contTbl.ID+"/columns", owner, col, nil).Code)
	}

	driver, err := h.mgr.DriverFor(t.Context(), db)
	require.NoError(t, err)
	schemaSvc := schema.NewService(driver)
	colIDs := map[string]string{}
	rows, err := driver.DB().QueryContext(t.Context(), `SELECT name, id FROM sys_columns`)
	require.NoError(t, err)
	for rows.Next() {
		var n, id string
		require.NoError(t, rows.Scan(&n, &id))
		colIDs[n] = id
	}
	require.NoError(t, rows.Close())

	var occs []schema.TableOccurrence
	require.Equal(t, http.StatusOK, h.do(http.MethodGet, "/api/v1/occurrences", owner, nil, &occs).Code)
	occByTable := map[string]string{}
	for _, o := range occs {
		occByTable[o.BaseTableID] = o.ID
	}
	require.Equal(t, http.StatusCreated, h.do(http.MethodPost, "/api/v1/schemas/relationships", owner, map[string]interface{}{
		"left_occurrence_id":  occByTable[compTbl.ID],
		"right_occurrence_id": occByTable[contTbl.ID],
		"left_column_id":      colIDs["cname"],
		"right_column_id":     colIDs["company_id"],
	}, nil).Code)

	layoutDef := `{
		"objects": [
			{"id":"f1","type":"field","x":10,"y":10,"width":100,"height":24,"field_binding":{"field_name":"cname"}},
			{"id":"f2","type":"field","x":10,"y":40,"width":100,"height":24,"field_binding":{"field_name":"secret_note"}},
			{"id":"p1","type":"portal","name":"Contacts","x":10,"y":80,"width":300,"height":120,"portal_config":{"occurrence":"contacts"}},
			{"id":"pf1","type":"field","x":20,"y":90,"width":100,"height":20,"portal":"p1","field_binding":{"field_name":"salary","table_occurrence":"contacts"}}
		]
	}`
	require.Equal(t, http.StatusCreated, h.do(http.MethodPost, "/api/v1/layouts", owner, map[string]interface{}{
		"name":                "CompanyCard",
		"table_occurrence_id": occByTable[compTbl.ID],
		"definition":          json.RawMessage(layoutDef),
	}, nil).Code)

	var carlaUser struct {
		ID string `json:"id"`
	}
	require.Equal(t, http.StatusCreated, h.do(http.MethodPost, "/api/v1/security/users", owner,
		map[string]interface{}{"username": "carla", "password": "carla-secret-pw", "role": "user"}, &carlaUser).Code)

	actor := schema.PrivilegeSetActor{Full: true}
	setName, readWrite, fmRest := "DataAPIRestricted", "read_write", true
	set, err := schemaSvc.CreatePrivilegeSet(t.Context(), actor, schema.PrivilegeSetChanges{
		Name: &setName, RecordsDefault: &readWrite, FMRest: &fmRest,
	})
	require.NoError(t, err)
	require.NoError(t, schemaSvc.ReplacePrivilegeSetFields(t.Context(), actor, set.ID, []schema.PrivilegeSetFieldRule{
		{FieldID: colIDs["secret_note"], Access: schema.FieldNoAccess},
		{FieldID: colIDs["salary"], Access: schema.FieldNoAccess},
	}))
	require.NoError(t, schemaSvc.AssignPrivilegeSet(t.Context(), actor, carlaUser.ID, set.ID))
	require.Equal(t, http.StatusOK, h.do(http.MethodPut, "/api/v1/security/privileges", owner,
		map[string]interface{}{"user": map[string]interface{}{"fmrest": true}}, nil).Code)

	// Sign in via Data API as carla and fetch layout metadata.
	creds := base64.StdEncoding.EncodeToString([]byte("carla:carla-secret-pw"))
	loginReq := httptest.NewRequest(http.MethodPost, "/fmi/data/vLatest/databases/"+db+"/sessions", http.NoBody)
	loginReq.Header.Set("Authorization", "Basic "+creds)
	loginReq.Header.Set("Content-Type", "application/json")
	loginRec := httptest.NewRecorder()
	h.router.ServeHTTP(loginRec, loginReq)
	require.Equal(t, http.StatusOK, loginRec.Code, loginRec.Body.String())
	var loginPayload struct {
		Response struct {
			Token string `json:"token"`
		} `json:"response"`
	}
	require.NoError(t, json.Unmarshal(loginRec.Body.Bytes(), &loginPayload))

	metaReq := httptest.NewRequest(http.MethodGet, "/fmi/data/vLatest/databases/"+db+"/layouts/CompanyCard", nil)
	metaReq.Header.Set("Authorization", "Bearer "+loginPayload.Response.Token)
	metaRec := httptest.NewRecorder()
	h.router.ServeHTTP(metaRec, metaReq)
	require.Equal(t, http.StatusOK, metaRec.Code, metaRec.Body.String())

	var metaPayload struct {
		Response struct {
			FieldMetaData  []map[string]interface{}            `json:"fieldMetaData"`
			PortalMetaData map[string][]map[string]interface{} `json:"portalMetaData"`
		} `json:"response"`
	}
	require.NoError(t, json.Unmarshal(metaRec.Body.Bytes(), &metaPayload))
	require.Len(t, metaPayload.Response.FieldMetaData, 2)
	assert.Equal(t, "Name", metaPayload.Response.FieldMetaData[0]["name"])
	assert.Equal(t, "<No Access>", metaPayload.Response.FieldMetaData[1]["name"])
	assert.Equal(t, "normal", metaPayload.Response.FieldMetaData[1]["type"])
	assert.Equal(t, "editText", metaPayload.Response.FieldMetaData[1]["displayType"])
	require.Len(t, metaPayload.Response.PortalMetaData["Contacts"], 1)
	assert.Equal(t, "<No Access>", metaPayload.Response.PortalMetaData["Contacts"][0]["name"])
}
