package api

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/file4base/file4base-app/server/internal/schema"
	"github.com/file4base/file4base-app/server/internal/telemetry"
	"github.com/go-chi/chi/v5"
)

// Privilege set routes (privilege_sets.md 5.2). A set is checked against the
// caller's own set (6), not against the caller's role, so these routes need
// only a session and, on a server account, a full grant.

// privilegeSetActor is the caller of a privilege set request: an owner, or the
// account whose set limits what it may do.
func privilegeSetActor(r *http.Request) schema.PrivilegeSetActor {
	sess := currentSession(r)
	return schema.PrivilegeSetActor{UserID: sess.UserID, Full: sess.IsOwner() || sess.ServerAccount != ""}
}

// writePrivilegeSetError maps a privilege set error to its status: 404 unknown,
// 403 not allowed, 409 in use, built-in, name taken or last owner, 422 invalid,
// 501 reserved.
func writePrivilegeSetError(w http.ResponseWriter, r *http.Request, err error) {
	var inUse *schema.PrivilegeSetInUseError
	switch {
	case errors.As(err, &inUse):
		telemetry.WriteProblem(w, r, http.StatusConflict, "Privilege Set In Use", inUse.Error())
	case errors.Is(err, schema.ErrPrivilegeSetNotFound), errors.Is(err, schema.ErrPrivilegeAccountNotFound):
		telemetry.WriteProblem(w, r, http.StatusNotFound, "Not Found", err.Error())
	case errors.Is(err, schema.ErrPrivilegeSetForbidden):
		writeForbidden(w, r, err.Error())
	case errors.Is(err, schema.ErrPrivilegeSetInvalid):
		telemetry.WriteProblem(w, r, http.StatusUnprocessableEntity, "Validation Failed", err.Error())
	case errors.Is(err, schema.ErrPrivilegeSetReserved):
		telemetry.WriteProblem(w, r, http.StatusNotImplemented, "Not Implemented", err.Error())
	case errors.Is(err, schema.ErrPrivilegeSetBuiltIn),
		errors.Is(err, schema.ErrPrivilegeSetNameTaken),
		errors.Is(err, schema.ErrPrivilegeSetLastOwner):
		telemetry.WriteProblem(w, r, http.StatusConflict, "Privilege Set Conflict", err.Error())
	default:
		telemetry.WriteInternalError(w, r, err)
	}
}

func decodePrivilegeSetBody(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		telemetry.WriteProblem(w, r, http.StatusBadRequest, "Invalid JSON", "Request body contains invalid JSON format")
		return false
	}
	return true
}

// deprecatedRoute marks a route that a later minor release drops (5.2).
func deprecatedRoute(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Deprecation", "true")
		next.ServeHTTP(w, r)
	})
}

func (h *SecurityHandler) ListPrivilegeSets(w http.ResponseWriter, r *http.Request) {
	sets, err := schemaService(r).ListPrivilegeSets(r.Context(), privilegeSetActor(r))
	if err != nil {
		writePrivilegeSetError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"privilege_sets": sets})
}

func (h *SecurityHandler) CreatePrivilegeSet(w http.ResponseWriter, r *http.Request) {
	var req schema.PrivilegeSetChanges
	if !decodePrivilegeSetBody(w, r, &req) {
		return
	}
	set, err := schemaService(r).CreatePrivilegeSet(r.Context(), privilegeSetActor(r), req)
	if err != nil {
		writePrivilegeSetError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, set)
}

func (h *SecurityHandler) GetPrivilegeSet(w http.ResponseWriter, r *http.Request) {
	set, err := schemaService(r).GetPrivilegeSet(r.Context(), privilegeSetActor(r), chi.URLParam(r, "id"))
	if err != nil {
		writePrivilegeSetError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, set)
}

func (h *SecurityHandler) UpdatePrivilegeSet(w http.ResponseWriter, r *http.Request) {
	var req schema.PrivilegeSetChanges
	if !decodePrivilegeSetBody(w, r, &req) {
		return
	}
	set, err := schemaService(r).UpdatePrivilegeSet(r.Context(), privilegeSetActor(r), chi.URLParam(r, "id"), req)
	if err != nil {
		writePrivilegeSetError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, set)
}

func (h *SecurityHandler) DeletePrivilegeSet(w http.ResponseWriter, r *http.Request) {
	if err := schemaService(r).DeletePrivilegeSet(r.Context(), privilegeSetActor(r), chi.URLParam(r, "id")); err != nil {
		writePrivilegeSetError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *SecurityHandler) DuplicatePrivilegeSet(w http.ResponseWriter, r *http.Request) {
	set, err := schemaService(r).DuplicatePrivilegeSet(r.Context(), privilegeSetActor(r), chi.URLParam(r, "id"))
	if err != nil {
		writePrivilegeSetError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, set)
}

// The overrides of a set, one kind per pair of routes (2.2). A PUT replaces that
// kind as a whole.

func (h *SecurityHandler) GetPrivilegeSetTables(w http.ResponseWriter, r *http.Request) {
	rules, err := schemaService(r).GetPrivilegeSetRules(r.Context(), privilegeSetActor(r), chi.URLParam(r, "id"))
	if err != nil {
		writePrivilegeSetError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"tables": rules.Tables})
}

