package api

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/file4base/file4base-app/server/internal/auth"
	"github.com/file4base/file4base-app/server/internal/containermeta"
	"github.com/file4base/file4base-app/server/internal/data"
	"github.com/file4base/file4base-app/server/internal/dataio"
	"github.com/file4base/file4base-app/server/internal/dbal"
	"github.com/file4base/file4base-app/server/internal/extsource"
	"github.com/file4base/file4base-app/server/internal/repetition"
	"github.com/file4base/file4base-app/server/internal/schema"
	"github.com/file4base/file4base-app/server/internal/sourcetext"
	"github.com/file4base/file4base-app/server/internal/telemetry"
	"github.com/file4base/file4base-app/server/internal/validation"
	"github.com/go-chi/chi/v5"
)

// DataHandler serves record CRUD and Find Mode queries on the user tables of
// the database the caller is signed in to.
//
// Only tables registered in the system catalog are reachable; sys_* tables are
// not. Owners and admins have full access. For regular users the access level
// is derived from their layout permissions (see schema.Service.TableAccess).
type DataHandler struct{}

func NewDataHandler() *DataHandler {
	return &DataHandler{}
}

func (h *DataHandler) RegisterRoutes(r chi.Router) {
	r.Route("/api/v1/data/{table}", func(r chi.Router) {
		r.Use(RequireSession)
		r.Get("/", h.ListRows)
		r.Post("/", h.InsertRow)
		r.Post("/find", h.FindRows)
		r.Post("/summary", h.SummarizeRows)
		r.Post("/evaluate", h.EvaluateExpression)
		// Bringing records in or out in bulk is a capability an owner can
		// withhold from a role (#39), enforced here rather than in a client.
		r.With(RequireCapability(schema.CapabilityBulkImport)).Post("/import/preview", h.PreviewImport)
		r.With(RequireCapability(schema.CapabilityBulkImport)).Post("/import", h.ImportRows)
		r.With(RequireCapability(schema.CapabilityBulkExport)).Post("/export", h.ExportRows)
		r.Post("/related", h.ListRelatedRowsBatch)
		r.Post("/related-first", h.FirstRelatedAlong)
		r.Post("/related-first/update", h.UpdateFirstRelatedAlong)
		r.Post("/related-along", h.RelatedAlong)
		r.Post("/relookup", h.RelookupRows)
		r.Get("/serials/{field}", h.GetNextSerialValue)
		r.Put("/serials/{field}", h.SetNextSerialValue)
		r.Get("/{id}", h.GetRow)
		r.Post("/{id}/duplicate", h.DuplicateRow)
		r.Get("/{id}/related", h.ListRelatedRows)
		r.Post("/{id}/related", h.CreateRelatedRow)
		r.Put("/{id}", h.UpdateRow)
		r.Delete("/{id}", h.DeleteRow)
	})
}

// authorize resolves the data service for the request and enforces the
// caller's access level on the table. It writes the error response itself
// and returns ok=false when the request must not proceed.
func (h *DataHandler) authorize(w http.ResponseWriter, r *http.Request, table string, write bool) (*data.Service, bool) {
	return h.authorizeAction(w, r, table, write, "")
}

func (h *DataHandler) authorizeAction(w http.ResponseWriter, r *http.Request, table string, write bool, action string) (*data.Service, bool) {
	return h.authorizeFields(w, r, table, write, action, false)
}

// authorizeFields is authorizeAction for a route. A fieldAware route checks the
// fields it reads or writes against the account's field access itself (see
// fieldPolicy). Any other route, but a delete, which writes no field, does not
// run on a table whose fields the account may not see or may only view: it has
// no field check, so it refuses rather than leak or change them.
func (h *DataHandler) authorizeFields(w http.ResponseWriter, r *http.Request, table string, write bool, action string, fieldAware bool) (*data.Service, bool) {
	driver, _ := dbal.DriverFromContext(r.Context())
	sess := currentSession(r)

	if !sess.IsAdmin() {
		privileges, err := recordPrivileges(r.Context(), schema.NewService(driver), sess.UserID, table)
		if err != nil {
			telemetry.WriteInternalError(w, r, err)
			return nil, false
		}
		if refusal := privileges.refusal(write, action); refusal != "" {
			// The records of another solution are refused as the account
			// the session group holds there, which the message names, with
			// the file reference and the solution (#107).
			if external := externalOrigin(r); external != nil && write {
				if action == "" {
					action = data.ActionEdit
				}
				refusal = external.Wrap(&data.PermissionError{Account: sess.Username, Table: table, Action: action}).Error()
			}
			writeForbidden(w, r, refusal)
			return nil, false
		}
	}

	if !fieldAware && action != data.ActionDelete && !sess.IsAdmin() {
		policy, err := fieldPolicyOf(r.Context(), driver, sess, table)
		if err != nil {
			telemetry.WriteInternalError(w, r, err)
			return nil, false
		}
		if policy.refusesRoute(write) {
			writeForbidden(w, r, "the privileges of this account restrict fields of this table, and this request does not check them")
			return nil, false
		}
	}

	return callerDataService(r), true
}

// fieldPolicy is what the privilege set of an account says of the fields of
// one table (privilege_sets.md 3.1), by lower-cased column name. Nil when the
// account has no restriction, as an administrator's.
type fieldPolicy map[string]string

func fieldPolicyOf(ctx context.Context, driver dbal.DatabaseDriver, sess auth.Session, table string) (fieldPolicy, error) {
	if sess.IsAdmin() {
		return nil, nil
	}
	restricted, err := schema.NewService(driver).RestrictedFields(ctx, sess.UserID, table)
	if err != nil {
		return nil, err
	}
	p := fieldPolicy{}
	for name, access := range restricted {
		p[normalizeFieldKey(name)] = access
	}
	return p, nil
}

// normalizeFieldKey reduces a record, sort or criterion key to the
// lower-cased column name of the field it names: surrounding spaces, an
// optional "Occurrence::" qualifier (for related reads and layouts) and a
// "[n]" repetition suffix (repetition.Split) are stripped in one place.
func normalizeFieldKey(key string) string {
	key = strings.TrimSpace(key)
	if i := strings.LastIndex(key, "::"); i >= 0 {
		key = strings.TrimSpace(key[i+2:])
	}
	if field, _, ok := repetition.Split(key); ok {
		key = field
	}
	return strings.ToLower(key)
}

// policyFor is the field policy of a table for the request's session.
func policyFor(w http.ResponseWriter, r *http.Request, table string) (fieldPolicy, bool) {
	driver, _ := dbal.DriverFromContext(r.Context())
	policy, err := fieldPolicyOf(r.Context(), driver, currentSession(r), table)
	if err != nil {
		telemetry.WriteInternalError(w, r, err)
		return nil, false
	}
	return policy, true
}

// access is the restriction of the field a record key names.
func (p fieldPolicy) access(name string) string {
	return p[normalizeFieldKey(name)]
}

// hides reports whether a field may not be read: no_access.
func (p fieldPolicy) hides(name string) bool {
	return p.access(name) == schema.FieldNoAccess
}

// blocksWrite reports whether a field may not be written: view_only or no_access.
func (p fieldPolicy) blocksWrite(name string) bool {
	a := p.access(name)
	return a == schema.FieldViewOnly || a == schema.FieldNoAccess
}

// refusesRoute reports whether a route without a field check must not run: a
// field is hidden from the account, or the route writes a field it may only view.
func (p fieldPolicy) refusesRoute(write bool) bool {
	for _, access := range p {
		if access == schema.FieldNoAccess || (write && access == schema.FieldViewOnly) {
			return true
		}
	}
	return false
}

// strip takes the hidden fields out of records, and out of their attached
// source texts and container metadata, before they are sent.
func (p fieldPolicy) strip(rows ...map[string]interface{}) {
	if len(p) == 0 {
		return
	}
	for _, row := range rows {
		for name := range row {
			if p.hides(name) {
				delete(row, name)
			}
		}
		if texts, ok := row[sourcetext.Key].(map[string]string); ok {
			for name := range texts {
				if p.hides(name) {
					delete(texts, name)
				}
			}
			if len(texts) == 0 {
				delete(row, sourcetext.Key)
			}
		}
		if meta, ok := row[containermeta.Key].(map[string]containermeta.Entry); ok {
			for name := range meta {
				if p.hides(name) {
					delete(meta, name)
				}
			}
			if len(meta) == 0 {
				delete(row, containermeta.Key)
			}
		}
	}
}

