package api

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/file4base/file4base-app/server/internal/data"
	"github.com/file4base/file4base-app/server/internal/dbal"
	"github.com/file4base/file4base-app/server/internal/extsource"
	"github.com/file4base/file4base-app/server/internal/schema"
	"github.com/file4base/file4base-app/server/internal/telemetry"
	"github.com/go-chi/chi/v5"
)

// SchemaHandler serves the schema catalog (tables, occurrences, relationships,
// layouts and scripts) of the database the caller is signed in to.
//
// Reading the catalog is open to every signed-in user. Changing it requires
// the owner or admin role, with one exception: a regular user may save a
// layout on which they hold read_write access.
type SchemaHandler struct{}

func NewSchemaHandler() *SchemaHandler {
	return &SchemaHandler{}
}

// rootPath returns the collection path of a route group: the prefix itself
// inside /api/v1/schemas ("/layouts"), or "/" for a top-level alias.
func rootPath(prefix string) string {
	if prefix == "" {
		return "/"
	}
	return prefix
}

func (h *SchemaHandler) RegisterRoutes(r chi.Router) {
	tables := func(r chi.Router) {
		r.Get("/tables", h.ListTables)
		r.With(RequireAdmin, RequireDesignUnlocked).Post("/tables", h.CreateTable)
		r.With(RequireAdmin, RequireDesignUnlocked).Delete("/tables/{id}", h.DeleteTable)
		r.With(RequireAdmin, RequireDesignUnlocked).Put("/tables/{id}/rename", h.RenameTable)
		r.With(RequireAdmin, RequireDesignUnlocked).Post("/tables/{id}/duplicate", h.DuplicateTable)
		r.With(RequireAdmin).Post("/tables/{id}/truncate", h.TruncateTable)
		r.With(RequireAdmin, RequireDesignUnlocked).Post("/tables/{id}/columns", h.AddColumn)
		r.With(RequireAdmin, RequireDesignUnlocked).Put("/tables/{id}/columns/{columnId}", h.UpdateColumn)
		r.With(RequireAdmin, RequireDesignUnlocked).Delete("/tables/{id}/columns/{columnId}", h.DeleteColumn)
	}
	occurrences := func(prefix string) func(r chi.Router) {
		root := rootPath(prefix)
		return func(r chi.Router) {
			r.Get(root, h.ListOccurrences)
			r.With(RequireAdmin, RequireDesignUnlocked).Post(root, h.CreateOccurrence)
			r.With(RequireAdmin, RequireDesignUnlocked).Put(prefix+"/{id}", h.UpdateOccurrence)
			r.With(RequireAdmin, RequireDesignUnlocked).Delete(prefix+"/{id}", h.DeleteOccurrence)
		}
	}
	relationships := func(prefix string) func(r chi.Router) {
		root := rootPath(prefix)
		return func(r chi.Router) {
			r.Get(root, h.ListRelationships)
			r.With(RequireAdmin, RequireDesignUnlocked).Post(root, h.CreateRelationship)
			r.With(RequireAdmin, RequireDesignUnlocked).Put(prefix+"/{id}", h.UpdateRelationship)
			r.With(RequireAdmin, RequireDesignUnlocked).Delete(prefix+"/{id}", h.DeleteRelationship)
		}
	}
	layouts := func(prefix string) func(r chi.Router) {
		root := rootPath(prefix)
		return func(r chi.Router) {
			r.Get(root, h.ListLayouts)
			r.With(RequireAdmin, RequireDesignUnlocked).Post(root, h.CreateLayout)
			r.Get(prefix+"/{id}", h.GetLayout)
			r.With(RequireDesignUnlocked).Put(prefix+"/{id}", h.UpdateLayout) // per-layout check inside the handler
			r.With(RequireAdmin, RequireDesignUnlocked).Delete(prefix+"/{id}", h.DeleteLayout)
		}
	}
	scripts := func(prefix string) func(r chi.Router) {
		root := rootPath(prefix)
		return func(r chi.Router) {
			r.Get(root, h.ListScripts)
			r.With(RequireAdmin, RequireDesignUnlocked).Post(root, h.CreateScript)
			r.Get(prefix+"/{id}", h.GetScript)
			r.With(RequireAdmin, RequireDesignUnlocked).Put(prefix+"/{id}", h.UpdateScript)
			r.With(RequireAdmin, RequireDesignUnlocked).Delete(prefix+"/{id}", h.DeleteScript)
			r.With(RequireAdmin, RequireDesignUnlocked).Post(prefix+"/{id}/duplicate", h.DuplicateScript)
		}
	}

	valueLists := func(prefix string) func(r chi.Router) {
		root := rootPath(prefix)
		return func(r chi.Router) {
			r.Get(root, h.ListValueLists)
			r.Get(prefix+"/{id}/values", h.ResolveValueList)
			r.With(RequireAdmin, RequireDesignUnlocked).Post(root, h.CreateValueList)
			r.With(RequireAdmin, RequireDesignUnlocked).Put(prefix+"/{id}", h.UpdateValueList)
			r.With(RequireAdmin, RequireDesignUnlocked).Delete(prefix+"/{id}", h.DeleteValueList)
		}
	}

	// A saved find is a working tool, not a design object: anyone who can
	// search a table may save a find on it, and the owner of a find or an
	// admin may change or delete it (checked in the handlers).
	savedFinds := func(prefix string) func(r chi.Router) {
		root := rootPath(prefix)
		return func(r chi.Router) {
			r.Get(root, h.ListSavedFinds)
			r.Post(root, h.CreateSavedFind)
			r.Get(prefix+"/{id}", h.GetSavedFind)
			r.Put(prefix+"/{id}", h.UpdateSavedFind)
			r.Delete(prefix+"/{id}", h.DeleteSavedFind)
		}
	}

	// Menu sets a solution installs over the standard bar (#52). Reading
	// them is every signed-in user's business — the client needs the set to
	// draw the bar — and changing them is design, like a layout.
	menuSets := func(prefix string) func(r chi.Router) {
		root := rootPath(prefix)
		return func(r chi.Router) {
			r.Get(root, h.ListMenuSets)
			r.With(RequireAdmin, RequireDesignUnlocked).Post(root, h.CreateMenuSet)
			r.Get(prefix+"/{id}", h.GetMenuSet)
			r.With(RequireAdmin, RequireDesignUnlocked).Put(prefix+"/{id}", h.UpdateMenuSet)
			r.With(RequireAdmin, RequireDesignUnlocked).Delete(prefix+"/{id}", h.DeleteMenuSet)
		}
	}

	r.Route("/api/v1/schemas", func(r chi.Router) {
		r.Use(RequireSession)
		tables(r)
		occurrences("/occurrences")(r)
		relationships("/relationships")(r)
		layouts("/layouts")(r)
		scripts("/scripts")(r)
		valueLists("/value-lists")(r)
		savedFinds("/saved-finds")(r)
		menuSets("/menu-sets")(r)
		// Script trigger review (#26): every trigger of every layout, and
		// switching them on or off in bulk. Triggers decide which scripts
		// run on their own, so this is a developer's tool.
		r.With(RequireAdmin).Get("/script-triggers", h.ListScriptTriggers)
		r.With(RequireAdmin, RequireDesignUnlocked).Put("/script-triggers", h.SetScriptTriggersEnabled)
	})

	r.Route("/api/v1/saved-finds", func(r chi.Router) {
		r.Use(RequireSession)
		savedFinds("")(r)
	})

	r.Route("/api/v1/menu-sets", func(r chi.Router) {
		r.Use(RequireSession)
		menuSets("")(r)
	})

	// External SQL data sources (#47). Reading the list is an admin matter;
	// registering one names a machine the server will connect to, so only an
	// owner may add, change or remove one.
	r.Route("/api/v1/data-sources", func(r chi.Router) {
		// A server account needs a full grant for data sources (spec 3.2).
		r.Use(RequireSession, RequireFullAccess)
		r.With(RequireAdmin).Get("/", h.ListDataSources)
		r.With(RequireOwner, RequireDesignUnlocked).Post("/", h.CreateDataSource)
		r.With(RequireAdmin).Get("/{id}", h.GetDataSource)
		r.With(RequireOwner, RequireDesignUnlocked).Put("/{id}", h.UpdateDataSource)
		r.With(RequireOwner, RequireDesignUnlocked).Delete("/{id}", h.DeleteDataSource)
		r.With(RequireAdmin).Post("/{id}/tables", h.ListDataSourceTables)
	})

	r.Route("/api/v1/value-lists", func(r chi.Router) {
		r.Use(RequireSession)
		valueLists("")(r)
	})

	h.registerCustomFunctionRoutes(r)

	// Top-level aliases kept for backwards compatibility
	r.Route("/api/v1/occurrences", func(r chi.Router) {
		r.Use(RequireSession)
		occurrences("")(r)
	})
	r.Route("/api/v1/relationships", func(r chi.Router) {
		r.Use(RequireSession)
		relationships("")(r)
	})
	r.Route("/api/v1/layouts", func(r chi.Router) {
		r.Use(RequireSession)
		layouts("")(r)
	})
	r.Route("/api/v1/scripts", func(r chi.Router) {
		r.Use(RequireSession)
		scripts("")(r)
	})
}

