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
	"unicode"

	"github.com/file4base/file4base-app/server/internal/auth"
	"github.com/file4base/file4base-app/server/internal/calc"
	"github.com/file4base/file4base-app/server/internal/containermeta"
	"github.com/file4base/file4base-app/server/internal/data"
	"github.com/file4base/file4base-app/server/internal/dbal"
	"github.com/file4base/file4base-app/server/internal/repetition"
	"github.com/file4base/file4base-app/server/internal/schema"
	"github.com/file4base/file4base-app/server/internal/sourcetext"
	"github.com/shopspring/decimal"
	"golang.org/x/text/unicode/norm"
)

type recordCtx struct {
	handler    *Handler
	httpReq    *http.Request
	req        *request
	query      Value
	sess       auth.Session
	tokenHash  string
	driver     dbal.DatabaseDriver
	svc        *schema.Service
	reader     *data.Service
	reqLayout  *schema.ResolvedLayout
	respLayout *schema.ResolvedLayout
	dateFmt    int
	access     *layoutFieldAccess

	lib          *calc.Library
	calcsLoaded  bool
	tableMeta    map[string]*schema.TableMetadata
	occByID      map[string]schema.TableOccurrence
	occByName    map[string]schema.TableOccurrence
	rels         []schema.RelationshipMetadata
	relLoaded    bool
	allRowsCache map[string]*tableDataset
	summaryCache map[string]any
	calcCache    map[string]*parsedCalc
}

type tableDataset struct {
	rows       []map[string]interface{}
	identities map[string]data.Identity
}

type parsedCalc struct {
	expr *calc.Expr
	spec data.StoredCalculation
	bad  bool
}

type portalSelection struct {
	portal schema.LayoutPortal
	offset int64
	limit  int64
}

func (h *Handler) records(w http.ResponseWriter, req *request) {
	rc, apiErr := h.prepareRecordCtx(req, endpointSpecs[epRecords])
	if apiErr != nil {
		writeError(w, apiErr)
		return
	}
	ctx := req.Context()
	if err := rc.checkTableReadable(ctx, rc.reqLayout.Table); err != nil {
		writeError(w, err)
		return
	}
	if rc.respLayout.Table != rc.reqLayout.Table {
		if err := rc.checkTableReadable(ctx, rc.respLayout.Table); err != nil {
			writeError(w, err)
			return
		}
	}

	sortLevels, apiErr := rc.parseSortQuery(ctx)
	if apiErr != nil {
		writeError(w, apiErr)
		return
	}
	portals, apiErr := rc.selectPortals(rc.respLayout)
	if apiErr != nil {
		writeError(w, apiErr)
		return
	}

	offset, limit := int64(1), int64(100)
	if v, ok := rc.query.Get("_offset"); ok {
		offset, _ = positiveInteger("_offset", v)
	}
	if v, ok := rc.query.Get("_limit"); ok {
		limit, _ = positiveInteger("_limit", v)
	}

	targetLayout := rc.respLayout
	ds, derr := rc.loadDataset(ctx, rc.reqLayout.Table)
	if derr != nil {
		writeError(w, engineError("-1"))
		return
	}

	hooks := parseScriptHooks(rc.query)
	if err := hooks.resolveAll(ctx, rc.svc, rc.sess); err != nil {
		writeError(w, err)
		return
	}

	totalCount := len(ds.rows)
	rows := ds.rows
	var preOut, presortOut, postOut scriptOutcome
	var runner *scriptRunner
	if hooks.hasAny() {
		runner = newScriptRunner(rc, rc.reqLayout, ds, rows, 0, nil, nil)
		if hooks.prerequest.present {
			var serr *Error
			preOut, serr = runner.runInvocation(ctx, hooks.prerequest)
			if serr != nil {
				writeError(w, serr)
				return
			}
			rows = runner.foundSet
		}
		if hooks.presort.present {
			var serr *Error
			presortOut, serr = runner.runInvocation(ctx, hooks.presort)
			if serr != nil {
				writeError(w, serr)
				return
			}
			rows = runner.foundSet
		}
	}

	if len(sortLevels) > 0 {
		var err *Error
		sortLayout := targetLayout
		if runner != nil {
			sortLayout = runner.layout
		}
		rows, err = rc.sortRows(ctx, sortLayout, rows, sortLevels)
		if err != nil {
			writeError(w, err)
			return
		}
		if runner != nil {
			runner.foundSet = rows
			runner.currentIdx = 0
		}
	}

	if runner != nil && hooks.post.present {
		var serr *Error
		postOut, serr = runner.runInvocation(ctx, hooks.post)
		if serr != nil {
			writeError(w, serr)
			return
		}
		rows = runner.foundSet
	}

	allRows := ds.rows
	allIDs := ds.identities
	if targetLayout.Table != rc.reqLayout.Table {
		respDS, err := rc.loadDataset(ctx, targetLayout.Table)
		if err != nil {
			writeError(w, engineError("-1"))
			return
		}
		allRows = respDS.rows
		allIDs = respDS.identities
		totalCount = len(respDS.rows)
		if !hooks.hasAny() {
			rows = respDS.rows
			if len(sortLevels) > 0 {
				rows, apiErr = rc.sortRows(ctx, targetLayout, rows, sortLevels)
				if apiErr != nil {
					writeError(w, apiErr)
					return
				}
			}
		}
	}
	rc.overlaySessionGlobals(targetLayout.Table, rows)

	foundCount := len(rows)
	if foundCount == 0 {
		if hooks.hasAny() {
			resp := prependScriptOutcomes(preOut, presortOut, postOut, Object{
				{"dataInfo", Object{
					{"database", rc.sess.DataAPIName},
					{"layout", targetLayout.Layout.Name},
					{"table", targetLayout.Occurrence},
					{"totalRecordCount", totalCount},
					{"foundCount", 0},
					{"returnedCount", 0},
				}},
				{"data", []Object{}},
			})
			writeOK(w, resp, true)
			return
		}
		writeError(w, engineError("401"))
		return
	}
	if offset > int64(foundCount) {
		writeError(w, engineError("101"))
		return
	}
	startIdx := int(offset - 1)
	endIdx := foundCount
	if limit < int64(foundCount-startIdx) {
		endIdx = startIdx + int(limit)
	}
	pageRows := rows[startIdx:endIdx]

	dataObjs, apiErr := rc.buildRecordObjects(ctx, targetLayout, allRows, allIDs, pageRows, portals)
	if apiErr != nil {
		writeError(w, apiErr)
		return
	}

	resp := prependScriptOutcomes(preOut, presortOut, postOut, Object{
		{"dataInfo", Object{
			{"database", rc.sess.DataAPIName},
			{"layout", targetLayout.Layout.Name},
			{"table", targetLayout.Occurrence},
			{"totalRecordCount", totalCount},
			{"foundCount", foundCount},
			{"returnedCount", len(dataObjs)},
		}},
		{"data", dataObjs},
	})
	writeOK(w, resp, true)
}