func (h *SecurityHandler) PutPrivilegeSetTables(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Tables []schema.PrivilegeSetTableRule `json:"tables"`
	}
	if !decodePrivilegeSetBody(w, r, &req) {
		return
	}
	if err := schemaService(r).ReplacePrivilegeSetTables(r.Context(), privilegeSetActor(r), chi.URLParam(r, "id"), req.Tables); err != nil {
		writePrivilegeSetError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "updated"})
}

func (h *SecurityHandler) GetPrivilegeSetFields(w http.ResponseWriter, r *http.Request) {
	rules, err := schemaService(r).GetPrivilegeSetRules(r.Context(), privilegeSetActor(r), chi.URLParam(r, "id"))
	if err != nil {
		writePrivilegeSetError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"fields": rules.Fields})
}

func (h *SecurityHandler) PutPrivilegeSetFields(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Fields []schema.PrivilegeSetFieldRule `json:"fields"`
	}
	if !decodePrivilegeSetBody(w, r, &req) {
		return
	}
	if err := schemaService(r).ReplacePrivilegeSetFields(r.Context(), privilegeSetActor(r), chi.URLParam(r, "id"), req.Fields); err != nil {
		writePrivilegeSetError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "updated"})
}

func (h *SecurityHandler) GetPrivilegeSetLayouts(w http.ResponseWriter, r *http.Request) {
	rules, err := schemaService(r).GetPrivilegeSetRules(r.Context(), privilegeSetActor(r), chi.URLParam(r, "id"))
	if err != nil {
		writePrivilegeSetError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"layouts": rules.Layouts})
}

func (h *SecurityHandler) PutPrivilegeSetLayouts(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Layouts []schema.PrivilegeSetLayoutRule `json:"layouts"`
	}
	if !decodePrivilegeSetBody(w, r, &req) {
		return
	}
	if err := schemaService(r).ReplacePrivilegeSetLayouts(r.Context(), privilegeSetActor(r), chi.URLParam(r, "id"), req.Layouts); err != nil {
		writePrivilegeSetError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "updated"})
}

func (h *SecurityHandler) GetPrivilegeSetValueLists(w http.ResponseWriter, r *http.Request) {
	rules, err := schemaService(r).GetPrivilegeSetRules(r.Context(), privilegeSetActor(r), chi.URLParam(r, "id"))
	if err != nil {
		writePrivilegeSetError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"value_lists": rules.ValueLists})
}

func (h *SecurityHandler) PutPrivilegeSetValueLists(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ValueLists []schema.PrivilegeSetValueListRule `json:"value_lists"`
	}
	if !decodePrivilegeSetBody(w, r, &req) {
		return
	}
	if err := schemaService(r).ReplacePrivilegeSetValueLists(r.Context(), privilegeSetActor(r), chi.URLParam(r, "id"), req.ValueLists); err != nil {
		writePrivilegeSetError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "updated"})
}

func (h *SecurityHandler) GetPrivilegeSetScripts(w http.ResponseWriter, r *http.Request) {
	rules, err := schemaService(r).GetPrivilegeSetRules(r.Context(), privilegeSetActor(r), chi.URLParam(r, "id"))
	if err != nil {
		writePrivilegeSetError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"scripts": rules.Scripts})
}

func (h *SecurityHandler) PutPrivilegeSetScripts(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Scripts []schema.PrivilegeSetScriptRule `json:"scripts"`
	}
	if !decodePrivilegeSetBody(w, r, &req) {
		return
	}
	if err := schemaService(r).ReplacePrivilegeSetScripts(r.Context(), privilegeSetActor(r), chi.URLParam(r, "id"), req.Scripts); err != nil {
		writePrivilegeSetError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "updated"})
}

// AssignPrivilegeSet gives an account a set: {"privilege_set_id": "…"}.
func (h *SecurityHandler) AssignPrivilegeSet(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if refuseServerAccountRow(w, r, id) {
		return
	}
	var req struct {
		PrivilegeSetID string `json:"privilege_set_id"`
	}
	if !decodePrivilegeSetBody(w, r, &req) {
		return
	}
	if req.PrivilegeSetID == "" {
		telemetry.WriteProblem(w, r, http.StatusUnprocessableEntity, "Validation Failed", "privilege_set_id is required")
		return
	}
	svc := schemaService(r)
	target, err := svc.GetUser(r.Context(), id)
	if err != nil {
		telemetry.WriteProblem(w, r, http.StatusNotFound, "User Not Found", err.Error())
		return
	}
	if !h.guardSuperOwnerTarget(w, r, target) {
		return
	}
	if err := svc.AssignPrivilegeSet(r.Context(), privilegeSetActor(r), id, req.PrivilegeSetID); err != nil {
		writePrivilegeSetError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "updated"})
}
