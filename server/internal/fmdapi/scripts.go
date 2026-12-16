package fmdapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/file4base/file4base-app/server/internal/auth"
	"github.com/file4base/file4base-app/server/internal/data"
	"github.com/file4base/file4base-app/server/internal/repetition"
	"github.com/file4base/file4base-app/server/internal/schema"
)

const maxScriptCallDepth = 32

func (h *Handler) snapshotSessionVars(tokenHash string) map[string]string {
	if h == nil || tokenHash == "" || h.vars == nil {
		return nil
	}
	h.varsMu.RLock()
	defer h.varsMu.RUnlock()
	src := h.vars[tokenHash]
	if len(src) == 0 {
		return nil
	}
	out := make(map[string]string, len(src))
	for k, v := range src {
		out[k] = v
	}
	return out
}

func (h *Handler) setSessionVar(tokenHash, name, val string) {
	if h == nil || tokenHash == "" {
		return
	}
	key := strings.ToLower(strings.TrimSpace(name))
	if key == "" {
		return
	}
	h.varsMu.Lock()
	if h.vars == nil {
		h.vars = make(map[string]map[string]string)
	}
	m := h.vars[tokenHash]
	if m == nil {
		m = make(map[string]string)
		h.vars[tokenHash] = m
	}
	if val == "" {
		delete(m, key)
	} else {
		m[key] = val
	}
	h.varsMu.Unlock()
}

type resolvedScript struct {
	script   *schema.ScriptMetadata
	isFolder bool
}

type scriptInvocation struct {
	present  bool
	paramKey string
	name     string
	param    string
	resolved *resolvedScript
}

type scriptOutcome struct {
	ran    bool
	result string
	code   int
}

type scriptHooks struct {
	prerequest scriptInvocation
	presort    scriptInvocation
	post       scriptInvocation
}

func readScriptInvocation(source Value, key, paramKey string) scriptInvocation {
	v, ok := source.Get(key)
	if !ok || v.Text == "" {
		return scriptInvocation{}
	}
	param := ""
	if pv, hasP := source.Get(paramKey); hasP {
		param = pv.Text
	}
	return scriptInvocation{
		present:  true,
		paramKey: key,
		name:     v.Text,
		param:    param,
	}
}

func resolveScriptRef(
	ctx context.Context,
	svc *schema.Service,
	sess auth.Session,
	paramName, rawName string,
	allScripts []schema.ScriptMetadata,
	menu []*schema.CatalogNode,
) (*resolvedScript, *Error) {
	for i := range allScripts {
		if strings.EqualFold(allScripts[i].Name, rawName) {
			if !sess.IsAdmin() {
				acc, err := svc.ScriptAccess(ctx, sess.UserID, allScripts[i].ID)
				if err != nil {
					return nil, engineError("-1")
				}
				if acc == "none" {
					return nil, &Error{Status: http.StatusInternalServerError, Code: "104", Message: paramName + ":'" + rawName + "' is missing"}
				}
			}
			full, err := svc.GetScript(ctx, allScripts[i].ID)
			if err != nil {
				return nil, engineError("-1")
			}
			return &resolvedScript{script: full}, nil
		}
	}
	if menuHasFolder(menu, rawName) {
		return &resolvedScript{isFolder: true}, nil
	}
	return nil, &Error{Status: http.StatusInternalServerError, Code: "104", Message: paramName + ":'" + rawName + "' is missing"}
}

func menuHasFolder(nodes []*schema.CatalogNode, target string) bool {
	for _, n := range nodes {
		if n.Kind == schema.MenuFolder {
			if strings.EqualFold(n.Name, target) {
				return true
			}
			if menuHasFolder(n.Items, target) {
				return true
			}
		}
	}
	return false
}

func (inv *scriptInvocation) resolve(
	ctx context.Context,
	svc *schema.Service,
	sess auth.Session,
	allScripts []schema.ScriptMetadata,
	menu []*schema.CatalogNode,
) *Error {
	if !inv.present || inv.resolved != nil {
		return nil
	}
	res, err := resolveScriptRef(ctx, svc, sess, inv.paramKey, inv.name, allScripts, menu)
	if err != nil {
		return err
	}
	inv.resolved = res
	return nil
}