// refuseHidden writes the refusal for the first of names that the account may
// not read, and reports whether the request may go on. An empty name is no field.
func refuseHidden(w http.ResponseWriter, r *http.Request, p fieldPolicy, names ...string) bool {
	for _, name := range names {
		if name != "" && p.hides(name) {
			writeForbidden(w, r, "you do not have access to the field "+name)
			return false
		}
	}
	return true
}

// refuseWritten writes the refusal for the first field of record that the
// account may not write, and reports whether the request may go on.
func refuseWritten(w http.ResponseWriter, r *http.Request, p fieldPolicy, record map[string]interface{}) bool {
	for name := range record {
		if p.blocksWrite(name) {
			writeForbidden(w, r, "you do not have permission to modify the field "+name)
			return false
		}
	}
	return true
}

// RecordPrivileges are what a session may do with the records of a table:
// what the data routes allow it, and what a client enables.
type RecordPrivileges struct {
	Read   bool `json:"read"`
	Create bool `json:"create"`
	Edit   bool `json:"edit"`
	Delete bool `json:"delete"`
}

// allPrivileges are an administrator's.
var allPrivileges = RecordPrivileges{Read: true, Create: true, Edit: true, Delete: true}

// recordPrivileges works out a non-administrator's privileges on a table:
// the access level of the table, and, when it is read-write, the record
// privileges its privilege set gives (TableRights).
func recordPrivileges(ctx context.Context, svc *schema.Service, userID, table string) (RecordPrivileges, error) {
	level, err := svc.TableAccess(ctx, userID, table)
	if err != nil {
		return RecordPrivileges{}, err
	}
	switch level {
	case schema.AccessNone:
		return RecordPrivileges{}, nil
	case schema.AccessReadWrite:
	default:
		return RecordPrivileges{Read: true}, nil
	}
	create, edit, del, err := svc.TableRights(ctx, userID, table)
	if err != nil {
		return RecordPrivileges{}, err
	}
	return RecordPrivileges{Read: true, Create: create, Edit: edit, Delete: del}, nil
}

// sessionPrivileges are a session's privileges on a table of its solution.
func sessionPrivileges(ctx context.Context, driver dbal.DatabaseDriver, sess auth.Session, table string) (RecordPrivileges, error) {
	if sess.IsAdmin() {
		return allPrivileges, nil
	}
	return recordPrivileges(ctx, schema.NewService(driver), sess.UserID, table)
}

// allows reports whether the privileges cover a write action.
func (p RecordPrivileges) allows(action string) bool {
	switch action {
	case data.ActionCreate:
		return p.Create
	case data.ActionEdit:
		return p.Edit
	case data.ActionDelete:
		return p.Delete
	}
	return p.Create || p.Edit || p.Delete
}

// refusal says why a request is refused, or is empty when it may proceed.
// A write with no action needs the read-write access level only.
func (p RecordPrivileges) refusal(write bool, action string) string {
	switch {
	case !p.Read:
		return "you do not have access to this table"
	case write && !p.Create && !p.Edit && !p.Delete:
		return "you have read-only access to this table"
	case !write || action == "" || p.allows(action):
		return ""
	case action == data.ActionCreate:
		return "you do not have permission to create records in this table"
	case action == data.ActionEdit:
		return "you do not have permission to modify records in this table"
	}
	return "you do not have permission to delete records in this table"
}

// callerDataService is the data service of a request's database, reading
// related records as the caller: a calculation or a value list that reads a
// table they may not read gets <No Access>, not its data. A read through an
// occurrence of another solution's table goes to that solution, as the
// account the caller's session group holds there (#107).
func callerDataService(r *http.Request) *data.Service {
	driver, _ := dbal.DriverFromContext(r.Context())
	svc := dataServiceAs(driver, currentSession(r))
	if peers := peersOf(r); peers != nil {
		svc.WithPeers(peers)
	}
	return svc
}

// dataServiceAs is the data service of a solution reading as one of its
// sessions, with that session's access: what it may read, and, for the
// records of another solution a request of this one writes (#107), what it
// may create and delete.
func dataServiceAs(driver dbal.DatabaseDriver, sess auth.Session) *data.Service {
	dataSvc := data.NewService(driver).WithDatabase(sess.Database).WithAccount(sess.Username)
	if !sess.IsAdmin() {
		schemaSvc, userID, username := schema.NewService(driver), sess.UserID, sess.Username
		dataSvc.WithReadAccess(func(ctx context.Context, table string) (bool, error) {
			level, err := schemaSvc.TableAccess(ctx, userID, table)
			return level != schema.AccessNone, err
		})
		dataSvc.WithHiddenFields(func(ctx context.Context, table string) (map[string]bool, error) {
			restricted, err := schemaSvc.RestrictedFields(ctx, userID, table)
			if err != nil {
				return nil, err
			}
			hidden := make(map[string]bool, len(restricted))
			for name, access := range restricted {
				if access == schema.FieldNoAccess {
					hidden[normalizeFieldKey(name)] = true
				}
			}
			return hidden, nil
		})
		dataSvc.WithWriteAccess(func(ctx context.Context, table, action string) error {
			privileges, err := recordPrivileges(ctx, schemaSvc, userID, table)
			if err != nil {
				return err
			}
			if !privileges.allows(action) {
				return &data.PermissionError{Account: username, Table: table, Action: action}
			}
			return nil
		})
	}
	return dataSvc
}

// EvaluateExpressionBody is what the Data Viewer asks (#50).
type EvaluateExpressionBody struct {
	// Expressions are evaluated in the order they are given, each on its
	// own: one that does not parse does not stop the others, because a
	// viewer shows a list and a typo in one line must not blank the rest.
	Expressions []string `json:"expressions"`

	// Expression is the single-expression form, for a caller that watches one.
	Expression string `json:"expression"`

	// RecordID is the record to evaluate against. Without one the
	// expressions are evaluated against no record, so every field reads as
	// empty and a formula like UPPER("ab") still answers.
	RecordID string `json:"record_id"`

	// RecordIDs evaluates every expression against each of these records,
	// at most maxEvaluatedRecords: what a list of records whose layout hides
	// objects by a calculation asks, in one request. The answer is then
	// {"records": {"<record id>": [results]}}.
	RecordIDs []string `json:"record_ids"`

	// Occurrence is the table occurrence, by name or id, the record is seen
	// from: a layout's, whose related fields are related to it. Empty is
	// the table's own occurrence.
	Occurrence string `json:"occurrence"`

	// ResultType is how to read the answer: Text, Number, Date, Timestamp or
	// Boolean. Text when it is left out.
	ResultType string `json:"result_type"`

	// Variables are a script's $ and $$ variables, by name ("$total"), for
	// a script step evaluating a formula. The variables an expression sets
	// with Let come back in its result.
	Variables map[string]any `json:"variables,omitempty"`

	// Get answers the Get functions only the client knows, by selector
	// ("ScriptParameter", "LayoutName", …).
	Get map[string]any `json:"get,omitempty"`

	// Values are the fields of the record being edited and not committed
	// yet, by name: the expressions read them in place of what is stored.
	Values map[string]any `json:"values,omitempty"`

	// Self is, for the expression at the same index, what Self reads: the
	// field a layout object shows, or the text a text or a button shows,
	// whose conditions FileMaker evaluates with Self as the object's value.
	// A null entry, or none, leaves Self unknown.
	Self []*data.SelfField `json:"self,omitempty"`

	// Context is the record of the layout a portal shows the records
	// evaluated on: the layout's occurrence and the record's id. The
	// records are then the portal's rows, seen from the portal's
	// occurrence, and each is evaluated as FileMaker evaluates a portal
	// row's conditions and the portal's filter: a reference to the layout's
	// own fields reads the layout's record, one to the portal's occurrence
	// (or through it) reads the row (see data.ContextRecord). The caller
	// must be able to read the layout's table too.
	Context *data.ContextRecord `json:"context,omitempty"`

	// PortalRow is, for a layout's record (RecordID, seen from Occurrence),
	// the active portal row, as a script running from a portal row's
	// button sees it: the portal's occurrence, by name or id, and the row's
	// record id. A reference to a field of the portal's occurrence then
	// reads the row, one through it the records related to the row, while
	// the layout's record stays the current one (see data.PortalRow). A row
	// of another solution's table is read there, as the portal reads it.
	// It needs RecordID; not with Context, nor with RecordIDs.
	PortalRow *data.PortalRow `json:"portal_row,omitempty"`
}