func (h *Handler) record(w http.ResponseWriter, req *request) {
	rc, apiErr := h.prepareRecordCtx(req, endpointSpecs[epRecord])
	if apiErr != nil {
		writeError(w, apiErr)
		return
	}
	ctx := req.Context()
	if err := rc.checkTableReadable(ctx, rc.reqLayout.Table); err != nil {
		writeError(w, err)
		return
	}
	if rc.respLayout.Table != rc.reqLayout.Table {
		if err := rc.checkTableReadable(ctx, rc.respLayout.Table); err != nil {
			writeError(w, err)
			return
		}
	}
	portals, apiErr := rc.selectPortals(rc.respLayout)
	if apiErr != nil {
		writeError(w, apiErr)
		return
	}

	targetRecordID, parseErr := strconv.ParseInt(strings.TrimSpace(req.params["recordId"]), 10, 64)
	if parseErr != nil {
		idFloat, _ := readInteger(Value{Kind: KindString, Text: req.params["recordId"]})
		targetRecordID = int64(idFloat)
	}

	ds, derr := rc.loadDataset(ctx, rc.reqLayout.Table)
	if derr != nil {
		writeError(w, engineError("-1"))
		return
	}
	totalCount := len(ds.rows)
	var foundRow map[string]interface{}
	foundIdx := 0
	for i, r := range ds.rows {
		id := ds.identities[fmt.Sprint(r["id"])]
		if id.RecordID == targetRecordID {
			foundRow = r
			foundIdx = i
			break
		}
	}
	if foundRow == nil {
		writeError(w, engineError("101"))
		return
	}

	hooks := parseScriptHooks(rc.query)
	if err := hooks.resolveAll(ctx, rc.svc, rc.sess); err != nil {
		writeError(w, err)
		return
	}
	var preOut, presortOut, postOut scriptOutcome
	if hooks.hasAny() {
		runner := newScriptRunner(rc, rc.reqLayout, ds, ds.rows, foundIdx, nil, nil)
		if hooks.prerequest.present {
			var serr *Error
			preOut, serr = runner.runInvocation(ctx, hooks.prerequest)
			if serr != nil {
				writeError(w, serr)
				return
			}
		}
		if hooks.presort.present {
			var serr *Error
			presortOut, serr = runner.runInvocation(ctx, hooks.presort)
			if serr != nil {
				writeError(w, serr)
				return
			}
		}
		if hooks.post.present {
			var serr *Error
			postOut, serr = runner.runInvocation(ctx, hooks.post)
			if serr != nil {
				writeError(w, serr)
				return
			}
		}
	}

	// If layout.response is another layout on a different table (uncommon on single-record),
	// try matching by recordId on that table as well.
	summaryRows := ds.rows
	summaryIDs := ds.identities
	if rc.respLayout.Table != rc.reqLayout.Table {
		respDS, err := rc.loadDataset(ctx, rc.respLayout.Table)
		if err != nil {
			writeError(w, engineError("-1"))
			return
		}
		summaryRows = respDS.rows
		summaryIDs = respDS.identities
		totalCount = len(respDS.rows)
		foundRow = nil
		for _, r := range respDS.rows {
			if respDS.identities[fmt.Sprint(r["id"])].RecordID == targetRecordID {
				foundRow = r
				break
			}
		}
		if foundRow == nil {
			writeError(w, engineError("101"))
			return
		}
	}
	rc.overlaySessionGlobals(rc.respLayout.Table, []map[string]interface{}{foundRow})

	dataObjs, apiErr := rc.buildRecordObjects(ctx, rc.respLayout, summaryRows, summaryIDs, []map[string]interface{}{foundRow}, portals)
	if apiErr != nil {
		writeError(w, apiErr)
		return
	}

	resp := prependScriptOutcomes(preOut, presortOut, postOut, Object{
		{"dataInfo", Object{
			{"database", rc.sess.DataAPIName},
			{"layout", rc.respLayout.Layout.Name},
			{"table", rc.respLayout.Occurrence},
			{"totalRecordCount", totalCount},
			{"foundCount", 1},
			{"returnedCount", len(dataObjs)},
		}},
		{"data", dataObjs},
	})
	writeOK(w, resp, true)
}

func (h *Handler) prepareRecordCtx(req *request, spec endpointSpec) (*recordCtx, *Error) {
	header, present := authorization(req.Request)
	if !present {
		return nil, errAuthorizationRequired
	}
	token, err := bearerToken(header)
	if err != nil {
		return nil, err
	}
	if spec.params != nil {
		if err := spec.params(req); err != nil {
			return nil, err
		}
	}
	sess, err := h.session(req, token, true)
	if err != nil {
		return nil, err
	}
	q := parseQuery(req.URL.RawQuery)

	ctx := req.Context()
	driver, derr := h.deps.Databases.DriverFor(ctx, sess.Database)
	if derr != nil {
		return nil, engineError("-1")
	}
	svc := schema.NewService(driver)

	reqLayout, lerr := resolveAccessibleLayout(ctx, svc, sess, req.params["layout"])
	if lerr != nil {
		return nil, lerr
	}
	respLayout := reqLayout
	if v, ok := q.Get("layout.response"); ok && v.Text != "" {
		respLayout, lerr = resolveAccessibleLayout(ctx, svc, sess, v.Text)
		if lerr != nil {
			return nil, lerr
		}
	}
	df := 0
	if v, ok := q.Get("dateformats"); ok {
		df, _ = dateFormats(v)
	}
	access, aerr := newLayoutFieldAccess(ctx, driver, sess)
	if aerr != nil {
		return nil, engineError("-1")
	}
	return &recordCtx{
		handler:      h,
		httpReq:      req.Request,
		req:          req,
		query:        q,
		sess:         sess,
		tokenHash:    hashToken(token),
		driver:       driver,
		svc:          svc,
		reader:       layoutDataReader(driver, svc, sess),
		reqLayout:    reqLayout,
		respLayout:   respLayout,
		dateFmt:      df,
		access:       access,
		allRowsCache: map[string]*tableDataset{},
		summaryCache: map[string]any{},
		calcCache:    map[string]*parsedCalc{},
	}, nil
}

func resolveAccessibleLayout(ctx context.Context, svc *schema.Service, sess auth.Session, name string) (*schema.ResolvedLayout, *Error) {
	item, err := svc.LayoutByName(ctx, name)
	if errors.Is(err, schema.ErrLayoutNotFound) {
		return nil, engineError("105")
	}
	if err != nil {
		return nil, engineError("-1")
	}
	if !sess.IsAdmin() {
		level, aerr := svc.LayoutAccess(ctx, sess.UserID, item.ID)
		if aerr != nil {
			return nil, engineError("-1")
		}
		if level == schema.AccessNone {
			return nil, engineError("105")
		}
	}
	layout, rerr := svc.ResolveLayout(ctx, item.ID)
	if rerr != nil {
		return nil, engineError("-1")
	}
	return layout, nil
}

func (rc *recordCtx) checkTableReadable(ctx context.Context, table string) *Error {
	if rc.sess.IsAdmin() || table == "" {
		return nil
	}
	level, err := rc.svc.TableAccess(ctx, rc.sess.UserID, table)
	if err != nil {
		return engineError("-1")
	}
	if level == schema.AccessNone {
		return engineError("9")
	}
	return nil
}