func parseScriptHooks(source Value) scriptHooks {
	return scriptHooks{
		prerequest: readScriptInvocation(source, "script.prerequest", "script.prerequest.param"),
		presort:    readScriptInvocation(source, "script.presort", "script.presort.param"),
		post:       readScriptInvocation(source, "script", "script.param"),
	}
}

func (sh *scriptHooks) hasAny() bool {
	return sh.prerequest.present || sh.presort.present || sh.post.present
}

func (sh *scriptHooks) resolveAll(ctx context.Context, svc *schema.Service, sess auth.Session) *Error {
	if !sh.hasAny() {
		return nil
	}
	allScripts, err := svc.ListScripts(ctx)
	if err != nil {
		return engineError("-1")
	}
	menu, err := svc.Menu(ctx, schema.CatalogScripts)
	if err != nil {
		return engineError("-1")
	}
	for _, inv := range []*scriptInvocation{&sh.prerequest, &sh.presort, &sh.post} {
		if inv.present {
			if apiErr := inv.resolve(ctx, svc, sess, allScripts, menu); apiErr != nil {
				return apiErr
			}
		}
	}
	return nil
}

func appendScriptOutcome(fields Object, resultKey, errorKey string, out scriptOutcome) Object {
	if !out.ran {
		return fields
	}
	if out.result != "" {
		fields = append(fields, Field{resultKey, out.result})
	}
	fields = append(fields, Field{errorKey, strconv.Itoa(out.code)})
	return fields
}

func prependScriptOutcomes(pre, presort, post scriptOutcome, tail Object) Object {
	var out Object
	out = appendScriptOutcome(out, "scriptResult.prerequest", "scriptError.prerequest", pre)
	out = appendScriptOutcome(out, "scriptResult.presort", "scriptError.presort", presort)
	out = appendScriptOutcome(out, "scriptResult", "scriptError", post)
	out = append(out, tail...)
	return out
}

func (h *Handler) executeScript(w http.ResponseWriter, req *request) {
	rc, apiErr := h.prepareRecordCtx(req, endpointSpecs[epScript])
	if apiErr != nil {
		writeError(w, apiErr)
		return
	}
	ctx := req.Context()
	rawScript := req.params["script"]
	if strings.TrimSpace(rawScript) == "" {
		writeError(w, &Error{Status: http.StatusInternalServerError, Code: "104", Message: "script:'" + rawScript + "' is missing"})
		return
	}

	allScripts, err := rc.svc.ListScripts(ctx)
	if err != nil {
		writeError(w, engineError("-1"))
		return
	}
	menu, err := rc.svc.Menu(ctx, schema.CatalogScripts)
	if err != nil {
		writeError(w, engineError("-1"))
		return
	}
	resolved, apiErr := resolveScriptRef(ctx, rc.svc, rc.sess, "script", rawScript, allScripts, menu)
	if apiErr != nil {
		writeError(w, apiErr)
		return
	}

	param := ""
	if pv, ok := rc.query.Get("script.param"); ok {
		param = pv.Text
	}
	inv := scriptInvocation{
		present:  true,
		paramKey: "script",
		name:     rawScript,
		param:    param,
		resolved: resolved,
	}

	ds, derr := rc.loadDataset(ctx, rc.reqLayout.Table)
	if derr != nil {
		writeError(w, engineError("-1"))
		return
	}
	runner := newScriptRunner(rc, rc.reqLayout, ds, ds.rows, 0, allScripts, menu)
	outcome, runErr := runner.runInvocation(ctx, inv)
	if runErr != nil {
		writeError(w, runErr)
		return
	}

	resp := prependScriptOutcomes(scriptOutcome{}, scriptOutcome{}, outcome, nil)
	writeOK(w, resp, true)
}

type scriptRunner struct {
	rc            *recordCtx
	layout        *schema.ResolvedLayout
	ds            *tableDataset
	foundSet      []map[string]interface{}
	currentIdx    int
	findMode      bool
	findCriteria  []map[string]string
	errorCapture  bool
	lastError     int
	localVars     map[string]string
	param         string
	exited        bool
	result        string
	depth         int
	allScripts    []schema.ScriptMetadata
	scriptMenu    []*schema.CatalogNode
	privSetName   string
	privSetLoaded bool
}

