package api_test

import (
	"net/http"
	"testing"

	"github.com/file4base/file4base-app/server/internal/api"
	"github.com/file4base/file4base-app/server/internal/designreport"
	"github.com/file4base/file4base-app/server/internal/schema"
	"github.com/stretchr/testify/require"
)

func TestAPI_DeclarativeDesignPlanAndApply(t *testing.T) {
	db := uniqueDB("f4b_design_apply")
	h := newAPIHarness(t, api.Options{AllowPublicDatabaseCreation: true})
	h.createDatabase(db, "owner1", "owner1-pw")
	owner := h.login(db, "owner1", "owner1-pw")

	// Seed an initial table + field + layout + script.
	var tbl struct {
		ID string `json:"id"`
	}
	require.Equal(t, http.StatusCreated, h.do(http.MethodPost, "/api/v1/schemas/tables", owner,
		map[string]string{"display_name": "Items", "custom_name": "items"}, &tbl).Code)
	require.Equal(t, http.StatusCreated, h.do(http.MethodPost, "/api/v1/schemas/tables/"+tbl.ID+"/columns", owner,
		map[string]any{"display_name": "Title", "name": "title", "field_type": "TEXT"}, nil).Code)
	require.Equal(t, http.StatusCreated, h.do(http.MethodPost, "/api/v1/schemas/tables/"+tbl.ID+"/columns", owner,
		map[string]any{"display_name": "TempNote", "name": "temp_note", "field_type": "TEXT", "is_nullable": true}, nil).Code)

	// 1. Export declarative design JSON via design-report.
	var rep designreport.Report
	rec := h.do(http.MethodGet, "/api/v1/solutions/design-report?format=json", owner, nil, &rep)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Equal(t, designreport.ReportFormat, rep.Format)

	// 2. Plan identical report -> empty diff.
	var emptyPlan struct {
		Valid bool              `json:"valid"`
		Plan  designreport.Plan `json:"plan"`
	}
	require.Equal(t, http.StatusOK, h.do(http.MethodPost, "/api/v1/solutions/design-plan", owner, rep, &emptyPlan).Code)
	require.True(t, emptyPlan.Valid)
	require.Empty(t, emptyPlan.Plan.Changes)

	// 3. Mutate the JSON design: add a table + layout + value list + script, add a column, delete TempNote.
	des := rep
	keptFields := make([]designreport.Field, 0, len(des.Tables[0].Fields))
	for _, f := range des.Tables[0].Fields {
		if f.Name != "temp_note" {
			keptFields = append(keptFields, f)
		}
	}
	keptFields = append(keptFields, designreport.Field{
		Name: "sku", DisplayName: "SKU", Type: "TEXT", Nullable: true,
	})
	des.Tables[0].Fields = keptFields
	des.Tables = append(des.Tables, designreport.Table{
		Name:        "logs",
		DisplayName: "Logs",
		Fields: []designreport.Field{
			{Name: "message", DisplayName: "Message", Type: "TEXT", Nullable: true},
		},
	})
	des.Occurrences = append(des.Occurrences, designreport.Occurrence{Name: "Logs", BaseTable: "logs"})
	des.ValueLists = append(des.ValueLists, designreport.ValueList{
		Name: "Priorities", Kind: "custom", Values: []string{"Low", "High"},
	})
	des.Layouts = append(des.Layouts, designreport.Layout{
		Name: "LogsCard", Occurrence: "Logs",
		DefinitionJSON: designreport.JSONValue{Value: map[string]any{"objects": []any{}}},
	})
	des.Scripts = append(des.Scripts, designreport.Script{
		Name: "Ping", Active: true,
		Steps: []designreport.Step{
			{Sequence: 1, Type: "Exit Script", Enabled: true, ParametersJSON: designreport.JSONValue{Value: map[string]any{"result": `"pong"`}}},
		},
	})

	var planResp struct {
		Valid bool              `json:"valid"`
		Plan  designreport.Plan `json:"plan"`
	}
	planRec := h.do(http.MethodPost, "/api/v1/solutions/design-plan", owner, des, &planResp)
	require.Equal(t, http.StatusOK, planRec.Code, planRec.Body.String())
	require.Equal(t, 1, planResp.Plan.Summary.Destructive)
	require.GreaterOrEqual(t, planResp.Plan.Summary.Creates, 5)

	// 4. Applying without allow_delete returns 409 Conflict and makes no changes.
	conflictRec := h.do(http.MethodPost, "/api/v1/solutions/design-apply", owner, map[string]any{
		"design":       des,
		"allow_delete": false,
	}, nil)
	require.Equal(t, http.StatusConflict, conflictRec.Code, conflictRec.Body.String())

	// 5. Applying with allow_delete=true converges cleanly.
	var applyResp schema.ApplyDesignResult
	applyRec := h.do(http.MethodPost, "/api/v1/solutions/design-apply", owner, map[string]any{
		"design":       des,
		"allow_delete": true,
	}, &applyResp)
	require.Equal(t, http.StatusOK, applyRec.Code, applyRec.Body.String())
	require.True(t, applyResp.Applied)

	// 6. Re-planning the converged database produces 0 changes!
	var afterPlan struct {
		Plan designreport.Plan `json:"plan"`
	}
	require.Equal(t, http.StatusOK, h.do(http.MethodPost, "/api/v1/solutions/design-plan", owner, des, &afterPlan).Code)
	require.Empty(t, afterPlan.Plan.Changes)

	// 7. Locking the solution design blocks further design-apply (403).
	require.Equal(t, http.StatusOK, h.do(http.MethodPost, "/api/v1/solutions/lock-design", owner,
		map[string]bool{"confirm": true}, nil).Code)
	lockedRec := h.do(http.MethodPost, "/api/v1/solutions/design-apply", owner, map[string]any{
		"design": des,
	}, nil)
	require.Equal(t, http.StatusForbidden, lockedRec.Code)
}