func (rc *recordCtx) loadDataset(ctx context.Context, table string) (*tableDataset, error) {
	if ds, ok := rc.allRowsCache[table]; ok {
		return ds, nil
	}
	var all []map[string]interface{}
	for off := 0; ; off += data.MaxPageSize {
		chunk, err := rc.reader.ListRows(ctx, table, data.QueryOptions{Limit: data.MaxPageSize, Offset: off})
		if err != nil {
			return nil, err
		}
		all = append(all, chunk...)
		if len(chunk) < data.MaxPageSize {
			break
		}
	}
	if len(all) > 0 {
		if err := rc.reader.AttachSourceText(ctx, table, all); err != nil {
			return nil, err
		}
		if err := rc.reader.AttachContainerMeta(ctx, table, all); err != nil {
			return nil, err
		}
		rc.overlaySessionGlobals(table, all)
	}
	ids := make([]string, 0, len(all))
	for _, r := range all {
		ids = append(ids, fmt.Sprint(r["id"]))
	}
	identities, err := rc.reader.RecordIdentities(ctx, table, ids)
	if err != nil {
		return nil, err
	}
	sort.SliceStable(all, func(i, j int) bool {
		return identities[fmt.Sprint(all[i]["id"])].RecordID < identities[fmt.Sprint(all[j]["id"])].RecordID
	})
	ds := &tableDataset{rows: all, identities: identities}
	rc.allRowsCache[table] = ds
	return ds, nil
}

func (rc *recordCtx) selectPortals(layout *schema.ResolvedLayout) ([]portalSelection, *Error) {
	var wanted []string
	var hasFilter bool
	if pv, ok := rc.query.Get("portal"); ok {
		if err := json.Unmarshal([]byte(pv.Text), &wanted); err != nil || wanted == nil {
			return nil, engineError("11")
		}
		hasFilter = true
	}
	return rc.selectPortalsFrom(layout, wanted, hasFilter, rc.query, "_offset.", "_limit.", "limit.")
}

func (rc *recordCtx) selectPortalsFrom(
	layout *schema.ResolvedLayout,
	wanted []string,
	hasFilter bool,
	params Value,
	offsetPrefix, limitPrefix, altLimitPrefix string,
) ([]portalSelection, *Error) {
	unique := make([]schema.LayoutPortal, 0, len(layout.Portals))
	seen := map[string]bool{}
	for _, p := range layout.Portals {
		key := p.DataAPIName()
		if seen[key] {
			continue
		}
		seen[key] = true
		unique = append(unique, p)
	}

	var chosen []schema.LayoutPortal
	if hasFilter {
		wantSet := map[string]bool{}
		for _, w := range wanted {
			if !seen[w] {
				return nil, engineError("110")
			}
			wantSet[w] = true
		}
		for _, p := range unique {
			if wantSet[p.DataAPIName()] {
				chosen = append(chosen, p)
			}
		}
	} else {
		chosen = unique
	}

	out := make([]portalSelection, 0, len(chosen))
	for _, p := range chosen {
		name := p.DataAPIName()
		off := int64(max(p.InitialRow, 1))
		if ov, ok := params.Get(offsetPrefix + name); ok {
			off, _ = positiveInteger(offsetPrefix+name, ov)
		} else if p.Name == "" {
			if ov, ok := params.Get(offsetPrefix + p.Occurrence); ok {
				off, _ = positiveInteger(offsetPrefix+p.Occurrence, ov)
			}
		}
		lim := int64(50)
		if p.RowCount > 0 {
			lim = int64(p.RowCount)
		}
		if lv, ok := params.Get(limitPrefix + name); ok {
			lim, _ = positiveInteger(limitPrefix+name, lv)
		} else if altLimitPrefix != "" {
			if lv, ok := params.Get(altLimitPrefix + name); ok {
				lim, _ = positiveInteger(altLimitPrefix+name, lv)
			}
		}
		out = append(out, portalSelection{portal: p, offset: off, limit: lim})
	}
	return out, nil
}

func (rc *recordCtx) buildRecordObjects(
	ctx context.Context,
	layout *schema.ResolvedLayout,
	allTableRows []map[string]interface{},
	identities map[string]data.Identity,
	pageRows []map[string]interface{},
	portals []portalSelection,
) ([]Object, *Error) {
	pageIDs := make([]string, 0, len(pageRows))
	for _, r := range pageRows {
		pageIDs = append(pageIDs, fmt.Sprint(r["id"]))
	}

	// Preload related first-record rows for outside-portal related fields in one batch per occurrence.
	relatedFirst := map[string]map[string]map[string]interface{}{} // occName -> parentRowID -> relatedRow
	relatedTables := map[string]string{}
	for _, f := range layout.Fields {
		if !f.Related || f.OccurrenceName == "" {
			continue
		}
		if _, done := relatedFirst[f.OccurrenceName]; done {
			continue
		}
		path, err := rc.bfsOccurrencePath(ctx, layout.Occurrence, f.OccurrenceName)
		if err != nil || len(path) == 0 {
			relatedFirst[f.OccurrenceName] = map[string]map[string]interface{}{}
			continue
		}
		m, err := rc.firstRelatedRowsUCA(ctx, layout.Table, layout.Occurrence, path, f.TableName, pageIDs)
		if err != nil {
			relatedFirst[f.OccurrenceName] = map[string]map[string]interface{}{}
			continue
		}
		var relList []map[string]interface{}
		for _, rr := range m {
			if rr != nil {
				relList = append(relList, rr)
			}
		}
		if len(relList) > 0 {
			_ = rc.reader.AttachSourceText(ctx, f.TableName, relList)
			_ = rc.reader.AttachContainerMeta(ctx, f.TableName, relList)
		}
		relatedFirst[f.OccurrenceName] = m
		relatedTables[f.OccurrenceName] = f.TableName
	}

	evalFn := func(f schema.LayoutField, rep int, row map[string]interface{}) (any, bool) {
		return rc.evaluateLayoutCalc(ctx, f, rep, row)
	}
	summaryFn := func(f schema.LayoutField) (any, bool) {
		return rc.computeSummary(f, allTableRows)
	}

	out := make([]Object, 0, len(pageRows))
	for _, row := range pageRows {
		rowID := fmt.Sprint(row["id"])
		id := identities[rowID]

		var fdOB objectBuilder
		fieldData := Object{}
		setFD := func(k string, v any) {
			if idx, ok := fdOB.index[k]; ok {
				fieldData[idx].Value = v
				return
			}
			if fdOB.index == nil {
				fdOB.index = map[string]int{}
			}
			fdOB.index[k] = len(fieldData)
			fieldData = append(fieldData, Field{k, v})
		}

		for _, f := range layout.Fields {
			hidden, ferr := rc.access.hides(ctx, f)
			if ferr != nil {
				return nil, engineError("-1")
			}
			srcRow := row
			srcRowID := rowID
			if f.Related {
				srcRow = relatedFirst[f.OccurrenceName][rowID]
				if srcRow != nil {
					srcRowID = fmt.Sprint(srcRow["id"])
				}
			}
			reps := f.Column.Options().MaxRepeat
			if reps <= 1 {
				if hidden {
					setFD(f.DataAPIName(), "<No Access>")
					continue
				}
				if srcRow == nil {
					setFD(f.DataAPIName(), "")
					continue
				}
				val := formatFieldValueWithSession(rc.httpReq, rc.handler, rc.sess.Database, srcRowID, f, 1, srcRow, rc.dateFmt, rc.roundsNumbers(), evalFn, summaryFn, rc.tokenHash)
				setFD(f.DataAPIName(), val)
				continue
			}
			for r := f.RepetitionStart; r < f.RepetitionStart+f.RepetitionsShown; r++ {
				key := f.DataAPIName() + "(" + strconv.Itoa(r) + ")"
				if hidden {
					setFD(key, "<No Access>")
					continue
				}
				if srcRow == nil {
					setFD(key, "")
					continue
				}
				val := formatFieldValueWithSession(rc.httpReq, rc.handler, rc.sess.Database, srcRowID, f, r, srcRow, rc.dateFmt, rc.roundsNumbers(), evalFn, summaryFn, rc.tokenHash)
				setFD(key, val)
			}
		}

		recObj := Object{
			{"fieldData", fieldData},
		}
		if len(portals) == 0 {
			recObj = append(recObj,
				Field{"portalData", Object{}},
				Field{"recordId", strconv.FormatInt(id.RecordID, 10)},
				Field{"modId", strconv.FormatInt(id.ModID, 10)},
			)
		} else {
			pData, pInfo, apiErr := rc.buildPortalData(ctx, layout, rowID, portals, evalFn)
			if apiErr != nil {
				return nil, apiErr
			}
			recObj = append(recObj,
				Field{"portalData", pData},
				Field{"recordId", strconv.FormatInt(id.RecordID, 10)},
				Field{"modId", strconv.FormatInt(id.ModID, 10)},
				Field{"portalDataInfo", pInfo},
			)
		}
		out = append(out, recObj)
	}
	return out, nil
}