func newScriptRunner(
	rc *recordCtx,
	layout *schema.ResolvedLayout,
	ds *tableDataset,
	foundSet []map[string]interface{},
	currentIdx int,
	allScripts []schema.ScriptMetadata,
	menu []*schema.CatalogNode,
) *scriptRunner {
	if currentIdx < 0 || currentIdx >= len(foundSet) {
		currentIdx = 0
	}
	return &scriptRunner{
		rc:         rc,
		layout:     layout,
		ds:         ds,
		foundSet:   slices.Clone(foundSet),
		currentIdx: currentIdx,
		localVars:  map[string]string{},
		allScripts: allScripts,
		scriptMenu: menu,
	}
}

func (r *scriptRunner) ensureScriptCatalog(ctx context.Context) error {
	if r.allScripts != nil && r.scriptMenu != nil {
		return nil
	}
	var err error
	if r.allScripts == nil {
		r.allScripts, err = r.rc.svc.ListScripts(ctx)
		if err != nil {
			return err
		}
	}
	if r.scriptMenu == nil {
		r.scriptMenu, err = r.rc.svc.Menu(ctx, schema.CatalogScripts)
		if err != nil {
			return err
		}
	}
	return nil
}

func (r *scriptRunner) runInvocation(ctx context.Context, inv scriptInvocation) (scriptOutcome, *Error) {
	if !inv.present {
		return scriptOutcome{}, nil
	}
	if err := r.ensureScriptCatalog(ctx); err != nil {
		return scriptOutcome{}, engineError("-1")
	}
	if err := inv.resolve(ctx, r.rc.svc, r.rc.sess, r.allScripts, r.scriptMenu); err != nil {
		return scriptOutcome{}, err
	}
	if inv.resolved.isFolder {
		return scriptOutcome{ran: true, code: 104}, nil
	}
	r.param = inv.param
	r.lastError = 0
	r.exited = false
	r.result = ""
	r.localVars = map[string]string{}
	r.findMode = false
	r.findCriteria = nil

	if err := r.executeSteps(ctx, inv.resolved.script.Steps); err != nil {
		return scriptOutcome{}, err
	}
	return scriptOutcome{
		ran:    true,
		result: r.result,
		code:   r.lastError,
	}, nil
}

func (r *scriptRunner) executeSteps(ctx context.Context, steps []schema.ScriptStepMetadata) *Error {
	for _, st := range steps {
		if !st.IsEnabled {
			continue
		}
		if err := r.executeStep(ctx, st); err != nil {
			return err
		}
		if r.exited {
			return nil
		}
	}
	return nil
}

func (r *scriptRunner) executeStep(ctx context.Context, st schema.ScriptStepMetadata) *Error {
	params := decodeParamsMap(st.Params)
	switch st.StepType {
	case "Comment", "# (comment)":
		// Comments do not alter LastError.
		return nil
	case "Set Error Capture":
		r.errorCapture = paramBool(params, "state")
		r.lastError = 0
		return nil
	case "Go to Layout":
		return r.stepGoToLayout(ctx, params)
	case "Enter Find Mode":
		r.findMode = true
		r.findCriteria = []map[string]string{{}}
		r.lastError = 0
		return nil
	case "New Record/Request":
		if r.findMode {
			r.findCriteria = append(r.findCriteria, map[string]string{})
			r.lastError = 0
			return nil
		}
		r.lastError = 3
		return nil
	case "Set Field":
		return r.stepSetField(ctx, params)
	case "Perform Find":
		return r.stepPerformFind(ctx, params)
	case "Show All Records":
		ds, err := r.rc.loadDataset(ctx, r.layout.Table)
		if err != nil {
			return engineError("-1")
		}
		r.ds = ds
		r.foundSet = slices.Clone(ds.rows)
		r.currentIdx = 0
		r.lastError = 0
		return nil
	case "Go to Record/Request/Page":
		return r.stepGoToRecord(ctx, params)
	case "Omit Record":
		if len(r.foundSet) == 0 || r.currentIdx < 0 || r.currentIdx >= len(r.foundSet) {
			r.lastError = 101
			return nil
		}
		r.foundSet = append(r.foundSet[:r.currentIdx], r.foundSet[r.currentIdx+1:]...)
		if r.currentIdx >= len(r.foundSet) && len(r.foundSet) > 0 {
			r.currentIdx = len(r.foundSet) - 1
		}
		r.lastError = 0
		return nil
	case "Sort Records":
		return r.stepSortRecords(ctx, params)
	case "Commit Records/Requests":
		r.lastError = 0
		return nil
	case "Set Variable":
		name := paramString(params, "name")
		expr := paramString(params, "value")
		if expr == "" {
			expr = paramString(params, "expression")
		}
		val, evalErr := r.evalFormula(ctx, expr)
		if evalErr != nil {
			r.lastError = 1200
			return nil
		}
		rep := r.evalRepetition(ctx, params)
		r.writeVariable(name, rep, val)
		r.lastError = 0
		return nil
	case "Exit Script":
		expr := paramString(params, "result")
		if expr == "" {
			expr = paramString(params, "expression")
		}
		if strings.TrimSpace(expr) != "" {
			val, evalErr := r.evalFormula(ctx, expr)
			if evalErr != nil {
				r.lastError = 1200
				return nil
			}
			r.result = val
		}
		r.exited = true
		return nil
	case "Halt Script":
		r.exited = true
		r.lastError = 0
		return nil
	case "Perform Script":
		return r.stepPerformScript(ctx, params)
	default:
		r.lastError = 3
		return nil
	}
}