// EvaluateExpression computes expressions against a record with the engine
// the calculation fields use, so the Data Viewer and the field agree (#50).
//
//	POST /api/v1/data/{table}/evaluate
//
// It only reads: evaluating a formula is all the engine can do, and the
// caller needs no more than read access to the table.
func (h *DataHandler) EvaluateExpression(w http.ResponseWriter, r *http.Request) {
	table := requestTable(r)
	svc, ok := h.authorizeFields(w, r, table, false, "", true)
	if !ok {
		return
	}
	h.evaluate(w, r, svc, table, "", false)
}

// EvaluateOccurrenceExpression is EvaluateExpression for records of the
// occurrence, which it is seen from: a portal's rows, with the record of
// the layout they are shown on as context. Those of an occurrence of
// another solution's table are read there, as the account the caller's
// session group holds there, as the portal reads them; the formula, which
// names this solution's occurrences, is evaluated here, and the layout's
// record is read as the caller. Such rows are only evaluated with a
// context.
//
//	POST /api/v1/occurrences/{occurrence}/records/evaluate
func (h *DataHandler) EvaluateOccurrenceExpression(w http.ResponseWriter, r *http.Request) {
	occurrence := chi.URLParam(r, "occurrence")
	svc := callerDataService(r)
	origin, err := svc.OccurrenceOrigin(r.Context(), occurrence)
	if err != nil {
		writeOccurrenceError(w, r, err)
		return
	}
	if origin.External == nil {
		var ok bool
		if svc, ok = h.authorizeFields(w, r, origin.Table, false, "", true); !ok {
			return
		}
	}
	h.evaluate(w, r, svc, origin.Table, occurrence, origin.External != nil)
}

// evaluate answers an evaluation request on table, seen from occurrence
// when it is given, else from the one the body names. external tells an
// occurrence of another solution's table.
func (h *DataHandler) evaluate(w http.ResponseWriter, r *http.Request, svc *data.Service, table, occurrence string, external bool) {
	var body EvaluateExpressionBody
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		telemetry.WriteProblem(w, r, http.StatusBadRequest, "Invalid JSON", "Request body contains invalid JSON format")
		return
	}
	if occurrence != "" {
		body.Occurrence = occurrence
	}
	if external && body.Context == nil {
		telemetry.WriteProblem(w, r, http.StatusUnprocessableEntity, "Context Required",
			"the records of another solution's table are evaluated in the record of the layout they are shown on: give it as the context")
		return
	}

	if body.PortalRow != nil && (body.Context != nil || len(body.RecordIDs) > 0) {
		telemetry.WriteProblem(w, r, http.StatusUnprocessableEntity, "Portal Row Not Allowed",
			"an active portal row is given for one layout record: not with a context nor with several records")
		return
	}
	if body.PortalRow != nil && strings.TrimSpace(body.RecordID) == "" {
		telemetry.WriteProblem(w, r, http.StatusUnprocessableEntity, "Record Required",
			"an active portal row is a row of a portal on a layout's record: give the record's id")
		return
	}

	expressions := body.Expressions
	if len(expressions) == 0 && strings.TrimSpace(body.Expression) != "" {
		expressions = []string{body.Expression}
	}
	if len(expressions) == 0 {
		telemetry.WriteProblem(w, r, http.StatusUnprocessableEntity, "Nothing to Evaluate",
			"give an expression to evaluate")
		return
	}
	if len(expressions) > maxWatchedExpressions {
		telemetry.WriteProblem(w, r, http.StatusUnprocessableEntity, "Too Many Expressions",
			fmt.Sprintf("at most %d expressions are evaluated in one request", maxWatchedExpressions))
		return
	}

	if len(body.RecordIDs) > maxEvaluatedRecords {
		telemetry.WriteProblem(w, r, http.StatusUnprocessableEntity, "Too Many Records",
			fmt.Sprintf("at most %d records are evaluated in one request", maxEvaluatedRecords))
		return
	}
	// On a table's route, this solution's tables only: an occurrence of
	// another solution's table with the same name is read through its
	// occurrence's route (data.ErrOccurrenceElsewhere).
	env := data.EvaluationEnv{Variables: body.Variables, Get: body.Get, Values: body.Values, Self: body.Self,
		Context: body.Context, External: external, PortalRow: body.PortalRow}
	if len(body.RecordIDs) > 0 {
		// Evaluated in one context, resolved once for every record.
		evaluations, err := svc.EvaluateExpressionsForRecords(r.Context(), table, body.Occurrence, body.RecordIDs,
			expressions, body.ResultType, env)
		if err != nil {
			writeEvaluationError(w, r, err)
			return
		}
		records := make(map[string]interface{}, len(body.RecordIDs))
		for i, id := range body.RecordIDs {
			if evaluations[i] == nil {
				// A record deleted since the list was read answers nothing.
				records[id] = nil
				continue
			}
			records[id] = evaluationResults(expressions, evaluations[i])
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]interface{}{"records": records})
		return
	}
	// A record that is not there, or a table that is not reachable, is
	// about the request rather than about one expression.
	evaluations, err := svc.EvaluateExpressionsIn(r.Context(), table, body.Occurrence, body.RecordID, expressions, body.ResultType, env)
	if err != nil {
		writeEvaluationError(w, r, err)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]interface{}{"results": evaluationResults(expressions, evaluations)})
}

// evaluationResults is the answer to each expression evaluated on a record.
func evaluationResults(expressions []string, evaluations []data.ExpressionResult) []map[string]interface{} {
	results := make([]map[string]interface{}, 0, len(expressions))
	for i, e := range evaluations {
		if e.Err != nil {
			results = append(results, map[string]interface{}{
				"expression": expressions[i],
				"error":      strings.TrimPrefix(e.Err.Error(), "invalid expression: "),
			})
			continue
		}
		result := map[string]interface{}{
			"expression":     e.Expression,
			"value":          e.Value,
			"text":           e.Text,
			"result_type":    e.ResultType,
			"fields":         e.Fields,
			"unknown_fields": e.UnknownFields,
			"record_id":      e.RecordID,
		}
		if len(e.Variables) > 0 {
			result["variables"] = e.Variables
		}
		results = append(results, result)
	}
	return results
}

// writeEvaluationError answers an evaluation the request itself stops.
func writeEvaluationError(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, data.ErrOccurrenceElsewhere) {
		telemetry.WriteProblem(w, r, http.StatusUnprocessableEntity, "Occurrence of Another Solution",
			"the records of an occurrence of another solution's table are evaluated through /api/v1/occurrences/{occurrence}/records/evaluate")
		return
	}
	writeDataError(w, r, http.StatusBadRequest, "Evaluation Error", err)
}

// maxWatchedExpressions bounds one request, since each one reads the record
// again.
const maxWatchedExpressions = 50

// maxEvaluatedRecords bounds the records of one evaluation request.
const maxEvaluatedRecords = 100