func (rc *recordCtx) buildPortalData(
	ctx context.Context,
	layout *schema.ResolvedLayout,
	parentRowID string,
	portals []portalSelection,
	evalFn func(schema.LayoutField, int, map[string]interface{}) (any, bool),
) (Object, []Object, *Error) {
	portalData := Object{}
	portalInfo := make([]Object, 0, len(portals))

	for _, ps := range portals {
		p := ps.portal
		pName := p.DataAPIName()
		portalTable := rc.tableOfOccurrence(ctx, p.Occurrence)

		var portalPath []string
		var relRows []map[string]interface{}
		if portalTable != "" {
			if err := rc.checkTableReadable(ctx, portalTable); err != nil {
				portalTable = ""
			}
		}
		if portalTable != "" {
			if pPath, err := rc.bfsOccurrencePath(ctx, layout.Occurrence, p.Occurrence); err == nil && len(pPath) > 0 {
				portalPath = pPath
				loaded, _, rerr := rc.reader.RelatedAlong(ctx, layout.Table, layout.Occurrence, pPath, parentRowID, nil)
				if rerr == nil {
					relRows = loaded
				}
			}
		}

		if len(relRows) > 0 {
			_ = rc.reader.AttachSourceText(ctx, portalTable, relRows)
			_ = rc.reader.AttachContainerMeta(ctx, portalTable, relRows)
		}

		if strings.TrimSpace(p.Filter) != "" && len(relRows) > 0 {
			ids := make([]string, len(relRows))
			for i, r := range relRows {
				ids[i] = fmt.Sprint(r["id"])
			}
			results, ferr := rc.reader.EvaluateExpressionsForRecords(
				ctx, portalTable, p.Occurrence, ids, []string{p.Filter}, "Number",
				data.EvaluationEnv{
					Context: &data.ContextRecord{
						Occurrence: layout.Occurrence,
						RecordID:   parentRowID,
					},
				},
			)
			if ferr == nil && len(results) == len(relRows) {
				filtered := make([]map[string]interface{}, 0, len(relRows))
				for i, res := range results {
					if len(res) == 1 && res[0].Err == nil && res[0].Evaluation != nil && evalTruth(res[0].Evaluation) {
						filtered = append(filtered, relRows[i])
					}
				}
				relRows = filtered
			}
		}

		var relIDs map[string]data.Identity
		if len(relRows) > 0 {
			ids := make([]string, len(relRows))
			for i, r := range relRows {
				ids[i] = fmt.Sprint(r["id"])
			}
			var err error
			relIDs, err = rc.reader.RecordIdentities(ctx, portalTable, ids)
			if err != nil {
				return nil, nil, engineError("-1")
			}
		}

		if len(relRows) > 1 {
			if len(p.Sort) > 0 {
				levels, serr := rc.compileContractSort(ctx, portalTable, p.Sort)
				if serr == nil && len(levels) > 0 {
					relRows, _ = rc.sortRowSlice(ctx, relRows, levels, relIDs)
				}
			} else if levels := rc.relationshipSortLevels(ctx, layout.Occurrence, portalPath, portalTable); len(levels) > 0 {
				relRows, _ = rc.sortRowSlice(ctx, relRows, levels, relIDs)
			}
		}

		foundCount := len(relRows)
		startIdx := int(ps.offset - 1)
		if startIdx < 0 {
			startIdx = 0
		}
		if startIdx > foundCount {
			startIdx = foundCount
		}
		endIdx := foundCount
		if ps.limit < int64(foundCount-startIdx) {
			endIdx = startIdx + int(ps.limit)
		}
		pageRel := relRows[startIdx:endIdx]

		rowObjs := make([]Object, 0, len(pageRel))
		for _, pr := range pageRel {
			prID := fmt.Sprint(pr["id"])
			ident := relIDs[prID]
			obj := Object{{"recordId", strconv.FormatInt(ident.RecordID, 10)}}
			for _, f := range p.Fields {
				hidden, ferr := rc.access.hides(ctx, f)
				if ferr != nil {
					return nil, nil, engineError("-1")
				}
				reps := f.Column.Options().MaxRepeat
				if reps <= 1 {
					key := f.DataAPIName()
					if hidden {
						obj = append(obj, Field{key, "<No Access>"})
					} else {
						val := formatFieldValueWithSession(rc.httpReq, rc.handler, rc.sess.Database, prID, f, 1, pr, rc.dateFmt, rc.roundsNumbers(), evalFn, nil, rc.tokenHash)
						obj = append(obj, Field{key, val})
					}
					continue
				}
				for r := f.RepetitionStart; r < f.RepetitionStart+f.RepetitionsShown; r++ {
					key := f.DataAPIName() + "(" + strconv.Itoa(r) + ")"
					if hidden {
						obj = append(obj, Field{key, "<No Access>"})
					} else {
						val := formatFieldValueWithSession(rc.httpReq, rc.handler, rc.sess.Database, prID, f, r, pr, rc.dateFmt, rc.roundsNumbers(), evalFn, nil, rc.tokenHash)
						obj = append(obj, Field{key, val})
					}
				}
			}
			obj = append(obj, Field{"modId", strconv.FormatInt(ident.ModID, 10)})
			rowObjs = append(rowObjs, obj)
		}
		portalData = append(portalData, Field{pName, rowObjs})

		infoFoundCount := foundCount
		if len(rowObjs) == 0 {
			infoFoundCount = 0
		}
		info := Object{}
		if p.Name != "" {
			info = append(info, Field{"portalObjectName", p.Name})
		}
		info = append(info,
			Field{"database", rc.sess.DataAPIName},
			Field{"table", p.Occurrence},
			Field{"foundCount", infoFoundCount},
			Field{"returnedCount", len(rowObjs)},
		)
		portalInfo = append(portalInfo, info)
	}
	return portalData, portalInfo, nil
}

func evalTruth(e *data.Evaluation) bool {
	if e == nil || e.Value == nil {
		return false
	}
	switch v := e.Value.(type) {
	case bool:
		return v
	case float64:
		return v != 0
	case int:
		return v != 0
	case int64:
		return v != 0
	case decimal.Decimal:
		return !v.IsZero()
	}
	txt := strings.TrimSpace(e.Text)
	if txt == "" {
		return false
	}
	if d, err := decimal.NewFromString(txt); err == nil {
		return !d.IsZero()
	}
	return false
}