func (r *scriptRunner) stepGoToLayout(ctx context.Context, params map[string]interface{}) *Error {
	targetName := paramString(params, "layout_name")
	dest := paramString(params, "layout_destination")
	if targetName == "" || dest == "by_name" {
		if calcExpr := paramString(params, "layout_calculation"); calcExpr != "" {
			val, err := r.evalFormula(ctx, calcExpr)
			if err != nil {
				r.lastError = 105
				return nil
			}
			targetName = val
		}
	}
	if targetName == "" {
		r.lastError = 105
		return nil
	}
	targetLayout, lerr := resolveAccessibleLayout(ctx, r.rc.svc, r.rc.sess, targetName)
	if lerr != nil {
		r.lastError = 105
		return nil
	}
	if !strings.EqualFold(targetLayout.Table, r.layout.Table) {
		ds, derr := r.rc.loadDataset(ctx, targetLayout.Table)
		if derr != nil {
			return engineError("-1")
		}
		r.ds = ds
		r.foundSet = slices.Clone(ds.rows)
		r.currentIdx = 0
	}
	r.layout = targetLayout
	r.lastError = 0
	return nil
}

func (r *scriptRunner) stepSetField(ctx context.Context, params map[string]interface{}) *Error {
	fieldLabel := paramString(params, "field_label")
	if fieldLabel == "" {
		fieldLabel = paramString(params, "field")
	}
	fieldTable := paramString(params, "field_table")
	expr := paramString(params, "value")
	if expr == "" {
		expr = paramString(params, "expression")
	}
	rep := r.evalRepetition(ctx, params)

	valStr := ""
	if strings.TrimSpace(expr) != "" {
		v, err := r.evalFormula(ctx, expr)
		if err != nil {
			r.lastError = 1200
			return nil
		}
		valStr = v
	}

	if r.findMode {
		if len(r.findCriteria) == 0 {
			r.findCriteria = []map[string]string{{}}
		}
		key := fieldLabel
		if fieldTable != "" && !strings.EqualFold(fieldTable, r.layout.Occurrence) {
			key = fieldTable + "::" + fieldLabel
		}
		if rep > 1 {
			key += "(" + strconv.Itoa(rep) + ")"
		}
		r.findCriteria[len(r.findCriteria)-1][key] = valStr
		r.lastError = 0
		return nil
	}

	if err := r.rc.ensureCatalog(ctx); err != nil {
		return engineError("-1")
	}
	tblName := r.layout.Table
	if fieldTable != "" {
		if resolved := r.rc.tableOfOccurrence(ctx, fieldTable); resolved != "" {
			tblName = resolved
		} else if tm := r.rc.tableMeta[strings.ToLower(fieldTable)]; tm != nil {
			tblName = tm.Name
		}
	}
	tm := r.rc.tableMeta[strings.ToLower(tblName)]
	if tm == nil {
		r.lastError = 102
		return nil
	}
	col, ok := findColumn(tm, fieldLabel)
	if !ok {
		r.lastError = 102
		return nil
	}

	if col.Options().Global {
		if err := r.rc.handler.setSessionGlobalValue(r.rc.tokenHash, tm.Name, col, max(rep, 1), Value{Kind: KindString, Text: valStr}); err != nil {
			code, _ := strconv.Atoi(err.Code)
			if code == 0 {
				code = 500
			}
			r.lastError = code
			return nil
		}
		delete(r.rc.allRowsCache, strings.ToLower(tm.Name))
		if strings.EqualFold(tm.Name, r.layout.Table) {
			r.rc.overlaySessionGlobals(tm.Name, r.foundSet)
			if r.ds != nil {
				r.rc.overlaySessionGlobals(tm.Name, r.ds.rows)
			}
		}
		r.lastError = 0
		return nil
	}

	if len(r.foundSet) == 0 || r.currentIdx < 0 || r.currentIdx >= len(r.foundSet) {
		r.lastError = 101
		return nil
	}
	dbVal, srcText, hasSrc, ignore, valErr := parseWriteFieldValue(col, Value{Kind: KindString, Text: valStr}, r.rc.dateFmt)
	if valErr != nil {
		code, _ := strconv.Atoi(valErr.Code)
		if code == 0 {
			code = 500
		}
		r.lastError = code
		return nil
	}
	if ignore {
		r.lastError = 0
		return nil
	}
	row := r.foundSet[r.currentIdx]
	rowID := fmt.Sprint(row["id"])
	repKey := repetition.Key(col.Name, max(rep, 1))
	updates := map[string]interface{}{repKey: dbVal}
	if _, uerr := r.rc.writeDataService(ctx).UpdateRow(ctx, tm.Name, rowID, updates); uerr != nil {
		mapped := mapWriteError(uerr, false)
		code, _ := strconv.Atoi(mapped.Code)
		if code == 0 {
			code = 200
		}
		r.lastError = code
		return nil
	}
	row[repKey] = dbVal
	if hasSrc && srcText != "" {
		_ = srcText
	}
	delete(r.rc.allRowsCache, strings.ToLower(tm.Name))
	r.lastError = 0
	return nil
}