// writeDataError maps data-layer errors to RFC 9457 responses.
func writeDataError(w http.ResponseWriter, r *http.Request, fallbackStatus int, title string, err error) {
	switch {
	// First: it wraps the error that stopped the delete, which says why but
	// not that another solution's records are already gone.
	case errors.Is(err, data.ErrPartialDelete):
		writePartialDelete(w, r, err)
	case dbal.IsTooManyConnections(err):
		telemetry.WriteDatabaseBusy(w, r)
	case errors.Is(err, data.ErrNoPermission):
		writeForbidden(w, r, err.Error())
	case errors.Is(err, data.ErrTableNotFound):
		telemetry.WriteProblem(w, r, http.StatusNotFound, "Table Not Found", err.Error())
	case errors.Is(err, data.ErrRecordNotFound), errors.Is(err, data.ErrContextNotFound),
		errors.Is(err, data.ErrPortalRowNotFound):
		telemetry.WriteProblem(w, r, http.StatusNotFound, "Record Not Found", err.Error())
	case errors.Is(err, data.ErrOccurrenceNotFound):
		telemetry.WriteProblem(w, r, http.StatusNotFound, "Table Occurrence Not Found", err.Error())
	case errors.Is(err, data.ErrInvalidExpression):
		telemetry.WriteProblem(w, r, http.StatusUnprocessableEntity, "Invalid Expression", err.Error())
	case errors.Is(err, dataio.ErrSourceTooLarge):
		telemetry.WriteProblem(w, r, http.StatusRequestEntityTooLarge, "Source File Too Large", err.Error())
	case errors.Is(err, dataio.ErrInvalidSource):
		telemetry.WriteProblem(w, r, http.StatusUnprocessableEntity, "Invalid Source File", err.Error())
	case errors.Is(err, data.ErrImport):
		telemetry.WriteProblem(w, r, http.StatusUnprocessableEntity, "Import Failed", err.Error())
	case errors.Is(err, data.ErrInvalidSummary):
		telemetry.WriteProblem(w, r, http.StatusUnprocessableEntity, "Invalid Summary Field", err.Error())
	case errors.Is(err, data.ErrExternalUnavailable):
		writeExternalUnavailable(w, r, err)
	case errors.Is(err, data.ErrRelationshipNotFound):
		telemetry.WriteProblem(w, r, http.StatusNotFound, "Relationship Not Found", err.Error())
	case errors.Is(err, data.ErrCreationNotAllowed):
		telemetry.WriteProblem(w, r, http.StatusForbidden, "Creation Not Allowed", err.Error())
	case errors.Is(err, data.ErrNoMatchValue):
		telemetry.WriteProblem(w, r, http.StatusUnprocessableEntity, "No Match Value", err.Error())
	case errors.Is(err, data.ErrProhibitedModification):
		telemetry.WriteProblem(w, r, http.StatusUnprocessableEntity, "Prohibited Modification", err.Error())
	case errors.Is(err, data.ErrNotSerial):
		telemetry.WriteProblem(w, r, http.StatusUnprocessableEntity, "Not a Serial Number Field", err.Error())
	case errors.Is(err, data.ErrUnknownField):
		telemetry.WriteProblem(w, r, http.StatusBadRequest, "Unknown Field", err.Error())
	case errors.Is(err, data.ErrUnstoredField):
		telemetry.WriteProblem(w, r, http.StatusUnprocessableEntity, "Unstored Calculation", err.Error())
	case errors.Is(err, data.ErrTooManyRelated):
		telemetry.WriteProblem(w, r, http.StatusUnprocessableEntity, "Too Many Related Records", err.Error())
	case errors.Is(err, data.ErrFindTooBroad):
		telemetry.WriteProblem(w, r, http.StatusUnprocessableEntity, "Find Too Broad", err.Error())
	case errors.Is(err, data.ErrTooManyToCompute):
		telemetry.WriteProblem(w, r, http.StatusUnprocessableEntity, "Too Many Records to Compute", err.Error())
	case errors.Is(err, validation.ErrValidation):
		var ve *validation.Error
		errors.As(err, &ve)
		telemetry.WriteValidationProblem(w, r, ve.Message, []telemetry.InvalidParam{{Name: ve.Field, Reason: ve.Rule, Overridable: ve.Overridable}})
	case errors.Is(err, data.ErrInvalidValue):
		telemetry.WriteProblem(w, r, http.StatusBadRequest, "Invalid Value", err.Error())
	default:
		telemetry.WriteProblem(w, r, fallbackStatus, title, err.Error())
	}
}

// parseSortOrder reads the `sort` query parameter, which may be repeated or
// comma-separated and orders by each field in turn. A leading "-" sorts that
// field descending:
//
//	?sort=company&sort=-fee_paid
//	?sort=company,-fee_paid
//
// It supersedes sort_by/sort_asc, which stay for callers that only ever sort by
// one field.
func parseSortOrder(values []string) []data.SortField {
	var order []data.SortField
	for _, value := range values {
		order = append(order, data.ParseSortSpec(value)...)
	}
	return order
}

func (h *DataHandler) ListRows(w http.ResponseWriter, r *http.Request) {
	table := requestTable(r)
	svc, ok := h.authorizeFields(w, r, table, false, "", true)
	if !ok {
		return
	}
	policy, ok := policyFor(w, r, table)
	if !ok {
		return
	}

	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
	sortBy := r.URL.Query().Get("sort_by")
	sortAsc := r.URL.Query().Get("sort_asc") != "false"
	sort := parseSortOrder(r.URL.Query()["sort"])
	names := []string{sortBy}
	for _, f := range sort {
		names = append(names, f.Field)
	}
	if !refuseHidden(w, r, policy, names...) {
		return
	}

	rows, err := svc.ListRows(r.Context(), table, data.QueryOptions{
		Limit:   limit,
		Offset:  offset,
		SortBy:  sortBy,
		SortAsc: sortAsc,
		Sort:    sort,
	})
	if err != nil {
		writeDataError(w, r, http.StatusInternalServerError, "Internal Server Error", err)
		return
	}
	if err := svc.AttachSourceText(r.Context(), table, rows); err != nil {
		writeDataError(w, r, http.StatusInternalServerError, "Internal Server Error", err)
		return
	}
	if err := svc.AttachContainerMeta(r.Context(), table, rows); err != nil {
		writeDataError(w, r, http.StatusInternalServerError, "Internal Server Error", err)
		return
	}
	policy.strip(rows...)

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(rows)
}

func (h *DataHandler) InsertRow(w http.ResponseWriter, r *http.Request) {
	table := requestTable(r)
	svc, ok := h.authorizeFields(w, r, table, true, "create", true)
	if !ok {
		return
	}
	policy, ok := policyFor(w, r, table)
	if !ok {
		return
	}

	record, err := decodeRecord(r)
	if err != nil {
		telemetry.WriteProblem(w, r, http.StatusBadRequest, "Invalid JSON", "Request body contains invalid JSON format")
		return
	}
	if !refuseWritten(w, r, policy, record) {
		return
	}

	inserted, err := svc.InsertRow(entryContext(r), table, record)
	if err != nil {
		writeDataError(w, r, http.StatusBadRequest, "Data Insert Error", err)
		return
	}
	policy.strip(inserted)

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(inserted)
}

func (h *DataHandler) GetRow(w http.ResponseWriter, r *http.Request) {
	table := requestTable(r)
	id := chi.URLParam(r, "id")
	svc, ok := h.authorizeFields(w, r, table, false, "", true)
	if !ok {
		return
	}
	policy, ok := policyFor(w, r, table)
	if !ok {
		return
	}

	row, err := svc.GetRow(r.Context(), table, id)
	if err != nil {
		writeDataError(w, r, http.StatusNotFound, "Record Not Found", err)
		return
	}
	if err := svc.AttachSourceText(r.Context(), table, []map[string]interface{}{row}); err != nil {
		writeDataError(w, r, http.StatusInternalServerError, "Internal Server Error", err)
		return
	}
	if err := svc.AttachContainerMeta(r.Context(), table, []map[string]interface{}{row}); err != nil {
		writeDataError(w, r, http.StatusInternalServerError, "Internal Server Error", err)
		return
	}
	policy.strip(row)

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(row)
}

func (h *DataHandler) UpdateRow(w http.ResponseWriter, r *http.Request) {
	table := requestTable(r)
	id := chi.URLParam(r, "id")
	svc, ok := h.authorizeFields(w, r, table, true, "edit", true)
	if !ok {
		return
	}
	policy, ok := policyFor(w, r, table)
	if !ok {
		return
	}

	updates, err := decodeRecord(r)
	if err != nil {
		telemetry.WriteProblem(w, r, http.StatusBadRequest, "Invalid JSON", "Request body contains invalid JSON format")
		return
	}
	if !refuseWritten(w, r, policy, updates) {
		return
	}

	updated, err := svc.UpdateRow(entryContext(r), table, id, updates)
	if err != nil {
		writeDataError(w, r, http.StatusBadRequest, "Data Update Error", err)
		return
	}
	if err := svc.AttachSourceText(r.Context(), table, []map[string]interface{}{updated}); err != nil {
		writeDataError(w, r, http.StatusInternalServerError, "Internal Server Error", err)
		return
	}
	if err := svc.AttachContainerMeta(r.Context(), table, []map[string]interface{}{updated}); err != nil {
		writeDataError(w, r, http.StatusInternalServerError, "Internal Server Error", err)
		return
	}
	policy.strip(updated)

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(updated)
}