func (rc *recordCtx) ensureCatalog(ctx context.Context) error {
	if rc.tableMeta != nil && rc.occByName != nil && rc.relLoaded {
		return nil
	}
	tables, err := rc.svc.ListTables(ctx)
	if err != nil {
		return err
	}
	rc.tableMeta = map[string]*schema.TableMetadata{}
	for i := range tables {
		rc.tableMeta[strings.ToLower(tables[i].Name)] = &tables[i]
	}
	occs, err := rc.svc.ListTableOccurrences(ctx)
	if err != nil {
		return err
	}
	rc.occByID = map[string]schema.TableOccurrence{}
	rc.occByName = map[string]schema.TableOccurrence{}
	for _, o := range occs {
		rc.occByID[o.ID] = o
		rc.occByName[strings.ToLower(o.Name)] = o
	}
	rels, err := rc.svc.ListRelationships(ctx)
	if err != nil {
		return err
	}
	rc.rels = rels
	rc.relLoaded = true
	return nil
}

func (rc *recordCtx) tableOfOccurrence(ctx context.Context, occName string) string {
	if rc.ensureCatalog(ctx) != nil {
		return ""
	}
	occ, ok := rc.occByName[strings.ToLower(strings.TrimSpace(occName))]
	if !ok || occ.External != nil {
		return ""
	}
	for _, t := range rc.tableMeta {
		if t.ID == occ.BaseTableID {
			return t.Name
		}
	}
	return ""
}

func (rc *recordCtx) bfsOccurrencePath(ctx context.Context, fromOccName, targetOccName string) ([]string, error) {
	if err := rc.ensureCatalog(ctx); err != nil {
		return nil, err
	}
	fromOcc, ok1 := rc.occByName[strings.ToLower(strings.TrimSpace(fromOccName))]
	targetOcc, ok2 := rc.occByName[strings.ToLower(strings.TrimSpace(targetOccName))]
	if !ok1 || !ok2 {
		return nil, fmt.Errorf("occurrence not found")
	}
	if fromOcc.ID == targetOcc.ID {
		return nil, nil
	}
	adj := map[string][]string{}
	for _, rel := range rc.rels {
		adj[rel.LeftOccurrenceID] = append(adj[rel.LeftOccurrenceID], rel.RightOccurrenceID)
		adj[rel.RightOccurrenceID] = append(adj[rel.RightOccurrenceID], rel.LeftOccurrenceID)
	}
	prev := map[string]string{fromOcc.ID: ""}
	queue := []string{fromOcc.ID}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		if cur == targetOcc.ID {
			var rev []string
			for x := cur; x != fromOcc.ID; x = prev[x] {
				rev = append(rev, rc.occByID[x].Name)
			}
			slices.Reverse(rev)
			return rev, nil
		}
		for _, nxt := range adj[cur] {
			if _, seen := prev[nxt]; !seen {
				prev[nxt] = cur
				queue = append(queue, nxt)
			}
		}
	}
	return nil, fmt.Errorf("no relationship path from %s to %s", fromOccName, targetOccName)
}

func (rc *recordCtx) evaluateLayoutCalc(ctx context.Context, f schema.LayoutField, rep int, row map[string]interface{}) (any, bool) {
	if f.Column.CalculationFormula == nil {
		return nil, false
	}
	key := f.TableName + "\x00" + f.Column.Name
	pc := rc.calcCache[key]
	if pc == nil {
		pc = &parsedCalc{spec: data.ReadStoredCalculation(*f.Column.CalculationFormula)}
		if !rc.calcsLoaded {
			rc.lib, _ = data.LoadLibrary(ctx, rc.driver)
			rc.calcsLoaded = true
		}
		expr, err := calc.ParseWith(pc.spec.Formula, calc.Options{Library: rc.lib})
		if err != nil {
			pc.bad = true
		} else {
			pc.expr = expr
		}
		rc.calcCache[key] = pc
	}
	if pc.bad {
		return nil, false
	}
	// If formula reads related fields, unstored evaluator handles it; fall back here for stored calcs
	// (such as cDurationPlusHour or cDivByZero) where sourcetext inputs were missing during import.
	if len(pc.expr.RelatedReads()) > 0 {
		if row[repetition.Key(f.Column.Name, rep)] == nil && !pc.spec.SkipIfEmpty {
			res, err := rc.reader.EvaluateExpressions(ctx, f.TableName, f.OccurrenceName, fmt.Sprint(row["id"]), []string{pc.spec.Formula}, pc.spec.ResultType)
			if err == nil && len(res) == 1 && res[0].Err != nil {
				return "?", true
			}
		}
		return nil, false
	}
	tblMeta := rc.tableMeta[strings.ToLower(f.TableName)]
	if tblMeta == nil {
		_ = rc.ensureCatalog(ctx)
		tblMeta = rc.tableMeta[strings.ToLower(f.TableName)]
	}
	rec := calc.Record{}
	repeats := map[string]int{}
	texts, _ := row[sourcetext.Key].(map[string]string)
	colByName := map[string]schema.ColumnMetadata{}
	if tblMeta != nil {
		for _, c := range tblMeta.Columns {
			colByName[c.Name] = c
			if c.MaxRepetitions > 1 {
				repeats[c.Name] = c.MaxRepetitions
			}
		}
	}
	for k, v := range row {
		if k == sourcetext.Key || k == containermeta.Key {
			continue
		}
		base := k
		if b, n, ok := repetition.Split(k); ok && n > 1 {
			base = b
		}
		c, hasCol := colByName[base]
		if !hasCol {
			rec[k] = v
			continue
		}
		_, resType := c.FieldKind()
		if s, ok := texts[k]; ok {
			if c.SourceType == schema.SourceTypeTime {
				if secs, ok := parseDurationText(s); ok {
					rec[k] = calc.TimeValue(secs)
					continue
				}
			}
			if c.FieldType == dbal.FieldTypeNumber && rc.roundsNumbers() && dbal.RoundingOf(dbal.EngineSQLite, s, v) {
				// The column holds a less precise number than the one
				// written (SQLite's double): the
				// calculation gets the number as written, as on PostgreSQL,
				// whose column is exact and which this leaves as it was.
				rec[k] = calc.Typed(calc.ResultNumber, strings.TrimSpace(s))
				continue
			}
			rec[k] = s
			continue
		}
		if resType == "time" && v != nil {
			if secs, ok := parseDurationText(formatTimeValue(v)); ok {
				rec[k] = calc.TimeValue(secs)
				continue
			}
		}
		if c.FieldType == dbal.FieldTypeNumber {
			rec[k] = calc.Typed(calc.ResultNumber, v)
		} else {
			rec[k] = v
		}
	}
	// Inject sourcetext values for fields whose DB column is NULL (e.g. Duration "25:00:00").
	for k, s := range texts {
		if _, set := rec[k]; !set || rec[k] == nil {
			base := k
			if b, n, ok := repetition.Split(k); ok && n > 1 {
				base = b
			}
			if c, ok := colByName[base]; ok && c.SourceType == schema.SourceTypeTime {
				if secs, ok := parseDurationText(s); ok {
					rec[k] = calc.TimeValue(secs)
					continue
				}
			}
			rec[k] = s
		}
	}
	resultType := calc.ParseResultType(pc.spec.ResultType)
	isTimeCalc := strings.EqualFold(pc.spec.ResultType, "Time") || f.Column.SourceType == schema.SourceTypeCalculationTime
	if isTimeCalc {
		resultType = calc.ResultTime
	}
	rctx := &calc.RecordContext{Record: rec, Repeats: repeats}
	if pc.spec.SkipIfEmpty && calc.AllReferencedEmpty(pc.expr, rctx, rep) {
		return nil, true
	}
	val, err := calc.EvaluateRepetition(pc.expr, rctx, resultType, rep)
	if err != nil {
		return "?", true
	}
	if isTimeCalc {
		if s, ok := val.(string); ok {
			if secs, ok := parseDurationText(s); ok {
				return secs, true
			}
			if t, terr := parseTimestampString(s); terr == nil {
				return t, true
			}
		}
	}
	return val, true
}