func (r *scriptRunner) stepPerformFind(ctx context.Context, params map[string]interface{}) *Error {
	r.findMode = false
	requests := r.findCriteria
	r.findCriteria = nil
	if len(requests) == 0 {
		if stored, ok := params["find_requests"]; ok {
			requests = storedFindMaps(stored)
		}
	}
	if len(requests) == 0 {
		r.lastError = 400
		return nil
	}

	compiled, err := r.rc.compileFindMaps(ctx, r.layout, requests)
	if err != nil {
		code, _ := strconv.Atoi(err.Code)
		if code == 0 {
			code = 400
		}
		r.lastError = code
		return nil
	}

	ds, ldErr := r.rc.loadDataset(ctx, r.layout.Table)
	if ldErr != nil {
		return engineError("-1")
	}
	matched, ferr := r.rc.executeFindRequests(ctx, ds, compiled)
	if ferr != nil {
		code, _ := strconv.Atoi(ferr.Code)
		if code == 0 {
			code = 400
		}
		r.lastError = code
		return nil
	}

	r.ds = ds
	r.foundSet = matched
	r.currentIdx = 0
	if len(matched) == 0 {
		r.lastError = 401
		return nil
	}
	r.lastError = 0
	return nil
}

func (r *scriptRunner) stepGoToRecord(ctx context.Context, params map[string]interface{}) *Error {
	if len(r.foundSet) == 0 {
		r.lastError = 101
		return nil
	}
	target := strings.ToLower(paramString(params, "target"))
	if target == "" {
		target = strings.ToLower(paramString(params, "option"))
	}
	switch target {
	case "first":
		r.currentIdx = 0
		r.lastError = 0
	case "last":
		r.currentIdx = len(r.foundSet) - 1
		r.lastError = 0
	case "previous":
		if r.currentIdx == 0 {
			r.lastError = 101
		} else {
			r.currentIdx--
			r.lastError = 0
		}
	case "next":
		if r.currentIdx >= len(r.foundSet)-1 {
			r.lastError = 101
		} else {
			r.currentIdx++
			r.lastError = 0
		}
	case "by_calculation":
		val, err := r.evalFormula(ctx, paramString(params, "record_calculation"))
		if err != nil {
			r.lastError = 101
			return nil
		}
		n, perr := strconv.Atoi(strings.TrimSpace(val))
		if perr != nil || n < 1 || n > len(r.foundSet) {
			r.lastError = 101
			return nil
		}
		r.currentIdx = n - 1
		r.lastError = 0
	default:
		r.lastError = 3
	}
	return nil
}

