package api_test

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/file4base/file4base-app/server/internal/api"
	"github.com/file4base/file4base-app/server/internal/control"
	"github.com/file4base/file4base-app/server/internal/fmdapi"
	"github.com/file4base/file4base-app/server/internal/schema"
	"github.com/stretchr/testify/require"
)

func TestODataAPI_CRUDQueriesAndPrivileges(t *testing.T) {
	store, err := control.NewStore(":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { _ = store.Close() })

	db := uniqueDB("f4b_odata")
	h := newAPIHarness(t, api.Options{
		AllowPublicDatabaseCreation: true,
		ControlStore:                store,
		DataAPI: &fmdapi.Config{Databases: []fmdapi.DatabaseAlias{
			{Name: "SalesOData", Database: db},
		}},
	})
	h.createDatabase(db, "owner1", "owner1-secret")
	owner := h.login(db, "owner1", "owner1-secret")

	var tbl struct {
		ID string `json:"id"`
	}
	require.Equal(t, http.StatusCreated, h.do(http.MethodPost, "/api/v1/schemas/tables", owner,
		map[string]string{"display_name": "Orders", "custom_name": "orders"}, &tbl).Code)
	for _, col := range []map[string]any{
		{"display_name": "Code", "name": "code", "field_type": "TEXT"},
		{"display_name": "Amount", "name": "amount", "field_type": "NUMBER"},
		{"display_name": "Secret", "name": "secret", "field_type": "TEXT", "is_nullable": true},
		{"display_name": "ReadOnlyTag", "name": "ro_tag", "field_type": "TEXT", "is_nullable": true},
	} {
		require.Equal(t, http.StatusCreated, h.do(http.MethodPost, "/api/v1/schemas/tables/"+tbl.ID+"/columns", owner, col, nil).Code)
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

	// Create two local accounts: one with fmodata + field restrictions, one without fmodata.
	var noODataUser, odataUser struct {
		ID string `json:"id"`
	}
	require.Equal(t, http.StatusCreated, h.do(http.MethodPost, "/api/v1/security/users", owner,
		map[string]any{"username": "blocked_user", "password": "blocked-secret", "role": "user"}, &noODataUser).Code)
	require.Equal(t, http.StatusCreated, h.do(http.MethodPost, "/api/v1/security/users", owner,
		map[string]any{"username": "odata_user", "password": "odata-secret", "role": "user"}, &odataUser).Code)

	actor := schema.PrivilegeSetActor{Full: true}
	readWrite := "read_write"
	noODataSet, err := schemaSvc.CreatePrivilegeSet(t.Context(), actor, schema.PrivilegeSetChanges{
		Name: schemaStrPtr("NoODataSet"), RecordsDefault: &readWrite,
	})
	require.NoError(t, err)
	require.NoError(t, schemaSvc.AssignPrivilegeSet(t.Context(), actor, noODataUser.ID, noODataSet.ID))

	odataSet, err := schemaSvc.CreatePrivilegeSet(t.Context(), actor, schema.PrivilegeSetChanges{
		Name: schemaStrPtr("ODataSet"), RecordsDefault: &readWrite,
	})
	require.NoError(t, err)
	_, err = driver.DB().ExecContext(t.Context(),
		`UPDATE sys_privilege_sets SET fmodata = `+driver.Dialect().Placeholder(1)+` WHERE id = `+driver.Dialect().Placeholder(2),
		true, odataSet.ID)
	require.NoError(t, err)
	require.NoError(t, schemaSvc.ReplacePrivilegeSetFields(t.Context(), actor, odataSet.ID, []schema.PrivilegeSetFieldRule{
		{FieldID: colIDs["secret"], Access: schema.FieldNoAccess},
		{FieldID: colIDs["ro_tag"], Access: schema.FieldViewOnly},
	}))
	require.NoError(t, schemaSvc.AssignPrivilegeSet(t.Context(), actor, odataUser.ID, odataSet.ID))

	doOData := func(method, path, user, pass, body string) *httptest.ResponseRecorder {
		var rBody *strings.Reader
		if body != "" {
			rBody = strings.NewReader(body)
		} else {
			rBody = strings.NewReader("")
		}
		req := httptest.NewRequest(method, path, rBody)
		if user != "" {
			req.Header.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(user+":"+pass)))
		}
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		rec := httptest.NewRecorder()
		h.router.ServeHTTP(rec, req)
		return rec
	}

	// Unauthenticated -> 401
	unauth := doOData(http.MethodGet, "/fmi/odata/v4/SalesOData", "", "", "")
	require.Equal(t, http.StatusUnauthorized, unauth.Code)
	require.Equal(t, "4.0", unauth.Header().Get("OData-Version"))

	// Account without fmodata -> 403
	denied := doOData(http.MethodGet, "/fmi/odata/v4/SalesOData", "blocked_user", "blocked-secret", "")
	require.Equal(t, http.StatusForbidden, denied.Code, denied.Body.String())

	// Owner can always access service document and seed records cleanly.
	svcDoc := doOData(http.MethodGet, "/fmi/odata/v4/SalesOData", "odata_user", "odata-secret", "")
	require.Equal(t, http.StatusOK, svcDoc.Code, svcDoc.Body.String())
	require.Contains(t, svcDoc.Body.String(), `"name":"Orders"`)

	// $metadata excludes no_access Secret field.
	meta := doOData(http.MethodGet, "/fmi/odata/v4/SalesOData/$metadata", "odata_user", "odata-secret", "")
	require.Equal(t, http.StatusOK, meta.Code, meta.Body.String())
	require.Contains(t, meta.Body.String(), `<Property Name="Code" Type="Edm.String"/>`)
	require.NotContains(t, meta.Body.String(), `Name="Secret"`)

	// Create 3 rows as owner (including Secret).
	c1 := doOData(http.MethodPost, "/fmi/odata/v4/SalesOData/Orders", "owner1", "owner1-secret",
		`{"Code":"O-10","Amount":50,"Secret":"top-secret","ReadOnlyTag":"seed"}`)
	require.Equal(t, http.StatusCreated, c1.Code, c1.Body.String())
	c2 := doOData(http.MethodPost, "/fmi/odata/v4/SalesOData/Orders", "owner1", "owner1-secret",
		`{"Code":"O-20","Amount":150,"Secret":"hidden-2","ReadOnlyTag":"seed"}`)
	require.Equal(t, http.StatusCreated, c2.Code, c2.Body.String())
	c3 := doOData(http.MethodPost, "/fmi/odata/v4/SalesOData/Orders", "owner1", "owner1-secret",
		`{"Code":"O-30","Amount":250,"Secret":"hidden-3","ReadOnlyTag":"seed"}`)
	require.Equal(t, http.StatusCreated, c3.Code, c3.Body.String())

	var created2 map[string]any
	require.NoError(t, json.Unmarshal(c2.Body.Bytes(), &created2))
	id2 := created2["id"].(string)

	// Collection query as odata_user with $filter, $orderby, $select, $count, $top, $skip.
	colRec := doOData(http.MethodGet,
		"/fmi/odata/v4/SalesOData/Orders?$filter=Amount%20ge%20150&$orderby=Amount%20desc&$select=Code,Amount&$count=true&$top=1&$skip=1",
		"odata_user", "odata-secret", "")
	require.Equal(t, http.StatusOK, colRec.Code, colRec.Body.String())
	var colPayload struct {
		Count int              `json:"@odata.count"`
		Value []map[string]any `json:"value"`
	}
	require.NoError(t, json.Unmarshal(colRec.Body.Bytes(), &colPayload))
	require.Equal(t, 2, colPayload.Count)
	require.Len(t, colPayload.Value, 1)
	require.Equal(t, "O-20", colPayload.Value[0]["Code"])
	_, leakedSecret := colPayload.Value[0]["Secret"]
	require.False(t, leakedSecret)

	// $count resource returns plain text count.
	cntRec := doOData(http.MethodGet, "/fmi/odata/v4/SalesOData/Orders/$count?$filter=Amount%20gt%20100", "odata_user", "odata-secret", "")
	require.Equal(t, http.StatusOK, cntRec.Code)
	require.Equal(t, "2", strings.TrimSpace(cntRec.Body.String()))

	// Accessing no_access field in $select or $filter returns 403.
	require.Equal(t, http.StatusForbidden, doOData(http.MethodGet, "/fmi/odata/v4/SalesOData/Orders?$select=Secret", "odata_user", "odata-secret", "").Code)
	require.Equal(t, http.StatusForbidden, doOData(http.MethodGet, "/fmi/odata/v4/SalesOData/Orders?$filter=Secret%20eq%20'x'", "odata_user", "odata-secret", "").Code)

	// Single entity GET strips no_access fields; view_only field refuses PATCH (403).
	one := doOData(http.MethodGet, "/fmi/odata/v4/SalesOData/Orders('"+id2+"')", "odata_user", "odata-secret", "")
	require.Equal(t, http.StatusOK, one.Code, one.Body.String())
	require.NotContains(t, one.Body.String(), `"Secret"`)

	roPatch := doOData(http.MethodPatch, "/fmi/odata/v4/SalesOData/Orders('"+id2+"')", "odata_user", "odata-secret", `{"ReadOnlyTag":"x"}`)
	require.Equal(t, http.StatusForbidden, roPatch.Code, roPatch.Body.String())

	// Modifiable field PATCH and DELETE work cleanly.
	okPatch := doOData(http.MethodPatch, "/fmi/odata/v4/SalesOData/Orders('"+id2+"')", "odata_user", "odata-secret", `{"Amount":175}`)
	require.Equal(t, http.StatusOK, okPatch.Code, okPatch.Body.String())
	require.Contains(t, okPatch.Body.String(), "175")

	delRec := doOData(http.MethodDelete, "/fmi/odata/v4/SalesOData/Orders('"+id2+"')", "odata_user", "odata-secret", "")
	require.Equal(t, http.StatusNoContent, delRec.Code, delRec.Body.String())

	goneRec := doOData(http.MethodGet, "/fmi/odata/v4/SalesOData/Orders('"+id2+"')", "odata_user", "odata-secret", "")
	require.Equal(t, http.StatusNotFound, goneRec.Code)
}

func schemaStrPtr(s string) *string { return &s }