func (rc *recordCtx) computeSummary(f schema.LayoutField, rows []map[string]interface{}) (any, bool) {
	key := f.TableName + "\x00" + f.Column.Name
	if cached, ok := rc.summaryCache[key]; ok {
		return cached, true
	}
	if f.Column.CalculationFormula == nil {
		return nil, false
	}
	spec, err := data.ParseSummarySpec(*f.Column.CalculationFormula)
	if err != nil || spec == nil {
		return nil, false
	}
	var ans any
	switch spec.Type {
	case data.SummaryCount:
		var count int64
		for _, r := range rows {
			if _, ok := summaryNumericOrPresent(r, spec.Field); ok {
				count++
			}
		}
		ans = RawNumber(strconv.FormatInt(count, 10))
	case data.SummaryTotal:
		sum := decimal.Zero
		anyVal := false
		for _, r := range rows {
			if d, ok := summaryDecimal(r, spec.Field); ok {
				sum = sum.Add(d)
				anyVal = true
			}
		}
		if anyVal {
			ans = formatNumberValue(sum)
		} else {
			ans = ""
		}
	case data.SummaryAverage:
		sum := decimal.Zero
		var count int64
		for _, r := range rows {
			if d, ok := summaryDecimal(r, spec.Field); ok {
				sum = sum.Add(d)
				count++
			}
		}
		if count > 0 {
			ans = formatNumberValue(sum.DivRound(decimal.NewFromInt(count), 16))
		} else {
			ans = ""
		}
	case data.SummaryMinimum, data.SummaryMaximum:
		var best decimal.Decimal
		anyVal := false
		for _, r := range rows {
			if d, ok := summaryDecimal(r, spec.Field); ok {
				if !anyVal || (spec.Type == data.SummaryMinimum && d.LessThan(best)) || (spec.Type == data.SummaryMaximum && d.GreaterThan(best)) {
					best = d
					anyVal = true
				}
			}
		}
		if anyVal {
			ans = formatNumberValue(best)
		} else {
			ans = ""
		}
	default:
		return nil, false
	}
	rc.summaryCache[key] = ans
	return ans, true
}

func summaryNumericOrPresent(row map[string]interface{}, field string) (string, bool) {
	if texts, ok := row[sourcetext.Key].(map[string]string); ok {
		if s := strings.TrimSpace(texts[field]); s != "" {
			return s, true
		}
	}
	if v := row[field]; v != nil {
		s := fmt.Sprint(v)
		if s != "" {
			return s, true
		}
	}
	return "", false
}

func summaryDecimal(row map[string]interface{}, field string) (decimal.Decimal, bool) {
	if texts, ok := row[sourcetext.Key].(map[string]string); ok {
		if s := strings.TrimSpace(texts[field]); s != "" {
			if d, err := decimal.NewFromString(s); err == nil {
				return d, true
			}
		}
	}
	v := row[field]
	if v == nil {
		return decimal.Zero, false
	}
	switch x := v.(type) {
	case decimal.Decimal:
		return x, true
	case int:
		return decimal.NewFromInt(int64(x)), true
	case int64:
		return decimal.NewFromInt(x), true
	case float64:
		return decimal.NewFromFloat(x), true
	case string:
		if s := strings.TrimSpace(x); s != "" {
			if d, err := decimal.NewFromString(s); err == nil {
				return d, true
			}
		}
	}
	return decimal.Zero, false
}

// ---------------------------------------------------------------- sorting

type sortLevelSpec struct {
	occ       string // empty if on base table
	table     string
	column    schema.ColumnMetadata
	desc      bool
	vlOrder   map[string]int // lower/exact -> rank for value list sort
	isVL      bool
	isSummary bool
	related   bool
}

func (rc *recordCtx) parseSortQuery(ctx context.Context) ([]sortLevelSpec, *Error) {
	sv, ok := rc.query.Get("_sort")
	if !ok {
		return nil, nil
	}
	val, msg := parseJSON(decodeUTF8Text([]byte(sv.Text)))
	if len(msg) > 0 || val.Kind != KindArray {
		return nil, engineError("1708")
	}
	return rc.parseSortArray(ctx, val)
}

func (rc *recordCtx) parseSortArray(ctx context.Context, val Value) ([]sortLevelSpec, *Error) {
	if val.Kind != KindArray {
		return nil, engineError("1708")
	}
	var levels []sortLevelSpec
	for _, item := range val.Elems {
		if item.Kind != KindObject {
			return nil, engineError("1708")
		}
		fn, ok := item.Get("fieldName")
		if !ok || fn.Kind != KindString || strings.TrimSpace(fn.Text) == "" {
			return nil, engineError("1708")
		}
		orderStr := "ascend"
		if ov, ok := item.Get("sortOrder"); ok {
			if ov.Kind != KindString {
				return nil, engineError("1708")
			}
			if ov.Text != "" {
				orderStr = ov.Text
			}
		}
		lvl, err := rc.resolveSortField(ctx, rc.reqLayout, fn.Text)
		if err != nil {
			return nil, err
		}
		switch orderStr {
		case "ascend":
		case "descend":
			lvl.desc = true
		default:
			rank, err := rc.resolveValueListSortOrder(ctx, orderStr)
			if err != nil {
				return nil, err
			}
			lvl.isVL = true
			lvl.vlOrder = rank
		}
		levels = append(levels, lvl)
	}
	return levels, nil
}

func (rc *recordCtx) compileContractSort(ctx context.Context, tableName string, sorts []schema.ContractSort) ([]sortLevelSpec, *Error) {
	if err := rc.ensureCatalog(ctx); err != nil {
		return nil, engineError("-1")
	}
	var levels []sortLevelSpec
	for _, cs := range sorts {
		tName := tableName
		if cs.Occurrence != "" {
			if tn := rc.tableOfOccurrence(ctx, cs.Occurrence); tn != "" {
				tName = tn
			}
		}
		tbl := rc.tableMeta[strings.ToLower(tName)]
		if tbl == nil {
			continue
		}
		col, ok := findColumn(tbl, cs.Field)
		if !ok {
			continue
		}
		lvl := sortLevelSpec{
			table:     tbl.Name,
			column:    col,
			desc:      strings.EqualFold(cs.Order, "descending"),
			isSummary: strings.HasPrefix(col.SourceType, "summary/") || col.FieldType == dbal.FieldTypeSummary,
		}
		if strings.EqualFold(cs.Order, "custom") && cs.ValueListID != "" {
			if rank, err := rc.resolveValueListSortByID(ctx, cs.ValueListID); err == nil {
				lvl.isVL = true
				lvl.vlOrder = rank
			}
		}
		levels = append(levels, lvl)
	}
	return levels, nil
}