func (r *scriptRunner) stepSortRecords(ctx context.Context, params map[string]interface{}) *Error {
	rawSort, ok := params["sort_order"]
	if !ok {
		r.lastError = 0
		return nil
	}
	type sortEntry struct {
		Field      string `json:"field"`
		FieldLabel string `json:"field_label"`
		Table      string `json:"table"`
		Order      string `json:"order"`
	}
	b, _ := json.Marshal(rawSort)
	var entries []sortEntry
	if json.Unmarshal(b, &entries) != nil || len(entries) == 0 {
		r.lastError = 0
		return nil
	}
	levels := make([]sortLevelSpec, 0, len(entries))
	for _, e := range entries {
		name := e.FieldLabel
		if name == "" {
			name = e.Field
		}
		if e.Table != "" && !strings.EqualFold(e.Table, r.layout.Occurrence) {
			name = e.Table + "::" + name
		}
		lvl, lerr := r.rc.resolveSortField(ctx, r.layout, name)
		if lerr != nil {
			r.lastError = 102
			return nil
		}
		lvl.desc = strings.EqualFold(e.Order, "descending")
		levels = append(levels, lvl)
	}
	sorted, serr := r.rc.sortRows(ctx, r.layout, r.foundSet, levels)
	if serr != nil {
		r.lastError = 102
		return nil
	}
	r.foundSet = sorted
	r.currentIdx = 0
	r.lastError = 0
	return nil
}

func (r *scriptRunner) stepPerformScript(ctx context.Context, params map[string]interface{}) *Error {
	if r.depth >= maxScriptCallDepth {
		r.lastError = 3
		return nil
	}
	name := paramString(params, "script_name")
	if strings.TrimSpace(name) == "" {
		r.lastError = 104
		return nil
	}
	if err := r.ensureScriptCatalog(ctx); err != nil {
		return engineError("-1")
	}
	res, err := resolveScriptRef(ctx, r.rc.svc, r.rc.sess, "script", name, r.allScripts, r.scriptMenu)
	if err != nil || res.isFolder {
		r.lastError = 104
		return nil
	}
	subParam := ""
	if pExpr := paramString(params, "script_parameter"); strings.TrimSpace(pExpr) != "" {
		v, evalErr := r.evalFormula(ctx, pExpr)
		if evalErr == nil {
			subParam = v
		}
	}
	savedParam := r.param
	savedLocal := r.localVars
	savedExited := r.exited
	r.depth++
	r.param = subParam
	r.localVars = map[string]string{}
	r.exited = false
	r.result = ""
	execErr := r.executeSteps(ctx, res.script.Steps)
	r.depth--
	r.param = savedParam
	r.localVars = savedLocal
	r.exited = savedExited
	return execErr
}

func (r *scriptRunner) recordNumber() int {
	if len(r.foundSet) == 0 || r.currentIdx < 0 || r.currentIdx >= len(r.foundSet) {
		return 0
	}
	return r.currentIdx + 1
}

func (r *scriptRunner) privilegeSetName(ctx context.Context) string {
	if !r.privSetLoaded {
		name, err := r.rc.svc.AccountPrivilegeSetName(ctx, r.rc.sess.UserID)
		if err == nil {
			r.privSetName = name
		}
		r.privSetLoaded = true
	}
	return r.privSetName
}

func (r *scriptRunner) evalRepetition(ctx context.Context, params map[string]interface{}) int {
	expr := paramString(params, "repetition")
	if strings.TrimSpace(expr) == "" {
		return 1
	}
	v, err := r.evalFormula(ctx, expr)
	if err != nil {
		return 1
	}
	n, convErr := strconv.Atoi(strings.TrimSpace(v))
	if convErr != nil || n < 1 {
		return 1
	}
	return n
}

func (r *scriptRunner) writeVariable(name string, rep int, val string) {
	key := strings.ToLower(strings.TrimSpace(name))
	if key == "" {
		return
	}
	if rep > 1 {
		key += "[" + strconv.Itoa(rep) + "]"
	}
	if strings.HasPrefix(key, "$$") {
		r.rc.handler.setSessionVar(r.rc.tokenHash, key, val)
		return
	}
	r.localVars[key] = val
}

