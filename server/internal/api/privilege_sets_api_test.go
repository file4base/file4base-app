package api_test

import (
	"net/http"
	"testing"

	"github.com/file4base/file4base-app/server/internal/api"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestAPI_PrivilegeSets covers API 5.2: a set is read and changed as the
// caller's own set allows (6), a set in use is refused with the accounts that
// use it, and a retired route says so in its headers.
func TestAPI_PrivilegeSets(t *testing.T) {
	h := newAPIHarness(t, api.Options{AllowPublicDatabaseCreation: true})
	db := uniqueDB("f4b_ps_api")
	h.createDatabase(db, "alice", "alice-secret")
	owner := h.login(db, "alice", "alice-secret")

	var tbl struct {
		ID string `json:"id"`
	}
	rec := h.do(http.MethodPost, "/api/v1/schemas/tables", owner,
		map[string]string{"display_name": "Members", "custom_name": "members"}, &tbl)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())

	var sales struct {
		ID string `json:"id"`
	}
	rec = h.do(http.MethodPost, "/api/v1/security/privilege-sets", owner,
		map[string]interface{}{"name": "Sales", "records_default": "read_only"}, &sales)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())

	rec = h.do(http.MethodPost, "/api/v1/security/privilege-sets", owner, map[string]interface{}{"name": "sales"}, nil)
	assert.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())
	rec = h.do(http.MethodPost, "/api/v1/security/privilege-sets", owner,
		map[string]interface{}{"name": "Bad", "records_default": "everything"}, nil)
	assert.Equal(t, http.StatusUnprocessableEntity, rec.Code, rec.Body.String())

	var bob, carol struct {
		ID string `json:"id"`
	}
	rec = h.do(http.MethodPost, "/api/v1/security/users", owner,
		map[string]interface{}{"username": "bob", "password": "bob-secret-pw", "role": "admin"}, &bob)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	rec = h.do(http.MethodPost, "/api/v1/security/users", owner,
		map[string]interface{}{"username": "carol", "password": "carol-secret-pw", "role": "user"}, &carol)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	admin := h.login(db, "bob", "bob-secret-pw")
	user := h.login(db, "carol", "carol-secret-pw")

	// The admin's set designs and manages accounts, so it creates and reads sets.
	var clerk struct {
		ID string `json:"id"`
	}
	rec = h.do(http.MethodPost, "/api/v1/security/privilege-sets", admin,
		map[string]interface{}{"name": "Clerk", "records_default": "read_only"}, &clerk)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	rec = h.do(http.MethodGet, "/api/v1/security/privilege-sets", admin, nil, nil)
	assert.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	// An account whose set neither designs nor manages accounts reads nothing here.
	rec = h.do(http.MethodGet, "/api/v1/security/privilege-sets", user, nil, nil)
	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())

	// Assigning a set to carol, then a set in use cannot be deleted and names her.
	rec = h.do(http.MethodPut, "/api/v1/security/users/"+carol.ID+"/privilege-set", owner,
		map[string]string{"privilege_set_id": sales.ID}, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	rec = h.do(http.MethodDelete, "/api/v1/security/privilege-sets/"+sales.ID, owner, nil, nil)
	require.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), "carol")

	// Overrides: the admin writes table access within its own set, never a layout
	// override (owners only) and never a reserved setting.
	rec = h.do(http.MethodPut, "/api/v1/security/privilege-sets/"+clerk.ID+"/tables", admin,
		map[string]interface{}{"tables": []map[string]interface{}{{
			"table_id": tbl.ID, "view": "yes", "edit": "no", "delete": "no", "create": false, "fields_default": "modifiable",
		}}}, nil)
	assert.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	rec = h.do(http.MethodPut, "/api/v1/security/privilege-sets/"+clerk.ID+"/layouts", admin,
		map[string]interface{}{"layouts": []map[string]interface{}{}}, nil)
	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	rec = h.do(http.MethodPut, "/api/v1/security/privilege-sets/"+clerk.ID+"/tables", admin,
		map[string]interface{}{"tables": []map[string]interface{}{{
			"table_id": tbl.ID, "view": "limited", "edit": "no", "delete": "no", "create": false, "fields_default": "modifiable",
		}}}, nil)
	assert.Equal(t, http.StatusNotImplemented, rec.Code, rec.Body.String())

	var got struct {
		Tables []struct {
			TableID string `json:"table_id"`
			View    string `json:"view"`
		} `json:"tables"`
	}
	rec = h.do(http.MethodGet, "/api/v1/security/privilege-sets/"+clerk.ID+"/tables", owner, nil, &got)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Len(t, got.Tables, 1)
	assert.Equal(t, tbl.ID, got.Tables[0].TableID)

	// The built-in sets are fixed, and a copy of one is an editable set.
	var list struct {
		PrivilegeSets []struct {
			ID      string `json:"id"`
			Builtin string `json:"builtin"`
		} `json:"privilege_sets"`
	}
	rec = h.do(http.MethodGet, "/api/v1/security/privilege-sets", owner, nil, &list)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var full string
	for _, s := range list.PrivilegeSets {
		if s.Builtin == "full_access" {
			full = s.ID
		}
	}
	require.NotEmpty(t, full)
	rec = h.do(http.MethodPatch, "/api/v1/security/privilege-sets/"+full, owner,
		map[string]string{"description": "changed"}, nil)
	assert.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())
	rec = h.do(http.MethodPost, "/api/v1/security/privilege-sets/"+full+"/duplicate", owner, nil, nil)
	assert.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())

	// The retired routes answer Deprecation while they remain.
	rec = h.do(http.MethodGet, "/api/v1/security/privileges", owner, nil, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, "true", rec.Header().Get("Deprecation"))
}