func (h *DataHandler) DeleteRow(w http.ResponseWriter, r *http.Request) {
	table := requestTable(r)
	id := chi.URLParam(r, "id")
	svc, ok := h.authorizeAction(w, r, table, true, "delete")
	if !ok {
		return
	}

	if err := svc.DeleteRow(r.Context(), table, id); err != nil {
		writeDataError(w, r, http.StatusBadRequest, "Data Delete Error", err)
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

type FindRequestBody struct {
	Requests []data.FindRequest `json:"requests"`
	Options  data.QueryOptions  `json:"options"`
}

func (h *DataHandler) FindRows(w http.ResponseWriter, r *http.Request) {
	table := requestTable(r)
	svc, ok := h.authorizeFields(w, r, table, false, "", true)
	if !ok {
		return
	}
	policy, ok := policyFor(w, r, table)
	if !ok {
		return
	}

	var body FindRequestBody
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		telemetry.WriteProblem(w, r, http.StatusBadRequest, "Invalid JSON", "Request body contains invalid JSON format")
		return
	}
	// A find on a hidden field would tell the account what it cannot see, by
	// the records it finds, and a sort on one would order them by it. Criteria
	// on a related record's field are checked below by authorizeFindRelations.
	names := []string{body.Options.SortBy}
	for _, req := range body.Requests {
		for _, c := range req.Criteria {
			if c.RelationshipID == "" && len(c.OccurrencePath) == 0 {
				names = append(names, c.FieldName)
			}
		}
	}
	for _, f := range body.Options.Sort {
		names = append(names, f.Field)
	}
	if !refuseHidden(w, r, policy, names...) {
		return
	}

	if !h.authorizeFindRelations(w, r, svc, table, body.Requests) {
		return
	}

	results, err := svc.ExecuteFind(r.Context(), table, body.Requests, body.Options)
	if err != nil {
		writeDataError(w, r, http.StatusBadRequest, "Find Query Error", err)
		return
	}
	if err := svc.AttachSourceText(r.Context(), table, results); err != nil {
		writeDataError(w, r, http.StatusInternalServerError, "Internal Server Error", err)
		return
	}
	if err := svc.AttachContainerMeta(r.Context(), table, results); err != nil {
		writeDataError(w, r, http.StatusInternalServerError, "Internal Server Error", err)
		return
	}
	policy.strip(results...)

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(results)
}

// ImportBody is what the import endpoints take: the file itself, base64 so it
// travels in JSON beside the settings, and how to read it.
type ImportBody struct {
	FileName string `json:"file_name"`

	// The file, base64 encoded (standard alphabet, padding optional).
	Content string `json:"content"`

	Format        string `json:"format"`
	HasHeader     bool   `json:"has_header"`
	Delimiter     string `json:"delimiter"`
	Sheet         string `json:"sheet"`
	RecordElement string `json:"record_element"`

	// DataSource reads the records from another SQL database instead of a
	// file (#47). The source is one an owner registered: the request names
	// it, never a host of its own.
	DataSource *ExternalSourceBody `json:"data_source,omitempty"`

	// Only used by the import itself, not by the preview.
	Options data.ImportOptions `json:"options"`
}

// ExternalSourceBody says what to read from a registered data source.
type ExternalSourceBody struct {
	ID    string `json:"id"`
	Table string `json:"table"`
	Query string `json:"query"`

	// Password is used for this request only: it is never stored and never
	// logged. Left out, the source's PasswordEnv is used.
	Password string `json:"password"`

	// Timeout in seconds for the read, clamped by the reader.
	TimeoutSeconds int `json:"timeout_seconds"`
}

// errSourceQueryOwnerOnly refuses a statement of the caller's own against a
// data source to anyone but an owner.
var errSourceQueryOwnerOnly = errors.New("only an owner can read a data source with a statement of their own; import a whole table instead")

// importSource reads what an import is to bring in: the file in the body, or
// the registered data source it names (#47).
func importSource(r *http.Request, body ImportBody) (*dataio.Table, error) {
	if body.DataSource != nil && strings.TrimSpace(body.DataSource.ID) != "" {
		return readExternalSource(r, body)
	}
	return parseSource(body)
}

// writeImportSourceError maps the reading failures of both kinds of source.
func writeImportSourceError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, schema.ErrDataSourceNotFound):
		telemetry.WriteProblem(w, r, http.StatusNotFound, "Data Source Not Found", err.Error())
	case errors.Is(err, errSourceQueryOwnerOnly):
		telemetry.WriteProblem(w, r, http.StatusForbidden, "Owner Only", err.Error())
	case errors.Is(err, extsource.ErrUnsafeStatement):
		telemetry.WriteProblem(w, r, http.StatusUnprocessableEntity, "Unsafe Statement", err.Error())
	case errors.Is(err, extsource.ErrUnsupportedEngine):
		telemetry.WriteProblem(w, r, http.StatusUnprocessableEntity, "Unsupported Engine", err.Error())
	case errors.Is(err, extsource.ErrConnection):
		telemetry.WriteProblem(w, r, http.StatusBadGateway, "Data Source Unreachable", err.Error())
	default:
		writeDataError(w, r, http.StatusUnprocessableEntity, "Invalid Source File", err)
	}
}

// readExternalSource reads the records out of a registered data source.
//
// The request names a source the owner registered, never a host of its own,
// so an import cannot be pointed at an arbitrary machine. The connection is
// opened for this read and closed again.
func readExternalSource(r *http.Request, body ImportBody) (*dataio.Table, error) {
	ref := body.DataSource
	// The source reads with the credentials its owner stored. Importing one
	// of its tables is what the bulk import capability grants; running a
	// statement of one's own with those credentials is the owner's call.
	if strings.TrimSpace(ref.Query) != "" && currentSession(r).Role != auth.RoleOwner {
		return nil, errSourceQueryOwnerOnly
	}
	source, err := schemaService(r).GetDataSource(r.Context(), strings.TrimSpace(ref.ID))
	if err != nil {
		return nil, err
	}

	password := source.Password(ref.Password)
	opts := extsource.ReadOptions{
		Table:   ref.Table,
		Query:   ref.Query,
		Limits:  dataio.DefaultLimits(),
		Timeout: time.Duration(ref.TimeoutSeconds) * time.Second,
	}
	return extsource.Read(r.Context(), source.Connection(), password, opts)
}

// parseSource decodes and reads the file an import body carries.
func parseSource(body ImportBody) (*dataio.Table, error) {
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(body.Content))
	if err != nil {
		// A client that left the padding off still gets read.
		raw, err = base64.RawStdEncoding.DecodeString(strings.TrimSpace(body.Content))
		if err != nil {
			return nil, fmt.Errorf("%w: the file could not be decoded: %v", dataio.ErrInvalidSource, err)
		}
	}

	format := dataio.Format(strings.ToLower(strings.TrimSpace(body.Format)))
	if format == "" {
		format = dataio.FormatFromName(body.FileName)
	}

	return dataio.Parse(raw, dataio.Options{
		Format:        format,
		HasHeader:     body.HasHeader,
		Delimiter:     body.Delimiter,
		Sheet:         body.Sheet,
		RecordElement: body.RecordElement,
	})
}

// PreviewImport reads a file and reports what is in it, without writing
// anything (#38).
//
//	POST /api/v1/data/{table}/import/preview
//
// It answers the columns the file has, the sheets a workbook holds, and the
// first rows, so the import dialog can show what is about to be brought in
// and match the columns to the fields.
func (h *DataHandler) PreviewImport(w http.ResponseWriter, r *http.Request) {
	table := requestTable(r)
	// Previewing writes nothing, but it reads a file into a table the caller
	// must be allowed to write to, so it asks for write access.
	if _, ok := h.authorize(w, r, table, true); !ok {
		return
	}

	var body ImportBody
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		telemetry.WriteProblem(w, r, http.StatusBadRequest, "Invalid JSON", "Request body contains invalid JSON format")
		return
	}

	source, err := importSource(r, body)
	if err != nil {
		writeImportSourceError(w, r, err)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"columns":   source.Columns,
		"sheets":    source.Sheets,
		"rows":      source.Sample(20),
		"row_count": len(source.Rows),
		"truncated": source.Truncated,
	})
}