func (r *scriptRunner) evalFormula(ctx context.Context, expr string) (string, error) {
	recordID := ""
	if len(r.foundSet) > 0 && r.currentIdx >= 0 && r.currentIdx < len(r.foundSet) {
		recordID = fmt.Sprint(r.foundSet[r.currentIdx]["id"])
	}
	vars := map[string]any{}
	for k, v := range r.rc.handler.snapshotSessionVars(r.rc.tokenHash) {
		vars[k] = v
	}
	for k, v := range r.localVars {
		vars[k] = v
	}
	values := r.sessionGlobalOverlayValues(r.layout.Table)

	in := data.EvaluationEnv{
		Variables: vars,
		Get: map[string]any{
			"SCRIPTPARAMETER":         r.param,
			"LASTERROR":               r.lastError,
			"FOUNDCOUNT":              len(r.foundSet),
			"RECORDNUMBER":            r.recordNumber(),
			"TOTALRECORDCOUNT":        r.totalCount(),
			"LAYOUTNAME":              r.layout.Layout.Name,
			"LAYOUTTABLENAME":         r.layout.Occurrence,
			"ACCOUNTNAME":             r.rc.sess.Username,
			"ACCOUNTPRIVILEGESETNAME": r.privilegeSetName(ctx),
			"FILENAME":                r.rc.sess.DataAPIName,
		},
		Values: values,
		Design: &scriptDesign{rc: r.rc, ctx: ctx},
	}

	results, err := r.rc.reader.EvaluateExpressionsIn(ctx, r.layout.Table, r.layout.Occurrence, recordID, []string{expr}, "TEXT", in)
	if err != nil {
		return "", err
	}
	if len(results) == 0 || results[0].Err != nil {
		if len(results) > 0 && results[0].Err != nil {
			return "", results[0].Err
		}
		return "", errors.New("formula evaluation failed")
	}
	for name, val := range results[0].Variables {
		if strings.HasPrefix(name, "$$") {
			r.rc.handler.setSessionVar(r.rc.tokenHash, name, val)
		} else {
			r.localVars[strings.ToLower(name)] = val
		}
	}
	return results[0].Text, nil
}

func (r *scriptRunner) totalCount() int {
	if r.ds != nil {
		return len(r.ds.rows)
	}
	return len(r.foundSet)
}

func (r *scriptRunner) sessionGlobalOverlayValues(table string) map[string]any {
	overrides := r.rc.handler.sessionGlobalsForTable(r.rc.tokenHash, table)
	if len(overrides) == 0 {
		return nil
	}
	out := make(map[string]any, len(overrides))
	for k, ov := range overrides {
		repKey := repetition.Key(k.col, k.rep)
		out[repKey] = ov.value
	}
	return out
}

type scriptDesign struct {
	rc  *recordCtx
	ctx context.Context
}

func (d *scriptDesign) matchesFile(fileName string) bool {
	trimmed := strings.TrimSpace(fileName)
	if trimmed == "" {
		return true
	}
	return strings.EqualFold(trimmed, d.rc.sess.DataAPIName) || strings.EqualFold(trimmed, d.rc.sess.Database)
}

func (d *scriptDesign) FieldNames(fileName, layoutName string) ([]string, error) {
	if !d.matchesFile(fileName) {
		return nil, nil
	}
	layout, err := resolveAccessibleLayout(d.ctx, d.rc.svc, d.rc.sess, layoutName)
	if err != nil {
		return nil, nil
	}
	names := make([]string, 0, len(layout.Fields))
	for _, f := range layout.Fields {
		names = append(names, f.DataAPIName())
	}
	for _, p := range layout.Portals {
		for _, f := range p.Fields {
			names = append(names, f.DataAPIName())
		}
	}
	return names, nil
}