func (rc *recordCtx) resolveSortField(ctx context.Context, layout *schema.ResolvedLayout, rawName string) (sortLevelSpec, *Error) {
	if err := rc.ensureCatalog(ctx); err != nil {
		return sortLevelSpec{}, engineError("-1")
	}
	occName := ""
	fieldName := rawName
	isRelated := false
	if strings.Contains(rawName, "::") {
		var ok bool
		occName, fieldName, ok = strings.Cut(rawName, "::")
		if !ok || occName == "" || fieldName == "" {
			return sortLevelSpec{}, engineError("102")
		}
		isRelated = !strings.EqualFold(occName, layout.Occurrence)
	} else {
		occName = layout.Occurrence
	}
	tName := rc.tableOfOccurrence(ctx, occName)
	if tName == "" {
		return sortLevelSpec{}, engineError("102")
	}
	if isRelated {
		if _, err := rc.bfsOccurrencePath(ctx, layout.Occurrence, occName); err != nil {
			return sortLevelSpec{}, engineError("102")
		}
	}
	tbl := rc.tableMeta[strings.ToLower(tName)]
	if tbl == nil {
		return sortLevelSpec{}, engineError("102")
	}
	col, ok := findColumn(tbl, fieldName)
	if !ok {
		return sortLevelSpec{}, engineError("102")
	}
	lf := schema.LayoutField{TableName: tbl.Name, Column: col}
	hidden, herr := rc.access.hides(ctx, lf)
	if herr != nil {
		return sortLevelSpec{}, engineError("-1")
	}
	if hidden {
		return sortLevelSpec{}, engineError("102")
	}
	kind, _ := col.FieldKind()
	return sortLevelSpec{
		occ:       occName,
		table:     tbl.Name,
		column:    col,
		related:   isRelated,
		isSummary: kind == "summary",
	}, nil
}

func findColumn(tbl *schema.TableMetadata, name string) (schema.ColumnMetadata, bool) {
	for _, c := range tbl.Columns {
		if c.Name == name || (c.DisplayName != "" && c.DisplayName == name) {
			return c, true
		}
	}
	for _, c := range tbl.Columns {
		if strings.EqualFold(c.Name, name) || (c.DisplayName != "" && strings.EqualFold(c.DisplayName, name)) {
			return c, true
		}
	}
	return schema.ColumnMetadata{}, false
}

func (rc *recordCtx) resolveValueListSortOrder(ctx context.Context, name string) (map[string]int, *Error) {
	lists, err := rc.svc.ListValueLists(ctx)
	if err != nil {
		return nil, engineError("-1")
	}
	for _, l := range lists {
		if l.Name == name {
			rank, err := rc.resolveValueListSortByID(ctx, l.ID)
			if err != nil {
				return nil, engineError("-1")
			}
			return rank, nil
		}
	}
	return nil, engineError("108")
}

func (rc *recordCtx) resolveValueListSortByID(ctx context.Context, id string) (map[string]int, error) {
	items, _, err := rc.svc.ValueListItems(ctx, id, nil, rc.reader)
	if err != nil {
		return nil, err
	}
	rank := make(map[string]int, len(items))
	for i, it := range items {
		k := strings.ToLower(strings.TrimSpace(it.Value))
		if _, exists := rank[k]; !exists {
			rank[k] = i
		}
	}
	return rank, nil
}

func (rc *recordCtx) sortRows(
	ctx context.Context,
	layout *schema.ResolvedLayout,
	rows []map[string]interface{},
	levels []sortLevelSpec,
) ([]map[string]interface{}, *Error) {
	copied := slices.Clone(rows)
	if len(copied) <= 1 {
		return copied, nil
	}
	// Preload related first rows if any sort level sorts on a related field.
	relByOcc := map[string]map[string]map[string]interface{}{}
	parentIDs := make([]string, len(copied))
	for i, r := range copied {
		parentIDs[i] = fmt.Sprint(r["id"])
	}
	for _, lvl := range levels {
		if !lvl.related {
			continue
		}
		if _, seen := relByOcc[lvl.occ]; seen {
			continue
		}
		path, err := rc.bfsOccurrencePath(ctx, layout.Occurrence, lvl.occ)
		if err != nil {
			return nil, engineError("102")
		}
		m, err := rc.firstRelatedRowsUCA(ctx, layout.Table, layout.Occurrence, path, lvl.table, parentIDs)
		if err != nil {
			return nil, engineError("-1")
		}
		var list []map[string]interface{}
		for _, rr := range m {
			if rr != nil {
				list = append(list, rr)
			}
		}
		if len(list) > 0 {
			_ = rc.reader.AttachSourceText(ctx, lvl.table, list)
		}
		relByOcc[lvl.occ] = m
	}

	return rc.sortRowSliceWithRelated(ctx, copied, levels, nil, relByOcc)
}

func (rc *recordCtx) relationshipSortLevels(ctx context.Context, fromOcc string, path []string, targetTable string) []sortLevelSpec {
	if len(path) == 0 || rc.ensureCatalog(ctx) != nil {
		return nil
	}
	prevName := fromOcc
	if len(path) > 1 {
		prevName = path[len(path)-2]
	}
	lastName := path[len(path)-1]
	prevOcc, ok1 := rc.occByName[strings.ToLower(strings.TrimSpace(prevName))]
	lastOcc, ok2 := rc.occByName[strings.ToLower(strings.TrimSpace(lastName))]
	if !ok1 || !ok2 {
		return nil
	}
	var spec string
	for _, rel := range rc.rels {
		if rel.LeftOccurrenceID == prevOcc.ID && rel.RightOccurrenceID == lastOcc.ID {
			spec = rel.SortRelated
			break
		}
		if rel.RightOccurrenceID == prevOcc.ID && rel.LeftOccurrenceID == lastOcc.ID {
			spec = rel.LeftSortRelated
			break
		}
	}
	fields := data.ParseSortSpec(spec)
	if len(fields) == 0 {
		return nil
	}
	cs := make([]schema.ContractSort, 0, len(fields))
	for _, sf := range fields {
		order := "ascending"
		if sf.Descending {
			order = "descending"
		}
		cs = append(cs, schema.ContractSort{Field: sf.Field, Order: order})
	}
	levels, err := rc.compileContractSort(ctx, targetTable, cs)
	if err != nil || len(levels) == 0 {
		return nil
	}
	return levels
}

func (rc *recordCtx) firstRelatedRowsUCA(
	ctx context.Context,
	fromTable, fromOcc string,
	path []string,
	targetTable string,
	parentIDs []string,
) (map[string]map[string]interface{}, error) {
	levels := rc.relationshipSortLevels(ctx, fromOcc, path, targetTable)
	if len(levels) == 0 {
		return rc.reader.FirstRelatedAlong(ctx, fromTable, fromOcc, path, parentIDs)
	}
	out := make(map[string]map[string]interface{}, len(parentIDs))
	for _, pid := range parentIDs {
		loaded, _, err := rc.reader.RelatedAlong(ctx, fromTable, fromOcc, path, pid, nil)
		if err != nil || len(loaded) == 0 {
			continue
		}
		if len(loaded) == 1 {
			out[pid] = loaded[0]
			continue
		}
		_ = rc.reader.AttachSourceText(ctx, targetTable, loaded)
		sorted, _ := rc.sortRowSlice(ctx, loaded, levels, nil)
		out[pid] = sorted[0]
	}
	return out, nil
}