// ImportRows brings the records of a file into a table (#38).
//
//	POST /api/v1/data/{table}/import
//
// It is one transaction. As FileMaker imports, a value its field cannot hold
// or that breaks a rule checked as it is entered is left out of its record,
// and a record failing not empty or its validation by calculation is skipped;
// the answer counts and lists them (#231). With abort_on_error, any of them
// imports nothing. A row that cannot be stored for another reason takes the
// whole file with it, and the answer says which row it was.
func (h *DataHandler) ImportRows(w http.ResponseWriter, r *http.Request) {
	table := requestTable(r)
	svc, ok := h.authorize(w, r, table, true)
	if !ok {
		return
	}

	var body ImportBody
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		telemetry.WriteProblem(w, r, http.StatusBadRequest, "Invalid JSON", "Request body contains invalid JSON format")
		return
	}

	source, err := importSource(r, body)
	if err != nil {
		writeImportSourceError(w, r, err)
		return
	}

	report, err := svc.ImportRecords(r.Context(), table, source, body.Options)
	if err != nil {
		writeDataError(w, r, http.StatusUnprocessableEntity, "Import Failed", err)
		return
	}

	report.Rows = len(source.Rows)
	answer := map[string]interface{}{
		"rows":      report.Rows,
		"added":     report.Added,
		"updated":   report.Updated,
		"skipped":   report.Skipped,
		"fields":    report.Fields,
		"truncated": source.Truncated,

		"skipped_errors": report.SkippedErrors,
		"fields_skipped": report.FieldsSkipped,
		"problems":       report.Problems,
	}
	if body.Options.ReturnRecordIDs {
		ids := report.RecordIDs
		if ids == nil {
			ids = []string{}
		}
		answer["record_ids"] = ids
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(answer)
}

// ExportBody is what the export endpoint takes.
type ExportBody struct {
	Format string `json:"format"`

	// The sheet name of a workbook, and the stem of the suggested file name.
	Name string `json:"name"`

	data.ExportOptions
}

// ExportRows writes a found set out as CSV, tab-separated text or a workbook
// (#38).
//
//	POST /api/v1/data/{table}/export
//
// The body takes the same find requests a find does, so what is exported is
// what was found.
func (h *DataHandler) ExportRows(w http.ResponseWriter, r *http.Request) {
	table := requestTable(r)
	svc, ok := h.authorize(w, r, table, false)
	if !ok {
		return
	}

	var body ExportBody
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		telemetry.WriteProblem(w, r, http.StatusBadRequest, "Invalid JSON", "Request body contains invalid JSON format")
		return
	}

	format := dataio.Format(strings.ToLower(strings.TrimSpace(body.Format)))
	if format == "" {
		format = dataio.FormatCSV
	}
	if format == dataio.FormatXML {
		telemetry.WriteProblem(w, r, http.StatusUnprocessableEntity, "Format Not Supported",
			"records are exported as csv, tsv or xlsx; XML is read but not written")
		return
	}

	// The found set exported may be found by a related field, as by a find.
	if !h.authorizeFindRelations(w, r, svc, table, body.ExportOptions.Requests) {
		return
	}
	source, err := svc.ExportRecords(r.Context(), table, body.ExportOptions)
	if err != nil {
		writeDataError(w, r, http.StatusBadRequest, "Export Failed", err)
		return
	}

	name := strings.TrimSpace(body.Name)
	if name == "" {
		name = table
	}

	var out []byte
	switch format {
	case dataio.FormatXLSX:
		out, err = dataio.WriteXLSX(source, name)
	case dataio.FormatTSV:
		out, err = dataio.WriteDelimited(source, '\t', false)
	default:
		// With the byte order mark, so Excel opens it as UTF-8 and accented
		// names survive the round trip.
		out, err = dataio.WriteDelimited(source, ',', true)
	}
	if err != nil {
		telemetry.WriteInternalError(w, r, err)
		return
	}

	w.Header().Set("Content-Type", dataio.ContentType(format))
	w.Header().Set("Content-Disposition",
		fmt.Sprintf("attachment; filename=%q", name+dataio.Extension(format)))
	w.Header().Set("X-File4Base-Rows", fmt.Sprint(len(source.Rows)))
	_, _ = w.Write(out)
}

// SummarizeRows works out the figures of a report: what each summary field
// comes to over the found set, and over each group of it (#32).
//
//	POST /api/v1/data/{table}/summary
//
// The found set is given as find requests, exactly as `POST .../find` takes
// them, so a report totals the records the find returned. An empty `requests`
// summarizes every record of the table.
func (h *DataHandler) SummarizeRows(w http.ResponseWriter, r *http.Request) {
	table := requestTable(r)
	svc, ok := h.authorize(w, r, table, false)
	if !ok {
		return
	}

	var body data.SummaryRequest
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		telemetry.WriteProblem(w, r, http.StatusBadRequest, "Invalid JSON", "Request body contains invalid JSON format")
		return
	}

	if !h.authorizeFindRelations(w, r, svc, table, body.Requests) {
		return
	}

	result, err := svc.Summarize(r.Context(), table, body)
	if err != nil {
		writeDataError(w, r, http.StatusBadRequest, "Summary Error", err)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(result)
}

// ListRelatedRows returns the records of a related table that match the record
// in hand: what a portal shows, and what a related field on a layout reads its
// value from (#36).
//
//	GET /api/v1/data/{table}/{id}/related?relationship=<id>&occurrence=<id>
//
// `occurrence` names the side whose records are wanted. It may be left out
// unless the relationship joins a table to itself, where there is no other
// side to infer. `side` (`left` or `right`) names the end instead, which a
// relationship joining an occurrence to itself needs for its left end.
func (h *DataHandler) ListRelatedRows(w http.ResponseWriter, r *http.Request) {
	table := requestTable(r)
	svc, ok := h.authorizeFields(w, r, table, false, "", true)
	if !ok {
		return
	}
	h.listRelated(w, r, svc, data.LocalOrigin(table))
}

// listRelated answers the records related to the record {id} of from.
func (h *DataHandler) listRelated(w http.ResponseWriter, r *http.Request, svc *data.Service, from data.Origin) {
	relationship := r.URL.Query().Get("relationship")
	if strings.TrimSpace(relationship) == "" {
		telemetry.WriteProblem(w, r, http.StatusBadRequest, "Missing Relationship",
			"the relationship to follow must be given as ?relationship=<id>")
		return
	}
	occurrence := r.URL.Query().Get("occurrence")
	end, ok := requestRelationEnd(w, r, r.URL.Query().Get("side"))
	if !ok {
		return
	}

	// The caller needs access to the table the records come from as well.
	_, targetPolicy, _, ok := h.authorizeRelatedTarget(w, r, svc, from, relationship, occurrence, end, false, "")
	if !ok {
		return
	}

	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
	sorts := parseSortOrder(r.URL.Query()["sort"])
	for _, s := range sorts {
		if !refuseHidden(w, r, targetPolicy, s.Field) {
			return
		}
	}

	rows, more, err := svc.RelatedRowsPage(r.Context(), from, chi.URLParam(r, "id"), relationship, occurrence, data.QueryOptions{
		Limit:  limit,
		Offset: offset,
		Sort:   sorts,
		End:    end,
	})
	if err != nil {
		writeDataError(w, r, http.StatusBadRequest, "Related Records Error", err)
		return
	}
	targetPolicy.strip(rows...)

	// The body stays the bare array of records; whether more follow the
	// page is said in a header (X-More-Records) and is exact.
	w.Header().Set("X-More-Records", strconv.FormatBool(more))
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(rows)
}

// RelatedBatchBody asks for the records related to several records at once.
type RelatedBatchBody struct {
	Relationship string           `json:"relationship"`
	Occurrence   string           `json:"occurrence"`
	Side         string           `json:"side,omitempty"`
	RecordIDs    []string         `json:"record_ids"`
	Limit        int              `json:"limit"`
	Offset       int              `json:"offset"`
	Sort         []data.SortField `json:"sort,omitempty"`
}

// ListRelatedRowsBatch returns, for each record named, the records related
// to it: what a list of records each showing a related field or a portal
// reads, in one request and without a statement per record.
//
//	POST /api/v1/data/{table}/related
//
// The answer is {"records": {"<record id>": [related records]}}, every record
// asked for included. Each record gets what GET .../{id}/related gives it.
func (h *DataHandler) ListRelatedRowsBatch(w http.ResponseWriter, r *http.Request) {
	table := requestTable(r)
	svc, ok := h.authorizeFields(w, r, table, false, "", true)
	if !ok {
		return
	}
	h.listRelatedBatch(w, r, svc, data.LocalOrigin(table))
}