func (d *scriptDesign) LayoutNames(fileName string) ([]string, error) {
	if !d.matchesFile(fileName) {
		return nil, nil
	}
	menu, err := d.rc.svc.Menu(d.ctx, schema.CatalogLayouts)
	if err != nil {
		return nil, err
	}
	hidden, err := hiddenLayouts(d.ctx, d.rc.svc, d.rc.sess, menu)
	if err != nil {
		return nil, err
	}
	var names []string
	var walk func([]*schema.CatalogNode)
	walk = func(nodes []*schema.CatalogNode) {
		for _, n := range nodes {
			switch n.Kind {
			case schema.MenuFolder:
				walk(n.Items)
			case schema.MenuSeparator:
				names = append(names, "-")
			case schema.MenuLayout:
				if !hidden[n.ID] {
					names = append(names, n.Name)
				}
			}
		}
	}
	walk(menu)
	return names, nil
}

func (d *scriptDesign) ScriptNames(fileName string) ([]string, error) {
	if !d.matchesFile(fileName) {
		return nil, nil
	}
	menu, err := d.rc.svc.Menu(d.ctx, schema.CatalogScripts)
	if err != nil {
		return nil, err
	}
	var names []string
	var walk func([]*schema.CatalogNode)
	walk = func(nodes []*schema.CatalogNode) {
		for _, n := range nodes {
			switch n.Kind {
			case schema.MenuFolder:
				walk(n.Items)
			case schema.MenuSeparator:
				names = append(names, "-")
			case schema.MenuScript:
				names = append(names, n.Name)
			}
		}
	}
	walk(menu)
	return names, nil
}

func (d *scriptDesign) ValueListNames(fileName string) ([]string, error) {
	if !d.matchesFile(fileName) {
		return nil, nil
	}
	return d.rc.svc.ValueListNamesInOrder(d.ctx)
}

func (d *scriptDesign) TableNames(fileName string) ([]string, error) {
	if !d.matchesFile(fileName) {
		return nil, nil
	}
	occs, err := d.rc.svc.ListTableOccurrences(d.ctx)
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(occs))
	for _, o := range occs {
		names = append(names, o.Name)
	}
	sort.Slice(names, func(i, j int) bool {
		li, lj := strings.ToLower(names[i]), strings.ToLower(names[j])
		if li != lj {
			return li < lj
		}
		return names[i] < names[j]
	})
	return names, nil
}

func decodeParamsMap(raw json.RawMessage) map[string]interface{} {
	if len(raw) == 0 {
		return nil
	}
	var m map[string]interface{}
	if json.Unmarshal(raw, &m) != nil {
		return nil
	}
	return m
}

func paramString(m map[string]interface{}, key string) string {
	if m == nil {
		return ""
	}
	v, ok := m[key]
	if !ok || v == nil {
		return ""
	}
	s, _ := v.(string)
	return s
}

func paramBool(m map[string]interface{}, key string) bool {
	if m == nil {
		return false
	}
	switch v := m[key].(type) {
	case bool:
		return v
	case string:
		return strings.EqualFold(v, "true") || v == "1" || strings.EqualFold(v, "on")
	}
	return false
}

func storedFindMaps(v interface{}) []map[string]string {
	b, _ := json.Marshal(v)
	var reqs []struct {
		Action   string `json:"action"`
		Criteria []struct {
			Field      string `json:"field"`
			FieldLabel string `json:"field_label"`
			Table      string `json:"table"`
			Value      string `json:"value"`
		} `json:"criteria"`
	}
	if json.Unmarshal(b, &reqs) != nil {
		return nil
	}
	out := make([]map[string]string, 0, len(reqs))
	for _, req := range reqs {
		m := map[string]string{}
		if strings.EqualFold(req.Action, "omit") {
			m["omit"] = "true"
		}
		for _, c := range req.Criteria {
			k := c.FieldLabel
			if k == "" {
				k = c.Field
			}
			if c.Table != "" {
				k = c.Table + "::" + k
			}
			if k != "" {
				m[k] = c.Value
			}
		}
		if len(m) > 0 {
			out = append(out, m)
		}
	}
	return out
}

func rowIndexByID(rows []map[string]interface{}, rowID string) int {
	for i, r := range rows {
		if fmt.Sprint(r["id"]) == rowID {
			return i
		}
	}
	return 0
}

func rowIndexByRecordID(ds *tableDataset, recID int64) int {
	if ds == nil {
		return 0
	}
	for i, r := range ds.rows {
		if ds.identities[fmt.Sprint(r["id"])].RecordID == recID {
			return i
		}
	}
	return 0
}