func (h *SchemaHandler) ListTables(w http.ResponseWriter, r *http.Request) {
	tables, err := schemaService(r).ListTables(r.Context())
	if err != nil {
		telemetry.WriteInternalError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(tables)
}

type CreateTableRequest struct {
	DisplayName string `json:"display_name"`
	CustomName  string `json:"custom_name,omitempty"`
}

func (h *SchemaHandler) CreateTable(w http.ResponseWriter, r *http.Request) {
	var req CreateTableRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		telemetry.WriteProblem(w, r, http.StatusBadRequest, "Invalid JSON", "Request body contains invalid JSON format")
		return
	}

	if req.DisplayName == "" {
		telemetry.WriteProblem(w, r, http.StatusUnprocessableEntity, "Validation Failed", "display_name is required")
		return
	}

	tbl, err := schemaService(r).CreateTable(r.Context(), req.DisplayName, req.CustomName)
	if err != nil {
		writeSchemaError(w, r, err)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(tbl)
}

func (h *SchemaHandler) DeleteTable(w http.ResponseWriter, r *http.Request) {
	tableID := chi.URLParam(r, "id")
	if tableID == "" {
		telemetry.WriteProblem(w, r, http.StatusBadRequest, "Bad Request", "table id is required")
		return
	}
	if err := schemaService(r).DeleteTable(r.Context(), tableID); err != nil {
		telemetry.WriteProblem(w, r, http.StatusBadRequest, "Schema Error", err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type RenameTableRequest struct {
	DisplayName string `json:"display_name"`
}

func (h *SchemaHandler) RenameTable(w http.ResponseWriter, r *http.Request) {
	tableID := chi.URLParam(r, "id")
	if tableID == "" {
		telemetry.WriteProblem(w, r, http.StatusBadRequest, "Bad Request", "table id is required")
		return
	}
	var req RenameTableRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		telemetry.WriteProblem(w, r, http.StatusBadRequest, "Invalid JSON", "Request body contains invalid JSON format")
		return
	}
	if req.DisplayName == "" {
		telemetry.WriteProblem(w, r, http.StatusUnprocessableEntity, "Validation Failed", "display_name is required")
		return
	}
	tbl, err := schemaService(r).RenameTable(r.Context(), tableID, req.DisplayName)
	if err != nil {
		telemetry.WriteProblem(w, r, http.StatusBadRequest, "Schema Error", err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(tbl)
}

func (h *SchemaHandler) DuplicateTable(w http.ResponseWriter, r *http.Request) {
	tableID := chi.URLParam(r, "id")
	if tableID == "" {
		telemetry.WriteProblem(w, r, http.StatusBadRequest, "Bad Request", "table id is required")
		return
	}
	tbl, err := schemaService(r).DuplicateTable(r.Context(), tableID)
	if err != nil {
		writeSchemaError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(tbl)
}

func (h *SchemaHandler) TruncateTable(w http.ResponseWriter, r *http.Request) {
	tableID := chi.URLParam(r, "id")
	if tableID == "" {
		telemetry.WriteProblem(w, r, http.StatusBadRequest, "Bad Request", "table id is required")
		return
	}
	if err := schemaService(r).TruncateTable(r.Context(), tableID); err != nil {
		telemetry.WriteProblem(w, r, http.StatusBadRequest, "Schema Error", err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type AddColumnRequest struct {
	Name               string                 `json:"name"`
	DisplayName        string                 `json:"display_name"`
	FieldType          dbal.AgnosticFieldType `json:"field_type"`
	IsNullable         bool                   `json:"is_nullable"`
	DefaultValue       *string                `json:"default_value,omitempty"`
	CalculationFormula *string                `json:"calculation_formula,omitempty"`
	ValidationRules    *string                `json:"validation_rules,omitempty"`
	// MaxRepetitions makes a repeating field; absent or 1 is a field that
	// does not repeat.
	MaxRepetitions int `json:"max_repetitions,omitempty"`
}

func (h *SchemaHandler) AddColumn(w http.ResponseWriter, r *http.Request) {
	tableID := chi.URLParam(r, "id")
	if tableID == "" {
		telemetry.WriteProblem(w, r, http.StatusBadRequest, "Bad Request", "table id parameter is required")
		return
	}

	var req AddColumnRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		telemetry.WriteProblem(w, r, http.StatusBadRequest, "Invalid JSON", "Request body contains invalid JSON format")
		return
	}

	if req.Name == "" || req.DisplayName == "" || req.FieldType == "" {
		telemetry.WriteProblem(w, r, http.StatusUnprocessableEntity, "Validation Failed", "name, display_name and field_type are required")
		return
	}

	col, err := schemaService(r).AddColumn(r.Context(), tableID, schema.ColumnMetadata{
		Name:               req.Name,
		DisplayName:        req.DisplayName,
		FieldType:          req.FieldType,
		IsNullable:         req.IsNullable,
		DefaultValue:       req.DefaultValue,
		CalculationFormula: req.CalculationFormula,
		ValidationRules:    req.ValidationRules,
		MaxRepetitions:     req.MaxRepetitions,
	})
	if err != nil {
		writeSchemaError(w, r, err)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(col)
}

// writeSchemaError answers 422 for invalid names or field options, 409 for a
// table name already in use and 400 otherwise.
func writeSchemaError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case dbal.IsTooManyConnections(err):
		telemetry.WriteDatabaseBusy(w, r)
		return
	case errors.Is(err, schema.ErrInvalidFieldOptions):
		telemetry.WriteProblem(w, r, http.StatusUnprocessableEntity, "Invalid Field Options", err.Error())
		return
	case errors.Is(err, dbal.ErrInvalidIdentifier):
		telemetry.WriteProblem(w, r, http.StatusUnprocessableEntity, "Invalid Name", err.Error())
		return
	case errors.Is(err, schema.ErrTableExists):
		telemetry.WriteProblem(w, r, http.StatusConflict, "Table Already Exists", err.Error())
		return
	case errors.Is(err, schema.ErrInvalidOccurrence):
		telemetry.WriteProblem(w, r, http.StatusUnprocessableEntity, "Invalid Table Occurrence", err.Error())
		return
	case errors.Is(err, data.ErrExternalUnavailable):
		writeExternalUnavailable(w, r, err)
		return
	}
	telemetry.WriteProblem(w, r, http.StatusBadRequest, "Schema Error", err.Error())
}

type UpdateColumnRequest struct {
	DisplayName        string  `json:"display_name"`
	DefaultValue       *string `json:"default_value"`
	CalculationFormula *string `json:"calculation_formula"`
	ValidationRules    *string `json:"validation_rules"`
	MaxRepetitions     *int    `json:"max_repetitions"`
}

func (h *SchemaHandler) UpdateColumn(w http.ResponseWriter, r *http.Request) {
	tableID := chi.URLParam(r, "id")
	columnID := chi.URLParam(r, "columnId")
	if tableID == "" || columnID == "" {
		telemetry.WriteProblem(w, r, http.StatusBadRequest, "Bad Request", "table id and column id are required")
		return
	}

	bodyBytes, err := io.ReadAll(r.Body)
	if err != nil {
		telemetry.WriteProblem(w, r, http.StatusBadRequest, "Invalid Request", "Failed to read request body")
		return
	}

	var raw map[string]interface{}
	if err := json.Unmarshal(bodyBytes, &raw); err != nil {
		telemetry.WriteProblem(w, r, http.StatusBadRequest, "Invalid JSON", "Request body contains invalid JSON format")
		return
	}

	var req UpdateColumnRequest
	if err := json.Unmarshal(bodyBytes, &req); err != nil {
		telemetry.WriteProblem(w, r, http.StatusBadRequest, "Invalid JSON", "Request body contains invalid JSON format")
		return
	}

	opts := schema.UpdateColumnOptions{
		DisplayName: req.DisplayName,
	}
	if _, ok := raw["default_value"]; ok {
		opts.UpdateDefaultValue = true
		opts.DefaultValue = req.DefaultValue
	}
	if _, ok := raw["calculation_formula"]; ok {
		opts.UpdateCalculation = true
		opts.CalculationFormula = req.CalculationFormula
	}
	if _, ok := raw["validation_rules"]; ok {
		opts.UpdateValidation = true
		opts.ValidationRules = req.ValidationRules
	}
	if req.MaxRepetitions != nil {
		opts.UpdateRepetitions = true
		opts.MaxRepetitions = *req.MaxRepetitions
	}

	col, err := schemaService(r).UpdateColumn(r.Context(), tableID, columnID, opts)
	if err != nil {
		writeSchemaError(w, r, err)
		return
	}

	// A new formula changes what every existing record should show, so they
	// are recomputed rather than keeping the old answer until each is edited
	// (#30). A record the new formula cannot be computed for is reported.
	if (opts.UpdateCalculation || opts.UpdateRepetitions) && col.FieldType == dbal.FieldTypeCalculation {
		driver, _ := dbal.DriverFromContext(r.Context())
		tableName, nameErr := schemaService(r).TableNameByID(r.Context(), tableID)
		if nameErr == nil && driver != nil {
			if _, recalcErr := data.NewService(driver).RecalculateTable(r.Context(), tableName); recalcErr != nil {
				writeDataError(w, r, http.StatusUnprocessableEntity, "Calculation Error", recalcErr)
				return
			}
		}
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(col)
}

func (h *SchemaHandler) DeleteColumn(w http.ResponseWriter, r *http.Request) {
	tableID := chi.URLParam(r, "id")
	columnID := chi.URLParam(r, "columnId")
	if tableID == "" || columnID == "" {
		telemetry.WriteProblem(w, r, http.StatusBadRequest, "Bad Request", "table id and column id are required")
		return
	}

	if err := schemaService(r).DeleteColumn(r.Context(), tableID, columnID); err != nil {
		telemetry.WriteProblem(w, r, http.StatusBadRequest, "Schema Error", err.Error())
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

func (h *SchemaHandler) ListOccurrences(w http.ResponseWriter, r *http.Request) {
	occurrences, err := schemaService(r).ListTableOccurrences(r.Context())
	if err != nil {
		telemetry.WriteInternalError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(occurrences)
}

func (h *SchemaHandler) CreateOccurrence(w http.ResponseWriter, r *http.Request) {
	var input schema.CreateOccurrenceInput
	if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
		telemetry.WriteProblem(w, r, http.StatusBadRequest, "Invalid JSON", "Request body contains invalid JSON format")
		return
	}

	// An occurrence is of a table of this solution (base_table_id) or of
	// another solution's, through a file reference (external).
	if (input.BaseTableID == "" && input.External == nil) || input.Name == "" {
		telemetry.WriteProblem(w, r, http.StatusUnprocessableEntity, "Validation Failed", "base_table_id (or external) and name are required")
		return
	}

	occ, err := schemaService(r).CreateTableOccurrence(r.Context(), input)
	if err != nil {
		if errors.Is(err, schema.ErrInvalidOccurrence) || errors.Is(err, schema.ErrFileReferenceNotFound) {
			telemetry.WriteProblem(w, r, http.StatusUnprocessableEntity, "Invalid Table Occurrence", err.Error())
			return
		}
		telemetry.WriteProblem(w, r, http.StatusBadRequest, "Schema Error", err.Error())
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(occ)
}

func (h *SchemaHandler) UpdateOccurrence(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if id == "" {
		telemetry.WriteProblem(w, r, http.StatusBadRequest, "Bad Request", "occurrence id is required")
		return
	}

	var input schema.UpdateOccurrenceInput
	if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
		telemetry.WriteProblem(w, r, http.StatusBadRequest, "Invalid JSON", "Request body contains invalid JSON format")
		return
	}

	occ, err := schemaService(r).UpdateTableOccurrence(r.Context(), id, input)
	if err != nil {
		telemetry.WriteProblem(w, r, http.StatusBadRequest, "Schema Error", err.Error())
		return
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(occ)
}

func (h *SchemaHandler) DeleteOccurrence(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if id == "" {
		telemetry.WriteProblem(w, r, http.StatusBadRequest, "Bad Request", "occurrence id is required")
		return
	}

	if err := schemaService(r).DeleteTableOccurrence(r.Context(), id); err != nil {
		telemetry.WriteProblem(w, r, http.StatusBadRequest, "Schema Error", err.Error())
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

func (h *SchemaHandler) ListRelationships(w http.ResponseWriter, r *http.Request) {
	relationships, err := schemaService(r).ListRelationships(r.Context())
	if err != nil {
		telemetry.WriteInternalError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(relationships)
}

func (h *SchemaHandler) CreateRelationship(w http.ResponseWriter, r *http.Request) {
	var input schema.CreateRelationshipInput
	if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
		telemetry.WriteProblem(w, r, http.StatusBadRequest, "Invalid JSON", "Request body contains invalid JSON format")
		return
	}

	// The match criteria are either a predicates list or, from clients that
	// predate it, one pair of columns.
	if input.LeftOccurrenceID == "" || input.RightOccurrenceID == "" ||
		(input.Predicates == nil && (input.LeftColumnID == "" || input.RightColumnID == "")) {
		telemetry.WriteProblem(w, r, http.StatusUnprocessableEntity, "Validation Failed", "left and right occurrences and columns are required")
		return
	}
	if input.Predicates != nil && len(input.Predicates) == 0 {
		telemetry.WriteProblem(w, r, http.StatusUnprocessableEntity, "Validation Failed", "a relationship needs at least one match criterion")
		return
	}

	rel, err := schemaService(r).CreateRelationship(r.Context(), input)
	if err != nil {
		telemetry.WriteProblem(w, r, http.StatusBadRequest, "Schema Error", err.Error())
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(rel)
}

func (h *SchemaHandler) UpdateRelationship(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if id == "" {
		telemetry.WriteProblem(w, r, http.StatusBadRequest, "Bad Request", "relationship id is required")
		return
	}

	var input schema.UpdateRelationshipInput
	if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
		telemetry.WriteProblem(w, r, http.StatusBadRequest, "Invalid JSON", "Request body contains invalid JSON format")
		return
	}

	rel, err := schemaService(r).UpdateRelationship(r.Context(), id, input)
	if err != nil {
		telemetry.WriteProblem(w, r, http.StatusBadRequest, "Schema Error", err.Error())
		return
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(rel)
}

func (h *SchemaHandler) DeleteRelationship(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if id == "" {
		telemetry.WriteProblem(w, r, http.StatusBadRequest, "Bad Request", "relationship id is required")
		return
	}

	if err := schemaService(r).DeleteRelationship(r.Context(), id); err != nil {
		telemetry.WriteProblem(w, r, http.StatusBadRequest, "Schema Error", err.Error())
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

func (h *SchemaHandler) ListLayouts(w http.ResponseWriter, r *http.Request) {
	svc := schemaService(r)
	layouts, err := svc.ListLayouts(r.Context())
	if err != nil {
		telemetry.WriteInternalError(w, r, err)
		return
	}

	// Regular users do not get layouts they were explicitly denied
	if sess := currentSession(r); !sess.IsAdmin() {
		perms, err := svc.GetUserPermissions(r.Context(), sess.UserID)
		if err != nil {
			telemetry.WriteInternalError(w, r, err)
			return
		}
		denied := make(map[string]struct{})
		for _, p := range perms {
			if p.AccessLevel == schema.AccessNone {
				denied[p.LayoutID] = struct{}{}
			}
		}
		visible := layouts[:0]
		for _, l := range layouts {
			if _, hidden := denied[l.ID]; !hidden {
				visible = append(visible, l)
			}
		}
		layouts = visible
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(layouts)
}

type CreateLayoutRequest struct {
	Name              string          `json:"name"`
	TableOccurrenceID string          `json:"table_occurrence_id"`
	Definition        json.RawMessage `json:"definition"`
}

func (h *SchemaHandler) CreateLayout(w http.ResponseWriter, r *http.Request) {
	var req CreateLayoutRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		telemetry.WriteProblem(w, r, http.StatusBadRequest, "Invalid JSON", "Request body contains invalid JSON format")
		return
	}
	if req.Name == "" {
		telemetry.WriteProblem(w, r, http.StatusUnprocessableEntity, "Validation Failed", "name is required")
		return
	}

	layout, err := schemaService(r).CreateLayout(r.Context(), req.Name, req.TableOccurrenceID, req.Definition)
	if err != nil {
		telemetry.WriteProblem(w, r, http.StatusBadRequest, "Schema Error", err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(layout)
}

func (h *SchemaHandler) GetLayout(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	svc := schemaService(r)
	if sess := currentSession(r); !sess.IsAdmin() {
		level, err := svc.LayoutAccess(r.Context(), sess.UserID, id)
		if err != nil {
			telemetry.WriteInternalError(w, r, err)
			return
		}
		if level == schema.AccessNone {
			writeForbidden(w, r, "you do not have access to this layout")
			return
		}
	}
	layout, err := svc.GetLayout(r.Context(), id)
	if err != nil {
		telemetry.WriteProblem(w, r, http.StatusNotFound, "Layout Not Found", err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(layout)
}

type UpdateLayoutRequest struct {
	Name       string          `json:"name"`
	Definition json.RawMessage `json:"definition"`
}

func (h *SchemaHandler) UpdateLayout(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var req UpdateLayoutRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		telemetry.WriteProblem(w, r, http.StatusBadRequest, "Invalid JSON", "Request body contains invalid JSON format")
		return
	}

	svc := schemaService(r)
	if sess := currentSession(r); !sess.IsAdmin() {
		// A server account changes a layout through a design grant only,
		// whatever its access to the layout (spec 3.2).
		if sess.ServerAccount != "" {
			writeForbidden(w, r, "changing a layout needs a design grant")
			return
		}
		level, err := svc.LayoutAccess(r.Context(), sess.UserID, id)
		if err != nil {
			telemetry.WriteInternalError(w, r, err)
			return
		}
		if level != schema.AccessReadWrite {
			writeForbidden(w, r, "you do not have write access to this layout")
			return
		}
	}

	// Switching a script trigger on is the review's, an owner's or an
	// administrator's: a layout saved by anyone else keeps its triggers as
	// they were (#26).
	definition := req.Definition
	if previous, err := svc.GetLayout(r.Context(), id); err == nil {
		definition, err = schema.GuardScriptTriggerEdits(previous.Definition, req.Definition, currentSession(r).IsAdmin())
		if errors.Is(err, schema.ErrScriptTriggersAdminOnly) {
			writeForbidden(w, r, err.Error())
			return
		}
		if err != nil {
			telemetry.WriteInternalError(w, r, err)
			return
		}
	}

	layout, err := svc.UpdateLayout(r.Context(), id, req.Name, definition)
	if err != nil {
		telemetry.WriteProblem(w, r, http.StatusBadRequest, "Schema Error", err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(layout)
}

func (h *SchemaHandler) DeleteLayout(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if err := schemaService(r).DeleteLayout(r.Context(), id); err != nil {
		telemetry.WriteInternalError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *SchemaHandler) ListScripts(w http.ResponseWriter, r *http.Request) {
	scripts, err := schemaService(r).ListScripts(r.Context())
	if err != nil {
		telemetry.WriteInternalError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(scripts)
}

func (h *SchemaHandler) GetScript(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	script, err := schemaService(r).GetScript(r.Context(), id)
	if err != nil {
		telemetry.WriteProblem(w, r, http.StatusNotFound, "Script Not Found", err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(script)
}

type CreateScriptRequest struct {
	Name         string                      `json:"name"`
	ContextTable string                      `json:"context_table,omitempty"`
	FolderID     *string                     `json:"folder_id,omitempty"`
	IsActive     *bool                       `json:"is_active,omitempty"`
	Steps        []schema.ScriptStepMetadata `json:"steps,omitempty"`
}

func (h *SchemaHandler) CreateScript(w http.ResponseWriter, r *http.Request) {
	var req CreateScriptRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		telemetry.WriteProblem(w, r, http.StatusBadRequest, "Invalid JSON", "Request body contains invalid JSON format")
		return
	}
	if req.Name == "" {
		telemetry.WriteProblem(w, r, http.StatusUnprocessableEntity, "Validation Failed", "name is required")
		return
	}
	active := true
	if req.IsActive != nil {
		active = *req.IsActive
	}
	script, err := schemaService(r).CreateScript(r.Context(), req.Name, req.ContextTable, req.FolderID, active, req.Steps)
	if err != nil {
		telemetry.WriteProblem(w, r, http.StatusBadRequest, "Script Error", err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(script)
}

type UpdateScriptRequest struct {
	Name         string                      `json:"name"`
	ContextTable string                      `json:"context_table,omitempty"`
	FolderID     *string                     `json:"folder_id,omitempty"`
	IsActive     *bool                       `json:"is_active,omitempty"`
	Steps        []schema.ScriptStepMetadata `json:"steps,omitempty"`
}

func (h *SchemaHandler) UpdateScript(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var req UpdateScriptRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		telemetry.WriteProblem(w, r, http.StatusBadRequest, "Invalid JSON", "Request body contains invalid JSON format")
		return
	}
	if req.Name == "" {
		telemetry.WriteProblem(w, r, http.StatusUnprocessableEntity, "Validation Failed", "name is required")
		return
	}
	active := true
	if req.IsActive != nil {
		active = *req.IsActive
	}
	script, err := schemaService(r).UpdateScript(r.Context(), id, req.Name, req.ContextTable, req.FolderID, active, req.Steps)
	if err != nil {
		telemetry.WriteProblem(w, r, http.StatusBadRequest, "Script Error", err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(script)
}

func (h *SchemaHandler) DeleteScript(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if err := schemaService(r).DeleteScript(r.Context(), id); err != nil {
		telemetry.WriteInternalError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *SchemaHandler) DuplicateScript(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	script, err := schemaService(r).DuplicateScript(r.Context(), id)
	if err != nil {
		telemetry.WriteProblem(w, r, http.StatusBadRequest, "Duplicate Script Error", err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(script)
}

// ─── Value lists (#31) ───────────────────────────────────────────────────────

func (h *SchemaHandler) ListValueLists(w http.ResponseWriter, r *http.Request) {
	lists, err := schemaService(r).ListValueLists(r.Context())
	if err != nil {
		telemetry.WriteInternalError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(lists)
}

// ResolveValueList answers what the list offers right now: the lines of a
// custom list, or the distinct values the field it reads holds. "values" are
// the values an entry stores; "items" are the entries, with the second
// field's value of a list that has one. "truncated" is true when the list
// has more entries than it gives. The values are read as the caller: a
// table the caller may not read offers nothing.
//
// A list that includes only related values offers those of the records
// related to the record it is shown on, given as ?table=<name>&record_id=<id>.
//
//	GET /api/v1/value-lists/{id}/values?table=<name>&record_id=<id>
func (h *SchemaHandler) ResolveValueList(w http.ResponseWriter, r *http.Request) {
	var record *schema.ValueListRecord
	if id := strings.TrimSpace(r.URL.Query().Get("record_id")); id != "" {
		record = &schema.ValueListRecord{Table: strings.TrimSpace(r.URL.Query().Get("table")), ID: id}
	}
	items, truncated, err := schemaService(r).ValueListItems(r.Context(), chi.URLParam(r, "id"), record, callerDataService(r))
	if err != nil {
		writeValueListError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"values": schema.ItemValues(items), "items": items, "truncated": truncated,
	})
}

func (h *SchemaHandler) CreateValueList(w http.ResponseWriter, r *http.Request) {
	var in schema.ValueListInput
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		telemetry.WriteProblem(w, r, http.StatusBadRequest, "Invalid JSON", "Request body contains invalid JSON format")
		return
	}
	list, err := schemaService(r).CreateValueList(r.Context(), in)
	if err != nil {
		writeValueListError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(list)
}

func (h *SchemaHandler) UpdateValueList(w http.ResponseWriter, r *http.Request) {
	var in schema.ValueListInput
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		telemetry.WriteProblem(w, r, http.StatusBadRequest, "Invalid JSON", "Request body contains invalid JSON format")
		return
	}
	list, err := schemaService(r).UpdateValueList(r.Context(), chi.URLParam(r, "id"), in)
	if err != nil {
		writeValueListError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(list)
}

func (h *SchemaHandler) DeleteValueList(w http.ResponseWriter, r *http.Request) {
	if err := schemaService(r).DeleteValueList(r.Context(), chi.URLParam(r, "id")); err != nil {
		writeValueListError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func writeValueListError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, schema.ErrValueListNotFound):
		telemetry.WriteProblem(w, r, http.StatusNotFound, "Value List Not Found", err.Error())
	case errors.Is(err, schema.ErrValueListExists):
		telemetry.WriteProblem(w, r, http.StatusConflict, "Value List Already Exists", err.Error())
	default:
		writeSchemaError(w, r, err)
	}
}

// ─── Saved finds (#34) ───────────────────────────────────────────────────────

// savedFindAccess checks that the caller may reach the table a find searches.
// A find is as readable as the records it would return.
func savedFindAccess(w http.ResponseWriter, r *http.Request, tableName string) bool {
	sess := currentSession(r)
	if sess.IsAdmin() {
		return true
	}
	level, err := schemaService(r).TableAccess(r.Context(), sess.UserID, tableName)
	if err != nil {
		telemetry.WriteInternalError(w, r, err)
		return false
	}
	if level == schema.AccessNone {
		writeForbidden(w, r, "you do not have access to this table")
		return false
	}
	return true
}

// ListSavedFinds answers the saved finds of one table (`?table=`) or of every
// table the caller can reach.
func (h *SchemaHandler) ListSavedFinds(w http.ResponseWriter, r *http.Request) {
	table := strings.TrimSpace(r.URL.Query().Get("table"))
	if table != "" && !savedFindAccess(w, r, table) {
		return
	}

	finds, err := schemaService(r).ListSavedFinds(r.Context(), table)
	if err != nil {
		writeSavedFindError(w, r, err)
		return
	}

	// Without a table, the list is filtered to what the caller can read, so
	// a find does not disclose criteria on a table they cannot search.
	if table == "" {
		sess := currentSession(r)
		if !sess.IsAdmin() {
			svc := schemaService(r)
			allowed := make([]schema.SavedFind, 0, len(finds))
			levels := map[string]string{}
			for _, find := range finds {
				level, ok := levels[find.TableName]
				if !ok {
					resolved, err := svc.TableAccess(r.Context(), sess.UserID, find.TableName)
					if err != nil {
						telemetry.WriteInternalError(w, r, err)
						return
					}
					level, levels[find.TableName] = resolved, resolved
				}
				if level != schema.AccessNone {
					allowed = append(allowed, find)
				}
			}
			finds = allowed
		}
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(finds)
}

func (h *SchemaHandler) GetSavedFind(w http.ResponseWriter, r *http.Request) {
	find, err := schemaService(r).GetSavedFind(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeSavedFindError(w, r, err)
		return
	}
	if !savedFindAccess(w, r, find.TableName) {
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(find)
}

func (h *SchemaHandler) CreateSavedFind(w http.ResponseWriter, r *http.Request) {
	var in schema.SavedFindInput
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		telemetry.WriteProblem(w, r, http.StatusBadRequest, "Invalid JSON", "Request body contains invalid JSON format")
		return
	}
	if !savedFindAccess(w, r, in.TableName) {
		return
	}

	find, err := schemaService(r).CreateSavedFind(r.Context(), in, currentSession(r).UserID)
	if err != nil {
		writeSavedFindError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(find)
}

func (h *SchemaHandler) UpdateSavedFind(w http.ResponseWriter, r *http.Request) {
	var in schema.SavedFindInput
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		telemetry.WriteProblem(w, r, http.StatusBadRequest, "Invalid JSON", "Request body contains invalid JSON format")
		return
	}
	if !mayChangeSavedFind(w, r, chi.URLParam(r, "id")) {
		return
	}

	find, err := schemaService(r).UpdateSavedFind(r.Context(), chi.URLParam(r, "id"), in)
	if err != nil {
		writeSavedFindError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(find)
}

func (h *SchemaHandler) DeleteSavedFind(w http.ResponseWriter, r *http.Request) {
	if !mayChangeSavedFind(w, r, chi.URLParam(r, "id")) {
		return
	}
	if err := schemaService(r).DeleteSavedFind(r.Context(), chi.URLParam(r, "id")); err != nil {
		writeSavedFindError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// mayChangeSavedFind lets the account that saved a find, and any admin,
// rename or delete it. Everyone else can run it but not change it.
func mayChangeSavedFind(w http.ResponseWriter, r *http.Request, id string) bool {
	find, err := schemaService(r).GetSavedFind(r.Context(), id)
	if err != nil {
		writeSavedFindError(w, r, err)
		return false
	}
	if !savedFindAccess(w, r, find.TableName) {
		return false
	}
	sess := currentSession(r)
	if sess.IsAdmin() || find.CreatedBy == "" || find.CreatedBy == sess.UserID {
		return true
	}
	writeForbidden(w, r, "this find was saved by another account")
	return false
}

func writeSavedFindError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, schema.ErrSavedFindNotFound):
		telemetry.WriteProblem(w, r, http.StatusNotFound, "Saved Find Not Found", err.Error())
	case errors.Is(err, schema.ErrSavedFindExists):
		telemetry.WriteProblem(w, r, http.StatusConflict, "Saved Find Already Exists", err.Error())
	case errors.Is(err, schema.ErrInvalidSavedFind):
		telemetry.WriteProblem(w, r, http.StatusUnprocessableEntity, "Invalid Saved Find", err.Error())
	default:
		writeSchemaError(w, r, err)
	}
}

// ─── External SQL data sources (#47) ─────────────────────────────────────────

func (h *SchemaHandler) ListDataSources(w http.ResponseWriter, r *http.Request) {
	sources, err := schemaService(r).ListDataSources(r.Context())
	if err != nil {
		writeDataSourceError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"engines": dataSourceEngines(),
		"sources": sources,
	})
}

// dataSourceEngines is what the dialog offers, named as it writes them.
func dataSourceEngines() []map[string]interface{} {
	engines := make([]map[string]interface{}, 0, len(extsource.Engines))
	for _, engine := range extsource.Engines {
		engines = append(engines, map[string]interface{}{
			"engine":       string(engine),
			"label":        engine.Label(),
			"default_port": engine.DefaultPort(),
		})
	}
	return engines
}

func (h *SchemaHandler) GetDataSource(w http.ResponseWriter, r *http.Request) {
	source, err := schemaService(r).GetDataSource(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeDataSourceError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(source)
}

func (h *SchemaHandler) CreateDataSource(w http.ResponseWriter, r *http.Request) {
	var in schema.DataSourceInput
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		telemetry.WriteProblem(w, r, http.StatusBadRequest, "Invalid JSON", "Request body contains invalid JSON format")
		return
	}
	source, err := schemaService(r).CreateDataSource(r.Context(), in)
	if err != nil {
		writeDataSourceError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(source)
}

func (h *SchemaHandler) UpdateDataSource(w http.ResponseWriter, r *http.Request) {
	var in schema.DataSourceInput
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		telemetry.WriteProblem(w, r, http.StatusBadRequest, "Invalid JSON", "Request body contains invalid JSON format")
		return
	}
	source, err := schemaService(r).UpdateDataSource(r.Context(), chi.URLParam(r, "id"), in)
	if err != nil {
		writeDataSourceError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(source)
}

func (h *SchemaHandler) DeleteDataSource(w http.ResponseWriter, r *http.Request) {
	if err := schemaService(r).DeleteDataSource(r.Context(), chi.URLParam(r, "id")); err != nil {
		writeDataSourceError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ListDataSourceTables connects to the source and answers its tables, so the
// import dialog can offer them. It is also what "Test connection" calls: a
// source that answers its catalog is a source that can be read.
//
// The password travels in the body of this request and is never stored.
func (h *SchemaHandler) ListDataSourceTables(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Password string `json:"password"`
	}
	if r.ContentLength > 0 {
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			telemetry.WriteProblem(w, r, http.StatusBadRequest, "Invalid JSON", "Request body contains invalid JSON format")
			return
		}
	}

	source, err := schemaService(r).GetDataSource(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeDataSourceError(w, r, err)
		return
	}
	tables, err := extsource.ListTables(r.Context(), source.Connection(), source.Password(body.Password))
	if err != nil {
		writeDataSourceError(w, r, err)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]interface{}{"tables": tables})
}

func writeDataSourceError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, schema.ErrDataSourceNotFound):
		telemetry.WriteProblem(w, r, http.StatusNotFound, "Data Source Not Found", err.Error())
	case errors.Is(err, schema.ErrDataSourceExists):
		telemetry.WriteProblem(w, r, http.StatusConflict, "Data Source Already Exists", err.Error())
	case errors.Is(err, schema.ErrInvalidDataSource), errors.Is(err, extsource.ErrUnsupportedEngine):
		telemetry.WriteProblem(w, r, http.StatusUnprocessableEntity, "Invalid Data Source", err.Error())
	case errors.Is(err, extsource.ErrUnsafeStatement):
		telemetry.WriteProblem(w, r, http.StatusUnprocessableEntity, "Unsafe Statement", err.Error())
	case errors.Is(err, extsource.ErrConnection):
		// The source is another machine: unreachable is not our fault, and
		// the driver's own words are what an owner needs to see.
		telemetry.WriteProblem(w, r, http.StatusBadGateway, "Data Source Unreachable", err.Error())
	default:
		writeSchemaError(w, r, err)
	}
}

// ─── Custom menus (#52) ──────────────────────────────────────────────────────

func (h *SchemaHandler) ListMenuSets(w http.ResponseWriter, r *http.Request) {
	sets, err := schemaService(r).ListMenuSets(r.Context())
	if err != nil {
		writeMenuSetError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"menus":       schema.CustomisableMenus,
		"extend_only": schema.ExtendOnlyMenus,
		"menu_sets":   sets,
	})
}

func (h *SchemaHandler) GetMenuSet(w http.ResponseWriter, r *http.Request) {
	set, err := schemaService(r).GetMenuSet(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeMenuSetError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(set)
}

func (h *SchemaHandler) CreateMenuSet(w http.ResponseWriter, r *http.Request) {
	var in schema.MenuSetInput
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		telemetry.WriteProblem(w, r, http.StatusBadRequest, "Invalid JSON", "Request body contains invalid JSON format")
		return
	}
	set, err := schemaService(r).CreateMenuSet(r.Context(), in)
	if err != nil {
		writeMenuSetError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(set)
}

func (h *SchemaHandler) UpdateMenuSet(w http.ResponseWriter, r *http.Request) {
	var in schema.MenuSetInput
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		telemetry.WriteProblem(w, r, http.StatusBadRequest, "Invalid JSON", "Request body contains invalid JSON format")
		return
	}
	set, err := schemaService(r).UpdateMenuSet(r.Context(), chi.URLParam(r, "id"), in)
	if err != nil {
		writeMenuSetError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(set)
}

func (h *SchemaHandler) DeleteMenuSet(w http.ResponseWriter, r *http.Request) {
	if err := schemaService(r).DeleteMenuSet(r.Context(), chi.URLParam(r, "id")); err != nil {
		writeMenuSetError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func writeMenuSetError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, schema.ErrMenuSetNotFound):
		telemetry.WriteProblem(w, r, http.StatusNotFound, "Menu Set Not Found", err.Error())
	case errors.Is(err, schema.ErrMenuSetExists):
		telemetry.WriteProblem(w, r, http.StatusConflict, "Menu Set Already Exists", err.Error())
	case errors.Is(err, schema.ErrInvalidMenuSet):
		telemetry.WriteProblem(w, r, http.StatusUnprocessableEntity, "Invalid Menu Set", err.Error())
	default:
		writeSchemaError(w, r, err)
	}
}

// ListScriptTriggers lists the triggers of every layout and layout object,
// with what keeps each one from running.
func (h *SchemaHandler) ListScriptTriggers(w http.ResponseWriter, r *http.Request) {
	triggers, err := schemaService(r).ListScriptTriggers(r.Context())
	if err != nil {
		telemetry.WriteInternalError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(struct {
		Triggers []schema.ScriptTrigger `json:"triggers"`
	}{triggers})
}

// SetScriptTriggersRequest switches the triggers with the given ids on or
// off, all of them or none.
type SetScriptTriggersRequest struct {
	IDs     []string `json:"ids"`
	Enabled *bool    `json:"enabled"`
}

func (h *SchemaHandler) SetScriptTriggersEnabled(w http.ResponseWriter, r *http.Request) {
	var req SetScriptTriggersRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		telemetry.WriteProblem(w, r, http.StatusBadRequest, "Invalid JSON", "Request body contains invalid JSON format")
		return
	}
	if len(req.IDs) == 0 || req.Enabled == nil {
		telemetry.WriteProblem(w, r, http.StatusUnprocessableEntity, "Validation Failed", "ids and enabled are required")
		return
	}
	update, err := schemaService(r).SetScriptTriggersEnabled(r.Context(), req.IDs, *req.Enabled)
	switch {
	case errors.Is(err, schema.ErrScriptTriggerNotFound):
		telemetry.WriteProblem(w, r, http.StatusNotFound, "Script Trigger Not Found", err.Error())
		return
	case errors.Is(err, schema.ErrScriptTriggerCannotEnable):
		telemetry.WriteProblem(w, r, http.StatusConflict, "Script Trigger Cannot Be Enabled", err.Error())
		return
	case errors.Is(err, schema.ErrScriptTriggerDuplicateID):
		telemetry.WriteProblem(w, r, http.StatusConflict, "Script Trigger Id Not Unique", err.Error())
		return
	case err != nil:
		telemetry.WriteInternalError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(update)
}