func (h *DataHandler) listRelatedBatch(w http.ResponseWriter, r *http.Request, svc *data.Service, from data.Origin) {
	var body RelatedBatchBody
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		telemetry.WriteProblem(w, r, http.StatusBadRequest, "Invalid JSON", "Request body contains invalid JSON format")
		return
	}
	if strings.TrimSpace(body.Relationship) == "" {
		telemetry.WriteProblem(w, r, http.StatusBadRequest, "Missing Relationship",
			"the relationship to follow must be given as \"relationship\"")
		return
	}
	if len(body.RecordIDs) > data.MaxRelatedBatch {
		telemetry.WriteProblem(w, r, http.StatusUnprocessableEntity, "Batch Too Large", data.ErrBatchTooLarge.Error())
		return
	}
	end, ok := requestRelationEnd(w, r, body.Side)
	if !ok {
		return
	}
	_, targetPolicy, _, ok := h.authorizeRelatedTarget(w, r, svc, from, body.Relationship, body.Occurrence, end, false, "")
	if !ok {
		return
	}
	for _, s := range body.Sort {
		if !refuseHidden(w, r, targetPolicy, s.Field) {
			return
		}
	}
	records, more, err := svc.RelatedRowsBatchPage(r.Context(), from, body.RecordIDs, body.Relationship, body.Occurrence,
		data.QueryOptions{Limit: body.Limit, Offset: body.Offset, Sort: body.Sort, End: end})
	if err != nil {
		writeDataError(w, r, http.StatusBadRequest, "Related Records Error", err)
		return
	}
	for _, list := range records {
		targetPolicy.strip(list...)
	}
	w.Header().Set("Content-Type", "application/json")
	// more says, for each record, whether its related records go on past its page.
	_ = json.NewEncoder(w).Encode(map[string]interface{}{"records": records, "more": more})
}

// RelatedPathBody asks for the first record related to each of several
// records across a chain of occurrences.
type RelatedPathBody struct {
	// Context is the occurrence the records are seen from: the layout's.
	Context string `json:"context"`
	// Path names the occurrences reached in turn, the last being the one
	// whose record is wanted.
	Path      []string `json:"path"`
	RecordIDs []string `json:"record_ids"`
}

// FirstRelatedAlong returns, for each record named, the first record of the
// last occurrence of a path related to it: what a field of an occurrence
// several relationships away from a layout's shows (#26).
//
//	POST /api/v1/data/{table}/related-first
//
// The answer is {"records": {"<record id>": record or null}}. Every table on
// the path must be readable; the record given is edited as any record of its
// table is.
func (h *DataHandler) FirstRelatedAlong(w http.ResponseWriter, r *http.Request) {
	table := requestTable(r)
	svc, ok := h.authorizeFields(w, r, table, false, "", true)
	if !ok {
		return
	}
	var body RelatedPathBody
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		telemetry.WriteProblem(w, r, http.StatusBadRequest, "Invalid JSON", "Request body contains invalid JSON format")
		return
	}
	if len(body.Path) == 0 {
		telemetry.WriteProblem(w, r, http.StatusBadRequest, "Missing Path",
			"the occurrences to follow must be given as \"path\"")
		return
	}
	if len(body.RecordIDs) > data.MaxRelatedBatch {
		telemetry.WriteProblem(w, r, http.StatusUnprocessableEntity, "Batch Too Large", data.ErrBatchTooLarge.Error())
		return
	}
	target, err := svc.PathTarget(r.Context(), table, body.Context, body.Path)
	if errors.Is(err, data.ErrNoAccess) {
		writeForbidden(w, r, "you do not have access to a table on the way: "+err.Error())
		return
	}
	if err != nil {
		writeDataError(w, r, http.StatusBadRequest, "Related Records Error", err)
		return
	}
	targetPolicy, _, ok := h.policyForSide(w, r, svc, target)
	if !ok {
		return
	}
	records, err := svc.FirstRelatedAlong(r.Context(), table, body.Context, body.Path, body.RecordIDs)
	if errors.Is(err, data.ErrNoAccess) {
		writeForbidden(w, r, "you do not have access to a table on the way: "+err.Error())
		return
	}
	if err != nil {
		writeDataError(w, r, http.StatusBadRequest, "Related Records Error", err)
		return
	}
	for _, rec := range records {
		if rec != nil {
			targetPolicy.strip(rec)
		}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]interface{}{"records": records})
}

// RelatedAlongBody asks for the records related to one record across a
// chain of occurrences.
type RelatedAlongBody struct {
	// Context is the occurrence the record is seen from: the layout's.
	Context string `json:"context"`
	// Path names the occurrences reached in turn, the last being the one
	// whose records are wanted.
	Path     []string `json:"path"`
	RecordID string   `json:"record_id"`
	// Sort orders the records listed, as ?sort= does (field or -field).
	Sort []string `json:"sort,omitempty"`
}

// RelatedAlong returns every record of the last occurrence of a path related
// to one record: what a portal of an occurrence several relationships away
// from its layout's lists (#26).
//
//	POST /api/v1/data/{table}/related-along
//
// The answer is {"records": [...], "more": bool}, at most
// data.MaxRecordsAlong records, more telling whether there were others.
// Every table on the path must be readable.
func (h *DataHandler) RelatedAlong(w http.ResponseWriter, r *http.Request) {
	table := requestTable(r)
	svc, ok := h.authorizeFields(w, r, table, false, "", true)
	if !ok {
		return
	}
	var body RelatedAlongBody
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		telemetry.WriteProblem(w, r, http.StatusBadRequest, "Invalid JSON", "Request body contains invalid JSON format")
		return
	}
	if len(body.Path) == 0 || body.RecordID == "" {
		telemetry.WriteProblem(w, r, http.StatusBadRequest, "Missing Path",
			"the occurrences to follow must be given as \"path\" and the record as \"record_id\"")
		return
	}
	target, err := svc.PathTarget(r.Context(), table, body.Context, body.Path)
	if errors.Is(err, data.ErrNoAccess) {
		writeForbidden(w, r, "you do not have access to a table on the way: "+err.Error())
		return
	}
	if err != nil {
		writeDataError(w, r, http.StatusBadRequest, "Related Records Error", err)
		return
	}
	targetPolicy, _, ok := h.policyForSide(w, r, svc, target)
	if !ok {
		return
	}
	sorts := parseSortOrder(body.Sort)
	for _, s := range sorts {
		if !refuseHidden(w, r, targetPolicy, s.Field) {
			return
		}
	}
	records, more, err := svc.RelatedAlong(r.Context(), table, body.Context, body.Path, body.RecordID, sorts)
	if errors.Is(err, data.ErrNoAccess) {
		writeForbidden(w, r, "you do not have access to a table on the way: "+err.Error())
		return
	}
	if err != nil {
		writeDataError(w, r, http.StatusBadRequest, "Related Records Error", err)
		return
	}
	targetPolicy.strip(records...)
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]interface{}{"records": records, "more": more})
}

// CreateRelatedRow creates a record in a related table and fills its match
// field, which is what typing into the last row of a portal does.
//
//	POST /api/v1/data/{table}/{id}/related?relationship=<id>&occurrence=<id>[&side=left|right]
//
// It is refused with 403 unless the relationship allows creation on the side
// created in. A related
// table of another solution is written there, as the account the session
// group holds in it, which needs its create privilege (#107).
func (h *DataHandler) CreateRelatedRow(w http.ResponseWriter, r *http.Request) {
	table := requestTable(r)
	svc, ok := h.authorizeFields(w, r, table, false, "", true)
	if !ok {
		return
	}
	h.createRelated(w, r, svc, data.LocalOrigin(table))
}