func (rc *recordCtx) sortRowSlice(
	ctx context.Context,
	rows []map[string]interface{},
	levels []sortLevelSpec,
	identities map[string]data.Identity,
) ([]map[string]interface{}, *Error) {
	return rc.sortRowSliceWithRelated(ctx, rows, levels, identities, nil)
}

func (rc *recordCtx) sortRowSliceWithRelated(
	ctx context.Context,
	rows []map[string]interface{},
	levels []sortLevelSpec,
	identities map[string]data.Identity,
	relByOcc map[string]map[string]map[string]interface{},
) ([]map[string]interface{}, *Error) {
	copied := slices.Clone(rows)
	if len(copied) <= 1 {
		return copied, nil
	}
	_ = ctx
	_ = identities
	sort.SliceStable(copied, func(i, j int) bool {
		ri, rj := copied[i], copied[j]
		for _, lvl := range levels {
			if lvl.isSummary {
				continue
			}
			var aRow, bRow = ri, rj
			var aNoRel, bNoRel bool
			if lvl.related && relByOcc != nil {
				aRow = relByOcc[lvl.occ][fmt.Sprint(ri["id"])]
				bRow = relByOcc[lvl.occ][fmt.Sprint(rj["id"])]
				aNoRel = aRow == nil
				bNoRel = bRow == nil
				if aNoRel != bNoRel {
					// Related-missing sorts LAST on ascend and FIRST on descend.
					if aNoRel {
						return lvl.desc
					}
					return !lvl.desc
				}
				if aNoRel && bNoRel {
					continue
				}
			}
			c := compareSortLevel(lvl, aRow, bRow)
			if c == 0 {
				continue
			}
			return c < 0
		}
		return false
	})
	return copied, nil
}

func compareSortLevel(lvl sortLevelSpec, aRow, bRow map[string]interface{}) int {
	key := lvl.column.Name
	_, result := lvl.column.FieldKind()
	aText, aEmpty := sortTextOf(aRow, key)
	bText, bEmpty := sortTextOf(bRow, key)

	if lvl.isVL {
		ar, aOK := lvl.vlOrder[strings.ToLower(strings.TrimSpace(aText))]
		br, bOK := lvl.vlOrder[strings.ToLower(strings.TrimSpace(bText))]
		if aEmpty {
			aOK = false
		}
		if bEmpty {
			bOK = false
		}
		if aOK && bOK {
			if ar != br {
				if ar < br {
					return -1
				}
				return 1
			}
			return compareFMText(aText, bText)
		}
		if aOK != bOK {
			if aOK {
				return -1
			}
			return 1
		}
		return compareFMText(aText, bText)
	}

	if aEmpty != bEmpty {
		// Empty own-field sorts FIRST on ascend, LAST on descend.
		if aEmpty {
			if lvl.desc {
				return 1
			}
			return -1
		}
		if lvl.desc {
			return -1
		}
		return 1
	}
	if aEmpty && bEmpty {
		return 0
	}

	var cmp int
	switch result {
	case "number":
		cmp = compareSortNumber(aRow, bRow, key)
	case "date":
		cmp = compareSortDate(aRow[key], bRow[key], aText, bText)
	case "time":
		cmp = compareSortTime(aRow[key], bRow[key], aText, bText)
	case "timeStamp":
		cmp = compareSortTimestamp(aRow[key], bRow[key], aText, bText)
	default:
		cmp = compareFMText(aText, bText)
	}
	if lvl.desc {
		return -cmp
	}
	return cmp
}

func sortTextOf(row map[string]interface{}, key string) (string, bool) {
	if row == nil {
		return "", true
	}
	if texts, ok := row[sourcetext.Key].(map[string]string); ok {
		if s, ok := texts[key]; ok {
			return s, s == ""
		}
	}
	v := row[key]
	if v == nil {
		return "", true
	}
	s := formatTextValue(v)
	return s, s == ""
}

func compareSortNumber(aRow, bRow map[string]interface{}, key string) int {
	ad, aOK := summaryDecimal(aRow, key)
	bd, bOK := summaryDecimal(bRow, key)
	if aOK && bOK {
		return ad.Cmp(bd)
	}
	if aOK != bOK {
		if aOK {
			return -1
		}
		return 1
	}
	at, _ := sortTextOf(aRow, key)
	bt, _ := sortTextOf(bRow, key)
	return compareFMText(at, bt)
}

func compareSortDate(av, bv any, aText, bText string) int {
	ay, am, ad, aOK := parseAnyDate(formatDateValue(av, 2))
	if !aOK {
		ay, am, ad, aOK = parseAnyDate(aText)
	}
	by, bm, bd, bOK := parseAnyDate(formatDateValue(bv, 2))
	if !bOK {
		by, bm, bd, bOK = parseAnyDate(bText)
	}
	if aOK && bOK {
		if ay != by {
			if ay < by {
				return -1
			}
			return 1
		}
		if am != bm {
			if am < bm {
				return -1
			}
			return 1
		}
		if ad != bd {
			if ad < bd {
				return -1
			}
			return 1
		}
		return 0
	}
	return compareFMText(aText, bText)
}

func compareSortTime(av, bv any, aText, bText string) int {
	as, aOK := parseDurationText(formatTimeValue(av))
	if !aOK {
		as, aOK = parseDurationText(aText)
	}
	bs, bOK := parseDurationText(formatTimeValue(bv))
	if !bOK {
		bs, bOK = parseDurationText(bText)
	}
	if aOK && bOK {
		return as.Cmp(bs)
	}
	return compareFMText(aText, bText)
}

func compareSortTimestamp(av, bv any, aText, bText string) int {
	at, aErr := parseTimestampString(formatTimestampValue(av, 2))
	if aErr != nil {
		at, aErr = parseTimestampString(aText)
	}
	bt, bErr := parseTimestampString(formatTimestampValue(bv, 2))
	if bErr != nil {
		bt, bErr = parseTimestampString(bText)
	}
	if aErr == nil && bErr == nil {
		return at.Compare(bt)
	}
	return compareFMText(aText, bText)
}

var fmLetterKeys = map[rune]string{
	'ø': "o", 'đ': "d", 'ł': "l", 'ħ': "h", 'ŧ': "t", 'ı': "i",
	'ß': "ss", 'æ': "ae", 'œ': "oe",
}

func fmSortWordPrimary(s string) string {
	var b strings.Builder
	inSep := false
	for _, r := range norm.NFD.String(s) {
		if unicode.Is(unicode.Mn, r) {
			continue
		}
		r = unicode.ToLower(r)
		if k, ok := fmLetterKeys[r]; ok {
			if inSep && b.Len() > 0 {
				b.WriteByte(' ')
			}
			inSep = false
			b.WriteString(k)
			continue
		}
		if unicode.IsLetter(r) || unicode.IsNumber(r) {
			if inSep && b.Len() > 0 {
				b.WriteByte(' ')
			}
			inSep = false
			b.WriteRune(r)
		} else {
			inSep = true
		}
	}
	return b.String()
}

func compareFMText(a, b string) int {
	pa, pb := fmSortWordPrimary(a), fmSortWordPrimary(b)
	if pa != pb {
		return strings.Compare(pa, pb)
	}
	return calc.CompareText(a, b)
}

// plainDecimal is a number written without exponent, grouping or spaces.

// roundsNumbers reports whether the engine's number column holds a double,
// a rounding of the number written (SQLite).
func (rc *recordCtx) roundsNumbers() bool {
	return rc.driver.Dialect().Engine() == dbal.EngineSQLite
}