// createRelated creates a record related to the record {id} of from.
func (h *DataHandler) createRelated(w http.ResponseWriter, r *http.Request, svc *data.Service, from data.Origin) {
	relationship := r.URL.Query().Get("relationship")
	if strings.TrimSpace(relationship) == "" {
		telemetry.WriteProblem(w, r, http.StatusBadRequest, "Missing Relationship",
			"the relationship to follow must be given as ?relationship=<id>")
		return
	}
	occurrence := r.URL.Query().Get("occurrence")
	end, ok := requestRelationEnd(w, r, r.URL.Query().Get("side"))
	if !ok {
		return
	}

	// The record is created in the related table, so that is where the
	// create privilege has to hold.
	target, targetPolicy, peerSvc, ok := h.authorizeRelatedTarget(w, r, svc, from, relationship, occurrence, end, true, data.ActionCreate)
	if !ok {
		return
	}

	record, err := decodeRecord(r)
	if err != nil {
		telemetry.WriteProblem(w, r, http.StatusBadRequest, "Invalid JSON", "Request body contains invalid JSON format")
		return
	}
	if !refuseWrittenSide(w, r, peerSvc, target, targetPolicy, record) {
		return
	}

	inserted, err := svc.CreateRelatedRowToward(r.Context(), from, chi.URLParam(r, "id"), relationship, occurrence, end, record)
	if err != nil {
		writeDataError(w, r, http.StatusBadRequest, "Related Insert Error", err)
		return
	}
	targetPolicy.strip(inserted)

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(inserted)
}

// authorizeFindRelations enforces the caller's access on every table and field
// a find reaches through relationships or occurrence paths (#46, #233): a
// criterion on a related field reads the related table and field, so an account
// without access to either cannot search it sideways.
func (h *DataHandler) authorizeFindRelations(
	w http.ResponseWriter, r *http.Request, svc *data.Service, table string, requests []data.FindRequest,
) bool {
	if refuseRelatedCriteria(w, r, requests) {
		return false
	}
	seenRel := map[string]fieldPolicy{}
	seenRelPeer := map[string]*data.Service{}
	seenRelSide := map[string]data.RelationSide{}
	seenPath := map[string]fieldPolicy{}
	seenPathPeer := map[string]*data.Service{}
	seenPathSide := map[string]data.RelationSide{}

	for _, req := range requests {
		for _, crit := range req.Criteria {
			if strings.TrimSpace(crit.RelationshipID) == "" && len(crit.OccurrencePath) > 0 {
				pathKey := strings.TrimSpace(crit.Occurrence) + "\x00" + strings.Join(crit.OccurrencePath, "\x00")
				targetPolicy, done := seenPath[pathKey]
				peerSvc := seenPathPeer[pathKey]
				target := seenPathSide[pathKey]
				if !done {
					var err error
					target, err = svc.PathTarget(r.Context(), table, crit.Occurrence, crit.OccurrencePath)
					if errors.Is(err, data.ErrNoAccess) {
						writeForbidden(w, r, "you do not have access to a table on the way: "+err.Error())
						return false
					}
					if err != nil {
						writeDataError(w, r, http.StatusBadRequest, "Find Query Error", err)
						return false
					}
					var ok bool
					targetPolicy, peerSvc, ok = h.policyForSide(w, r, svc, target)
					if !ok {
						return false
					}
					seenPath[pathKey] = targetPolicy
					seenPathPeer[pathKey] = peerSvc
					seenPathSide[pathKey] = target
				}
				fieldName := resolveTargetFieldName(r, peerSvc, target, crit.FieldName)
				if !refuseHidden(w, r, targetPolicy, fieldName) {
					return false
				}
				continue
			}
			relationship := strings.TrimSpace(crit.RelationshipID)
			if relationship == "" {
				continue
			}
			end, ok := requestRelationEnd(w, r, crit.Side)
			if !ok {
				return false
			}
			key := relationship + "\x00" + strings.TrimSpace(crit.Occurrence) + "\x00" + string(end)
			targetPolicy, done := seenRel[key]
			peerSvc := seenRelPeer[key]
			target := seenRelSide[key]
			if !done {
				target, targetPolicy, peerSvc, ok = h.authorizeRelatedTarget(w, r, svc, data.LocalOrigin(table), relationship, strings.TrimSpace(crit.Occurrence), end, false, "")
				if !ok {
					return false
				}
				seenRel[key] = targetPolicy
				seenRelPeer[key] = peerSvc
				seenRelSide[key] = target
			}
			fieldName := resolveTargetFieldName(r, peerSvc, target, crit.FieldName)
			if !refuseHidden(w, r, targetPolicy, fieldName) {
				return false
			}
		}
	}
	return true
}

// requestRelationEnd reads the end of a relationship a request names, and
// answers 400 itself when it is neither left nor right.
func requestRelationEnd(w http.ResponseWriter, r *http.Request, text string) (data.RelationEnd, bool) {
	end, err := data.ParseRelationEnd(text)
	if err != nil {
		telemetry.WriteProblem(w, r, http.StatusBadRequest, "Invalid Side", err.Error())
		return "", false
	}
	return end, true
}

func (h *DataHandler) authorizeRelatedTarget(
	w http.ResponseWriter, r *http.Request, svc *data.Service,
	from data.Origin, relationship, occurrence string, end data.RelationEnd, write bool, action string,
) (data.RelationSide, fieldPolicy, *data.Service, bool) {
	rel, err := svc.Relationship(r.Context(), relationship)
	if err != nil {
		writeDataError(w, r, http.StatusBadRequest, "Related Records Error", err)
		return data.RelationSide{}, nil, nil, false
	}
	_, target, err := rel.SidesToward(from, occurrence, end)
	if err != nil {
		writeDataError(w, r, http.StatusBadRequest, "Related Records Error", err)
		return data.RelationSide{}, nil, nil, false
	}
	if target.External == nil {
		if _, ok := h.authorizeFields(w, r, target.TableName, write, action, true); !ok {
			return data.RelationSide{}, nil, nil, false
		}
	}
	policy, peerSvc, ok := h.policyForSide(w, r, svc, target)
	if !ok {
		return data.RelationSide{}, nil, nil, false
	}
	return target, policy, peerSvc, true
}

func (h *DataHandler) policyForSide(
	w http.ResponseWriter, r *http.Request, svc *data.Service, side data.RelationSide,
) (fieldPolicy, *data.Service, bool) {
	if side.External == nil {
		policy, ok := policyFor(w, r, side.TableName)
		return policy, svc, ok
	}
	peerSvc, err := svc.Open(r.Context(), *side.External)
	if err != nil {
		if errors.Is(err, data.ErrNoAccess) {
			writeForbidden(w, r, err.Error())
			return nil, nil, false
		}
		writeDataError(w, r, http.StatusBadRequest, "Related Records Error", err)
		return nil, nil, false
	}
	end, err := peersOf(r).end(r.Context(), side.External.Database)
	if err != nil {
		writeDataError(w, r, http.StatusInternalServerError, "Internal Server Error", side.External.Wrap(err))
		return nil, nil, false
	}
	policy, err := fieldPolicyOf(r.Context(), end.driver, end.session, side.TableName)
	if err != nil {
		telemetry.WriteInternalError(w, r, err)
		return nil, nil, false
	}
	return policy, peerSvc, true
}

func resolveTargetFieldName(r *http.Request, peerSvc *data.Service, target data.RelationSide, name string) string {
	if target.External != nil && peerSvc != nil && strings.HasPrefix(strings.TrimSpace(name), "#") {
		if resolved, err := peerSvc.ResolveFieldMarker(r.Context(), target.TableName, name); err == nil {
			return resolved
		}
	}
	return name
}

func refuseWrittenSide(
	w http.ResponseWriter, r *http.Request, peerSvc *data.Service,
	target data.RelationSide, p fieldPolicy, record map[string]interface{},
) bool {
	if len(p) == 0 {
		return true
	}
	for name := range record {
		resolved := resolveTargetFieldName(r, peerSvc, target, name)
		if p.blocksWrite(resolved) {
			writeForbidden(w, r, "you do not have permission to modify the field "+name)
			return false
		}
	}
	return true
}

// decodeRecord decodes a record body keeping every JSON number exactly as
// written: numbers are passed to the database as their decimal text, never
// through float64, so NUMBER fields do not lose precision (issue #18).
func decodeRecord(r *http.Request) (map[string]interface{}, error) {
	dec := json.NewDecoder(r.Body)
	dec.UseNumber()
	var record map[string]interface{}
	if err := dec.Decode(&record); err != nil {
		return nil, err
	}
	for k, v := range record {
		if n, ok := v.(json.Number); ok {
			record[k] = n.String()
		}
	}
	return record, nil
}
