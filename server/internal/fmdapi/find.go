package fmdapi

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/file4base/file4base-app/server/internal/data"
	"github.com/file4base/file4base-app/server/internal/dbal"
	"github.com/file4base/file4base-app/server/internal/repetition"
	"github.com/file4base/file4base-app/server/internal/schema"
	"github.com/file4base/file4base-app/server/internal/sourcetext"
	"github.com/shopspring/decimal"
	"golang.org/x/text/unicode/norm"
)

func (h *Handler) findRecords(w http.ResponseWriter, req *request) {
	header, present := authorization(req.Request)
	if !present {
		writeError(w, errAuthorizationRequired)
		return
	}
	spec := endpointSpecs[epFind]
	if spec.body != nil {
		if err := spec.body(req.body); err != nil {
			writeError(w, err)
			return
		}
	}
	token, err := bearerToken(header)
	if err != nil {
		writeError(w, err)
		return
	}
	sess, err := h.session(req, token, true)
	if err != nil {
		writeError(w, err)
		return
	}

	body := Value{Kind: KindObject}
	if req.body != nil {
		body = *req.body
	}
	hooks := parseScriptHooks(body)

	ctx := req.Context()
	driver, derr := h.deps.Databases.DriverFor(ctx, sess.Database)
	if derr != nil {
		writeError(w, engineError("-1"))
		return
	}
	svc := schema.NewService(driver)

	reqLayout, lerr := resolveAccessibleLayout(ctx, svc, sess, req.params["layout"])
	if lerr != nil {
		writeError(w, lerr)
		return
	}
	respLayout := reqLayout
	if v, ok := body.Get("layout.response"); ok && v.Text != "" {
		respLayout, lerr = resolveAccessibleLayout(ctx, svc, sess, v.Text)
		if lerr != nil {
			writeError(w, lerr)
			return
		}
	}
	df := 0
	if v, ok := body.Get("dateformats"); ok {
		df, _ = dateFormats(v)
	}
	access, aerr := newLayoutFieldAccess(ctx, driver, sess)
	if aerr != nil {
		writeError(w, engineError("-1"))
		return
	}

	rc := &recordCtx{
		handler:      h,
		httpReq:      req.Request,
		req:          req,
		query:        Value{Kind: KindObject},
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
	}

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

	var sortLevels []sortLevelSpec
	if sv, ok := body.Get("sort"); ok {
		sortLevels, err = rc.parseSortArray(ctx, sv)
		if err != nil {
			writeError(w, err)
			return
		}
	}

	var wantedPortals []string
	var hasPortalFilter bool
	if pv, ok := body.Get("portal"); ok {
		hasPortalFilter = true
		wantedPortals = make([]string, 0, len(pv.Elems))
		for _, el := range pv.Elems {
			wantedPortals = append(wantedPortals, el.Text)
		}
	}
	portals, err := rc.selectPortalsFrom(rc.respLayout, wantedPortals, hasPortalFilter, body, "offset.", "limit.", "")
	if err != nil {
		writeError(w, err)
		return
	}

	offset, limit := int64(1), int64(100)
	if v, ok := body.Get("offset"); ok {
		offset, _ = positiveInteger("offset", v)
	}
	if v, ok := body.Get("limit"); ok {
		limit, _ = positiveInteger("limit", v)
	}

	reqs, err := rc.parseFindRequests(ctx, body)
	if err != nil {
		writeError(w, err)
		return
	}

	ds, ldErr := rc.loadDataset(ctx, rc.reqLayout.Table)
	if ldErr != nil {
		writeError(w, engineError("-1"))
		return
	}

	var preOut, presortOut, postOut scriptOutcome
	var runner *scriptRunner
	if hooks.prerequest.present {
		runner = newScriptRunner(rc, rc.reqLayout, ds, ds.rows, 0, nil, nil)
		var serr *Error
		preOut, serr = runner.runInvocation(ctx, hooks.prerequest)
		if serr != nil {
			writeError(w, serr)
			return
		}
	}

	foundRows, err := rc.executeFindRequests(ctx, ds, reqs)
	if err != nil {
		writeError(w, err)
		return
	}

	targetLayout := rc.respLayout
	totalCount := len(ds.rows)
	foundCount := len(foundRows)
	if foundCount == 0 {
		resp := prependScriptOutcomes(preOut, scriptOutcome{}, scriptOutcome{}, Object{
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
		w.Header().Set("Cache-Control", "no-cache")
		writeBody(w, http.StatusOK, jsonContentType, Marshal(Object{
			{"response", resp},
			{"messages", []Object{{{"code", "401"}, {"message", engineErrors["401"].message}}}},
		}))
		return
	}

	if hooks.presort.present || hooks.post.present {
		if runner == nil {
			runner = newScriptRunner(rc, rc.reqLayout, ds, foundRows, 0, nil, nil)
		} else {
			runner.layout = rc.reqLayout
			runner.foundSet = foundRows
			runner.currentIdx = 0
		}
		if err := runner.ensureScriptCatalog(ctx); err != nil {
			writeError(w, engineError("-1"))
			return
		}
		if err := hooks.presort.resolve(ctx, rc.svc, rc.sess, runner.allScripts, runner.scriptMenu); err != nil {
			writeError(w, err)
			return
		}
		if err := hooks.post.resolve(ctx, rc.svc, rc.sess, runner.allScripts, runner.scriptMenu); err != nil {
			writeError(w, err)
			return
		}
		if hooks.presort.present {
			var serr *Error
			presortOut, serr = runner.runInvocation(ctx, hooks.presort)
			if serr != nil {
				writeError(w, serr)
				return
			}
			foundRows = runner.foundSet
		}
	}

	if len(sortLevels) > 0 {
		foundRows, err = rc.sortRows(ctx, targetLayout, foundRows, sortLevels)
		if err != nil {
			writeError(w, err)
			return
		}
		if runner != nil {
			runner.foundSet = foundRows
			runner.currentIdx = 0
		}
	}

	if hooks.post.present {
		var serr *Error
		postOut, serr = runner.runInvocation(ctx, hooks.post)
		if serr != nil {
			writeError(w, serr)
			return
		}
		foundRows = runner.foundSet
	}

	foundCount = len(foundRows)
	rc.overlaySessionGlobals(targetLayout.Table, foundRows)

	var pageRows []map[string]interface{}
	if foundCount > 0 && offset <= int64(foundCount) {
		startIdx := int(offset - 1)
		endIdx := foundCount
		if limit < int64(foundCount-startIdx) {
			endIdx = startIdx + int(limit)
		}
		pageRows = foundRows[startIdx:endIdx]
	}

	dataObjs := []Object{}
	if len(pageRows) > 0 {
		var apiErr *Error
		dataObjs, apiErr = rc.buildRecordObjects(ctx, targetLayout, foundRows, ds.identities, pageRows, portals)
		if apiErr != nil {
			writeError(w, apiErr)
			return
		}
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

type compiledFindRequest struct {
	omit     bool
	criteria []compiledCriterion
}

type compiledCriterion struct {
	field schema.LayoutField
	rep   int // 0 means any repetition; >= 1 means specific repetition
	raw   string
	op    findOp
}

type findOpKind uint8

const (
	opText findOpKind = iota
	opEmpty
	opDuplicates
	opInvalid
	opAnyNonEmpty
	opNumber
	opDate
	opTime
	opTimestamp
)

type cmpKind uint8

const (
	cmpExact cmpKind = iota
	cmpRange
	cmpLT
	cmpLE
	cmpGT
	cmpGE
)

type findOp struct {
	kind    findOpKind
	cmp     cmpKind
	numLo   decimal.Decimal
	numHi   decimal.Decimal
	hasLo   bool
	hasHi   bool
	timeLo  time.Time
	timeHi  time.Time
	durLo   decimal.Decimal
	durHi   decimal.Decimal
	textOp  textCriterion
}

type textMatchMode uint8

const (
	textModeWordStart textMatchMode = iota
	textModeWholeWord
	textModeExactField
	textModeRange
	textModeCompare
	textModeRelaxed
)

type textToken struct {
	folded       string
	hasWildcard  bool
	anchoredEnd  bool
	quoted       bool
	hasPunct     bool
	isLiteralPct bool
}

type textCriterion struct {
	mode    textMatchMode
	cmp     cmpKind
	raw     string
	pattern string
	loKey   string
	hiKey   string
	tokens  []textToken
}

type indexedFindField struct {
	field     schema.LayoutField
	canonical string
}

func (rc *recordCtx) buildFindFieldIndex() map[string]indexedFindField {
	idx := map[string]indexedFindField{}
	add := func(key string, f schema.LayoutField) {
		lk := strings.ToLower(strings.TrimSpace(key))
		if lk == "" {
			return
		}
		if _, exists := idx[lk]; !exists {
			idx[lk] = indexedFindField{field: f, canonical: f.DataAPIName()}
		}
	}
	for _, f := range rc.reqLayout.Fields {
		add(f.DataAPIName(), f)
		if !f.Related && rc.reqLayout.Occurrence != "" {
			add(rc.reqLayout.Occurrence+"::"+f.Column.Name, f)
		}
	}
	for _, p := range rc.reqLayout.Portals {
		for _, f := range p.Fields {
			add(f.DataAPIName(), f)
		}
	}
	return idx
}

func splitFindFieldKey(raw string) (string, int, bool) {
	if strings.HasSuffix(raw, ")") {
		if open := strings.LastIndexByte(raw, '('); open > 0 {
			inner := raw[open+1 : len(raw)-1]
			n, err := strconv.Atoi(inner)
			if err != nil || n < 1 || strconv.Itoa(n) != inner {
				return raw[:open], 0, false
			}
			return raw[:open], n, true
		}
	}
	if base, rep, ok := repetition.Split(raw); ok {
		return base, rep, true
	}
	return raw, 0, true
}

func (rc *recordCtx) parseFindRequests(ctx context.Context, body Value) ([]compiledFindRequest, *Error) {
	qv, ok := body.Get("query")
	if !ok || qv.Kind != KindArray || len(qv.Elems) == 0 {
		return nil, engineError("400")
	}

	fieldIdx := rc.buildFindFieldIndex()
	reqs := make([]compiledFindRequest, 0, len(qv.Elems))

	for _, elem := range qv.Elems {
		if elem.Kind != KindObject {
			return nil, engineError("508")
		}
		var req compiledFindRequest
		if ov, hasOmit := elem.Get("omit"); hasOmit {
			if ov.Kind != KindString {
				return nil, engineError("508")
			}
			switch strings.ToLower(strings.TrimSpace(ov.Text)) {
			case "true":
				req.omit = true
			case "false":
				req.omit = false
			default:
				return nil, engineError("508")
			}
		}

		for _, m := range elem.Members {
			if strings.EqualFold(m.Key, "omit") {
				continue
			}
			var rawCrit string
			switch m.Value.Kind {
			case KindString:
				rawCrit = m.Value.Text
			case KindNumber:
				rawCrit = m.Value.Text
			default:
				return nil, engineError("1708")
			}

			baseName, rep, repValid := splitFindFieldKey(m.Key)
			entry, found := fieldIdx[strings.ToLower(strings.TrimSpace(baseName))]
			if !found {
				return nil, engineError("102")
			}
			hidden, herr := rc.access.hides(ctx, entry.field)
			if herr != nil {
				return nil, engineError("-1")
			}
			if hidden {
				return nil, engineError("102")
			}
			if entry.field.Related {
				if err := rc.checkTableReadable(ctx, entry.field.TableName); err != nil {
					return nil, engineError("102")
				}
			}

			opts := entry.field.Column.Options()
			if !repValid || (rep > 0 && rep > max(opts.MaxRepeat, 1)) {
				return nil, engineError("102")
			}
			if opts.Global {
				return nil, engineError("960")
			}
			kind, _ := entry.field.Column.FieldKind()
			if kind == "summary" {
				return nil, engineError("201")
			}

			if rawCrit == "" {
				continue
			}

			op, err := compileFindCriterion(entry.field, rawCrit, rc.handler.now())
			if err != nil {
				return nil, err
			}
			req.criteria = append(req.criteria, compiledCriterion{
				field: entry.field,
				rep:   rep,
				raw:   rawCrit,
				op:    op,
			})
		}

		if len(req.criteria) == 0 {
			return nil, engineError("400")
		}
		reqs = append(reqs, req)
	}

	return reqs, nil
}

func (rc *recordCtx) compileFindMaps(ctx context.Context, layout *schema.ResolvedLayout, rawMaps []map[string]string) ([]compiledFindRequest, *Error) {
	if err := rc.ensureCatalog(ctx); err != nil {
		return nil, engineError("-1")
	}
	fieldIdx := map[string]indexedFindField{}
	add := func(k string, f schema.LayoutField) {
		lk := strings.ToLower(strings.TrimSpace(k))
		if lk != "" {
			if _, exists := fieldIdx[lk]; !exists {
				fieldIdx[lk] = indexedFindField{field: f, canonical: f.DataAPIName()}
			}
		}
	}
	for _, f := range layout.Fields {
		add(f.DataAPIName(), f)
		if !f.Related && layout.Occurrence != "" {
			add(layout.Occurrence+"::"+f.Column.Name, f)
		}
	}
	if tbl := rc.tableMeta[strings.ToLower(layout.Table)]; tbl != nil {
		for _, c := range tbl.Columns {
			lf := schema.LayoutField{
				OccurrenceName: layout.Occurrence,
				TableName:      tbl.Name,
				Column:         c,
			}
			name := c.DisplayName
			if name == "" {
				name = c.Name
			}
			add(name, lf)
			add(c.Name, lf)
			if layout.Occurrence != "" {
				add(layout.Occurrence+"::"+name, lf)
				add(layout.Occurrence+"::"+c.Name, lf)
			}
		}
	}

	reqs := make([]compiledFindRequest, 0, len(rawMaps))
	for _, m := range rawMaps {
		var req compiledFindRequest
		if ov, hasOmit := m["omit"]; hasOmit {
			req.omit = strings.EqualFold(strings.TrimSpace(ov), "true")
		}
		for k, rawCrit := range m {
			if strings.EqualFold(k, "omit") || rawCrit == "" {
				continue
			}
			baseName, rep, repValid := splitFindFieldKey(k)
			entry, found := fieldIdx[strings.ToLower(strings.TrimSpace(baseName))]
			if !found {
				return nil, engineError("102")
			}
			if !repValid {
				return nil, engineError("102")
			}
			op, err := compileFindCriterion(entry.field, rawCrit, rc.handler.now())
			if err != nil {
				return nil, err
			}
			req.criteria = append(req.criteria, compiledCriterion{
				field: entry.field,
				rep:   rep,
				raw:   rawCrit,
				op:    op,
			})
		}
		if len(req.criteria) == 0 {
			return nil, engineError("400")
		}
		reqs = append(reqs, req)
	}
	return reqs, nil
}

func compileFindCriterion(f schema.LayoutField, crit string, now time.Time) (findOp, *Error) {
	opts := f.Column.Options()
	_, result := f.Column.FieldKind()
	trimmed := strings.TrimSpace(crit)

	switch trimmed {
	case "=", "==":
		return findOp{kind: opEmpty}, nil
	case "!":
		return findOp{kind: opDuplicates}, nil
	case "?":
		return findOp{kind: opInvalid}, nil
	case "*":
		if result == "number" && opts.Numeric {
			return findOp{}, engineError("502")
		}
		return findOp{kind: opAnyNonEmpty}, nil
	}

	switch result {
	case "number":
		if op, ok := parseNumericCriterion(trimmed); ok {
			return op, nil
		}
		if opts.Numeric {
			return findOp{}, engineError("502")
		}
		return findOp{kind: opText, textOp: compileTextCriterion(crit)}, nil
	case "date":
		return parseDateCriterion(trimmed, now)
	case "time":
		return parseTimeCriterion(trimmed)
	case "timeStamp":
		return parseTimestampCriterion(trimmed, now)
	default:
		return findOp{kind: opText, textOp: compileTextCriterion(crit)}, nil
	}
}

func splitRangeSeparator(s string) (string, string, bool) {
	if idx := strings.Index(s, "..."); idx >= 0 {
		return s[:idx], s[idx+3:], true
	}
	if idx := strings.Index(s, ".."); idx >= 0 {
		return s[:idx], s[idx+2:], true
	}
	return "", "", false
}

func stripComparisonPrefix(s string) (cmpKind, string, bool) {
	for _, pref := range []struct {
		sym string
		cmp cmpKind
	}{
		{"<=", cmpLE},
		{"≤", cmpLE},
		{">=", cmpGE},
		{"≥", cmpGE},
		{"<", cmpLT},
		{">", cmpGT},
		{"==", cmpExact},
		{"=", cmpExact},
	} {
		if rest, ok := strings.CutPrefix(s, pref.sym); ok {
			return pref.cmp, strings.TrimSpace(rest), true
		}
	}
	return cmpExact, s, false
}

func parseNumericCriterion(s string) (findOp, bool) {
	if strings.HasPrefix(s, "≠") {
		return findOp{}, false
	}
	if loStr, hiStr, isRange := splitRangeSeparator(s); isRange {
		op := findOp{kind: opNumber, cmp: cmpRange}
		if loStr = strings.TrimSpace(loStr); loStr != "" {
			d, err := decimal.NewFromString(loStr)
			if err != nil {
				return findOp{}, false
			}
			op.numLo, op.hasLo = d, true
		}
		if hiStr = strings.TrimSpace(hiStr); hiStr != "" {
			d, err := decimal.NewFromString(hiStr)
			if err != nil {
				return findOp{}, false
			}
			op.numHi, op.hasHi = d, true
		}
		if !op.hasLo && !op.hasHi {
			return findOp{}, false
		}
		return op, true
	}
	cmp, rest, _ := stripComparisonPrefix(s)
	d, err := decimal.NewFromString(rest)
	if err != nil {
		return findOp{}, false
	}
	return findOp{kind: opNumber, cmp: cmp, numLo: d, numHi: d, hasLo: true, hasHi: true}, true
}

var (
	reFMYear      = regexp.MustCompile(`^\d{4}$`)
	reFMMonthYear = regexp.MustCompile(`^(\d{1,2})/(\d{4})$`)
	reFMDate      = regexp.MustCompile(`^(\d{1,2})/(\d{1,2})/(\d{4})$`)
	reFMDateTime  = regexp.MustCompile(`^(//|\d{4}|\d{1,2}/\d{4}|\d{1,2}/\d{1,2}/\d{4})(?:\s+(.+))?$`)
)

func parseFMDateSpan(s string, now time.Time) (time.Time, time.Time, bool) {
	s = strings.TrimSpace(s)
	if s == "//" {
		u := now.UTC()
		from := time.Date(u.Year(), u.Month(), u.Day(), 0, 0, 0, 0, time.UTC)
		return from, from.AddDate(0, 0, 1), true
	}
	if reFMYear.MatchString(s) {
		y, err := strconv.Atoi(s)
		if err != nil || y < 1 || y > 4000 {
			return time.Time{}, time.Time{}, false
		}
		from := time.Date(y, time.January, 1, 0, 0, 0, 0, time.UTC)
		return from, from.AddDate(1, 0, 0), true
	}
	if m := reFMMonthYear.FindStringSubmatch(s); m != nil {
		mo, _ := strconv.Atoi(m[1])
		y, _ := strconv.Atoi(m[2])
		if y < 1 || y > 4000 || mo < 1 || mo > 12 {
			return time.Time{}, time.Time{}, false
		}
		from := time.Date(y, time.Month(mo), 1, 0, 0, 0, 0, time.UTC)
		return from, from.AddDate(0, 1, 0), true
	}
	if m := reFMDate.FindStringSubmatch(s); m != nil {
		mo, _ := strconv.Atoi(m[1])
		d, _ := strconv.Atoi(m[2])
		y, _ := strconv.Atoi(m[3])
		if y < 1 || y > 4000 || mo < 1 || mo > 12 || d < 1 || d > 31 {
			return time.Time{}, time.Time{}, false
		}
		from := time.Date(y, time.Month(mo), d, 0, 0, 0, 0, time.UTC)
		if from.Year() != y || int(from.Month()) != mo || from.Day() != d {
			return time.Time{}, time.Time{}, false
		}
		return from, from.AddDate(0, 0, 1), true
	}
	return time.Time{}, time.Time{}, false
}

func parseDateCriterion(s string, now time.Time) (findOp, *Error) {
	if loStr, hiStr, isRange := splitRangeSeparator(s); isRange {
		op := findOp{kind: opDate, cmp: cmpRange}
		if loStr = strings.TrimSpace(loStr); loStr != "" {
			from, _, ok := parseFMDateSpan(loStr, now)
			if !ok {
				return findOp{}, engineError("500")
			}
			op.timeLo, op.hasLo = from, true
		}
		if hiStr = strings.TrimSpace(hiStr); hiStr != "" {
			_, to, ok := parseFMDateSpan(hiStr, now)
			if !ok {
				return findOp{}, engineError("500")
			}
			op.timeHi, op.hasHi = to, true
		}
		if !op.hasLo && !op.hasHi {
			return findOp{}, engineError("500")
		}
		return op, nil
	}
	cmp, rest, _ := stripComparisonPrefix(s)
	from, to, ok := parseFMDateSpan(rest, now)
	if !ok {
		return findOp{}, engineError("500")
	}
	return findOp{kind: opDate, cmp: cmp, timeLo: from, timeHi: to, hasLo: true, hasHi: true}, nil
}

func parseFMDurationSpan(s string) (decimal.Decimal, decimal.Decimal, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return decimal.Zero, decimal.Zero, false
	}
	if strings.Contains(s, ":") {
		secs, ok := parseDurationText(s)
		if !ok {
			return decimal.Zero, decimal.Zero, false
		}
		if strings.Count(s, ":") == 1 {
			return secs, secs.Add(decimal.NewFromInt(60)), true
		}
		return secs, secs, true
	}
	if d, err := decimal.NewFromString(s); err == nil {
		return d, d, true
	}
	return decimal.Zero, decimal.Zero, false
}

func parseTimeCriterion(s string) (findOp, *Error) {
	if loStr, hiStr, isRange := splitRangeSeparator(s); isRange {
		op := findOp{kind: opTime, cmp: cmpRange}
		if loStr = strings.TrimSpace(loStr); loStr != "" {
			lo, _, ok := parseFMDurationSpan(loStr)
			if !ok {
				return findOp{}, engineError("508")
			}
			op.durLo, op.hasLo = lo, true
		}
		if hiStr = strings.TrimSpace(hiStr); hiStr != "" {
			_, hi, ok := parseFMDurationSpan(hiStr)
			if !ok {
				return findOp{}, engineError("508")
			}
			op.durHi, op.hasHi = hi, true
		}
		if !op.hasLo && !op.hasHi {
			return findOp{}, engineError("508")
		}
		return op, nil
	}
	cmp, rest, _ := stripComparisonPrefix(s)
	lo, hi, ok := parseFMDurationSpan(rest)
	if !ok {
		return findOp{}, engineError("508")
	}
	return findOp{kind: opTime, cmp: cmp, durLo: lo, durHi: hi, hasLo: true, hasHi: true}, nil
}

func parseFMTimestampSpan(s string, now time.Time) (time.Time, time.Time, bool) {
	m := reFMDateTime.FindStringSubmatch(strings.TrimSpace(s))
	if m == nil {
		return time.Time{}, time.Time{}, false
	}
	from, to, ok := parseFMDateSpan(m[1], now)
	if !ok {
		return time.Time{}, time.Time{}, false
	}
	if strings.TrimSpace(m[2]) == "" {
		return from, to, true
	}
	// Exact timestamp requires single calendar day + clock time.
	if to.Sub(from) != 24*time.Hour {
		return time.Time{}, time.Time{}, false
	}
	tpart := strings.TrimSpace(m[2])
	secs, ok := parseDurationText(tpart)
	if !ok || secs.IsNegative() || secs.GreaterThanOrEqual(decimal.NewFromInt(86400)) {
		return time.Time{}, time.Time{}, false
	}
	ns := secs.Mul(decimal.New(1, 9)).IntPart()
	inst := from.Add(time.Duration(ns))
	if strings.Count(tpart, ":") == 1 {
		return inst, inst.Add(time.Minute), true
	}
	return inst, inst.Add(time.Nanosecond), true
}

func parseTimestampCriterion(s string, now time.Time) (findOp, *Error) {
	if loStr, hiStr, isRange := splitRangeSeparator(s); isRange {
		op := findOp{kind: opTimestamp, cmp: cmpRange}
		if loStr = strings.TrimSpace(loStr); loStr != "" {
			from, _, ok := parseFMTimestampSpan(loStr, now)
			if !ok {
				return findOp{}, engineError("500")
			}
			op.timeLo, op.hasLo = from, true
		}
		if hiStr = strings.TrimSpace(hiStr); hiStr != "" {
			_, to, ok := parseFMTimestampSpan(hiStr, now)
			if !ok {
				return findOp{}, engineError("500")
			}
			op.timeHi, op.hasHi = to, true
		}
		if !op.hasLo && !op.hasHi {
			return findOp{}, engineError("500")
		}
		return op, nil
	}
	cmp, rest, _ := stripComparisonPrefix(s)
	from, to, ok := parseFMTimestampSpan(rest, now)
	if !ok {
		return findOp{}, engineError("500")
	}
	return findOp{kind: opTimestamp, cmp: cmp, timeLo: from, timeHi: to, hasLo: true, hasHi: true}, nil
}

// ------------------------------------------------------------ text criteria

func compileTextCriterion(crit string) textCriterion {
	if rest, ok := strings.CutPrefix(crit, "=="); ok {
		return textCriterion{
			mode:    textModeExactField,
			raw:     rest,
			pattern: foldFindPattern(rest),
		}
	}
	if rest, ok := strings.CutPrefix(crit, "~"); ok {
		return textCriterion{
			mode:   textModeRelaxed,
			raw:    rest,
			tokens: tokenizeTextQuery(foldRelaxed(rest), true),
		}
	}
	if rest, ok := strings.CutPrefix(crit, "="); ok {
		return textCriterion{
			mode:    textModeWholeWord,
			raw:     rest,
			pattern: foldFindPattern(stripSurroundingQuotes(rest)),
			tokens:  tokenizeTextQuery(rest, false),
		}
	}
	trimmed := strings.TrimSpace(crit)
	if !strings.ContainsAny(trimmed, `"\*@#`) {
		if lo, hi, ok := splitRangeSeparator(trimmed); ok && strings.TrimSpace(lo) != "" && strings.TrimSpace(hi) != "" {
			return textCriterion{
				mode:  textModeRange,
				loKey: fmFindWordPrimary(strings.TrimSpace(lo)),
				hiKey: fmFindWordPrimary(strings.TrimSpace(hi)),
			}
		}
		if cmp, rest, hasCmp := stripComparisonPrefix(trimmed); hasCmp && rest != "" {
			return textCriterion{
				mode:  textModeCompare,
				cmp:   cmp,
				loKey: fmFindWordPrimary(rest),
			}
		}
	}
	return textCriterion{
		mode:   textModeWordStart,
		raw:    crit,
		tokens: tokenizeTextQuery(crit, false),
	}
}

func stripSurroundingQuotes(s string) string {
	s = strings.TrimSpace(s)
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		return s[1 : len(s)-1]
	}
	return s
}

func tokenizeTextQuery(raw string, relaxed bool) []textToken {
	var tokens []textToken
	runes := []rune(raw)
	n := len(runes)
	i := 0
	fold := foldFindText
	if relaxed {
		fold = foldRelaxed
	}
	for i < n {
		for i < n && unicode.IsSpace(runes[i]) {
			i++
		}
		if i >= n {
			break
		}
		if runes[i] == '"' {
			i++
			var sb strings.Builder
			for i < n && runes[i] != '"' {
				if runes[i] == '\\' && i+1 < n {
					i++
				}
				sb.WriteRune(runes[i])
				i++
			}
			if i < n && runes[i] == '"' {
				i++
			}
			tokStr := fold(sb.String())
			if tokStr != "" {
				tokens = append(tokens, textToken{folded: tokStr, quoted: true})
			}
			continue
		}
		var sb strings.Builder
		hasWildcard := false
		hasPunct := false
		for i < n && !unicode.IsSpace(runes[i]) {
			r := runes[i]
			if r == '\\' && i+1 < n {
				escaped := runes[i+1]
				// Sentinel escapes won't trigger wildcards below; encode with control marker then fold.
				switch escaped {
				case '*', '@', '#':
					sb.WriteRune('\x00')
					sb.WriteRune(escaped)
				default:
					sb.WriteRune(escaped)
				}
				if !unicode.IsLetter(escaped) && !unicode.IsNumber(escaped) {
					hasPunct = true
				}
				i += 2
				continue
			}
			switch r {
			case '*', '@', '#':
				hasWildcard = true
				sb.WriteRune('\x01')
				sb.WriteRune(r)
			default:
				if !unicode.IsLetter(r) && !unicode.IsNumber(r) {
					hasPunct = true
				}
				sb.WriteRune(r)
			}
			i++
		}
		tokStr := foldWithWildcards(sb.String(), relaxed)
		if tokStr != "" {
			anchoredEnd := strings.HasSuffix(tokStr, "\x01*")
			tokens = append(tokens, textToken{
				folded:       tokStr,
				hasWildcard:  hasWildcard,
				anchoredEnd:  !anchoredEnd,
				hasPunct:     hasPunct,
				isLiteralPct: tokStr == "%",
			})
		}
	}
	return tokens
}

func foldWithWildcards(s string, relaxed bool) string {
	var b strings.Builder
	rs := []rune(s)
	for i := 0; i < len(rs); i++ {
		if rs[i] == '\x00' && i+1 < len(rs) {
			b.WriteRune('\x00')
			b.WriteRune(rs[i+1])
			i++
			continue
		}
		if rs[i] == '\x01' && i+1 < len(rs) {
			b.WriteRune('\x01')
			b.WriteRune(rs[i+1])
			i++
			continue
		}
		if relaxed {
			b.WriteString(foldRelaxed(string(rs[i])))
		} else {
			b.WriteString(foldFindText(string(rs[i])))
		}
	}
	return b.String()
}

func foldFindPattern(s string) string {
	var sb strings.Builder
	rs := []rune(s)
	for i := 0; i < len(rs); i++ {
		if rs[i] == '\\' && i+1 < len(rs) {
			sb.WriteRune('\x00')
			sb.WriteRune(rs[i+1])
			i++
			continue
		}
		switch rs[i] {
		case '*', '@', '#':
			sb.WriteRune('\x01')
			sb.WriteRune(rs[i])
		default:
			sb.WriteRune(rs[i])
		}
	}
	return foldWithWildcards(sb.String(), false)
}

func foldFindText(s string) string {
	var b strings.Builder
	for _, r := range norm.NFD.String(s) {
		if unicode.Is(unicode.Mn, r) {
			continue
		}
		r = unicode.ToLower(r)
		if r == 'ı' {
			r = 'i'
		}
		b.WriteRune(r)
	}
	return b.String()
}

func foldRelaxed(s string) string {
	var b strings.Builder
	for _, r := range norm.NFKC.String(foldFindText(s)) {
		// Map Katakana U+30A1..U+30F6 to Hiragana U+3041..U+3096 for Japanese kana-insensitive find.
		if r >= 0x30A1 && r <= 0x30F6 {
			r -= 0x60
		}
		b.WriteRune(r)
	}
	return b.String()
}

var fmFindWordKeys = map[rune]string{
	'ø': "o", 'đ': "d", 'ł': "l", 'ħ': "h", 'ŧ': "t", 'ı': "i",
	'æ': "a\uffff", 'œ': "o\uffff", 'ß': "s\uffff",
}

func fmFindWordPrimary(s string) string {
	var b strings.Builder
	for _, r := range norm.NFD.String(s) {
		if unicode.Is(unicode.Mn, r) {
			continue
		}
		r = unicode.ToLower(r)
		if k, ok := fmFindWordKeys[r]; ok {
			b.WriteString(k)
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

func isWordRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsNumber(r)
}

func isRangeTokenRune(r rune) bool {
	return isWordRune(r) || unicode.Is(unicode.So, r)
}

func extractFoldedWords(raw string, relaxed bool) []string {
	fold := foldFindText
	if relaxed {
		fold = foldRelaxed
	}
	s := fold(raw)
	var words []string
	var cur []rune
	prevClass := 0 // 1=Han, 2=Kana, 3=Other
	flush := func() {
		if len(cur) > 0 {
			words = append(words, string(cur))
			cur = cur[:0]
		}
	}
	for _, r := range s {
		if !isWordRune(r) {
			flush()
			prevClass = 0
			continue
		}
		if relaxed {
			cls := 3
			switch {
			case unicode.Is(unicode.Han, r):
				cls = 1
			case unicode.Is(unicode.Hiragana, r), unicode.Is(unicode.Katakana, r):
				cls = 2
			}
			if prevClass != 0 && cls != prevClass {
				flush()
			}
			prevClass = cls
		}
		cur = append(cur, r)
	}
	flush()
	return words
}

func extractRangeWords(raw string) []string {
	var words []string
	var cur strings.Builder
	rs := []rune(raw)
	for i, r := range rs {
		if isRangeTokenRune(r) {
			cur.WriteRune(r)
			continue
		}
		// UAX #29 MidLetter / MidNumLet ('.', '\''): stay inside a word when
		// flanked by letters/numbers (e.g. "S.A.", "A.Ş.", "O'Brien"),
		// while still splitting markup like "<b>Markup</b>".
		if (r == '.' || r == '\'') && cur.Len() > 0 && i+1 < len(rs) && isWordRune(rs[i-1]) && isWordRune(rs[i+1]) {
			cur.WriteRune(r)
			continue
		}
		if cur.Len() > 0 {
			words = append(words, fmFindWordPrimary(cur.String()))
			cur.Reset()
		}
	}
	if cur.Len() > 0 {
		words = append(words, fmFindWordPrimary(cur.String()))
	}
	return words
}

// matchWildcardPattern matches encoded pattern pat against target text runes.
// In pat: '\x00' precedes an escaped literal; '\x01' precedes '*', '@', or '#'.
// If prefixMode is true and pat ends with a literal/wildcard (without trailing *),
// it must match an entire word (handled via caller word vs full string).
func matchWildcard(pat string, text string) bool {
	type patAtom struct {
		kind byte // 0=lit, '*', '@', '#'
		lit  rune
	}
	var atoms []patAtom
	pr := []rune(pat)
	for i := 0; i < len(pr); i++ {
		if pr[i] == '\x00' && i+1 < len(pr) {
			atoms = append(atoms, patAtom{kind: 0, lit: pr[i+1]})
			i++
			continue
		}
		if pr[i] == '\x01' && i+1 < len(pr) {
			atoms = append(atoms, patAtom{kind: byte(pr[i+1])})
			i++
			continue
		}
		atoms = append(atoms, patAtom{kind: 0, lit: pr[i]})
	}

	tr := []rune(text)
	ai, ti := 0, 0
	starIdx, matchIdx := -1, 0
	for ti < len(tr) {
		if ai < len(atoms) {
			a := atoms[ai]
			switch a.kind {
			case '*':
				starIdx = ai
				matchIdx = ti
				ai++
				continue
			case '@':
				ai++
				ti++
				continue
			case '#':
				if tr[ti] >= '0' && tr[ti] <= '9' {
					ai++
					ti++
					continue
				}
			default:
				if tr[ti] == a.lit {
					ai++
					ti++
					continue
				}
			}
		}
		if starIdx != -1 {
			ai = starIdx + 1
			matchIdx++
			ti = matchIdx
			continue
		}
		return false
	}
	for ai < len(atoms) && atoms[ai].kind == '*' {
		ai++
	}
	return ai == len(atoms)
}

func stripPatternMarkers(pat string) string {
	var sb strings.Builder
	rs := []rune(pat)
	for i := 0; i < len(rs); i++ {
		if (rs[i] == '\x00' || rs[i] == '\x01') && i+1 < len(rs) {
			sb.WriteRune(rs[i+1])
			i++
			continue
		}
		sb.WriteRune(rs[i])
	}
	return sb.String()
}

func (tc textCriterion) matches(raw string) bool {
	if raw == "" {
		return false
	}
	switch tc.mode {
	case textModeExactField:
		return matchWildcard(tc.pattern, foldFindText(raw))

	case textModeRange:
		for _, w := range extractRangeWords(raw) {
			if strings.Compare(w, tc.loKey) >= 0 && strings.Compare(w, tc.hiKey) <= 0 {
				return true
			}
		}
		return false

	case textModeCompare:
		for _, w := range extractRangeWords(raw) {
			c := strings.Compare(w, tc.loKey)
			switch tc.cmp {
			case cmpLT:
				if c < 0 {
					return true
				}
			case cmpLE:
				if c <= 0 {
					return true
				}
			case cmpGT:
				if c > 0 {
					return true
				}
			case cmpGE:
				if c >= 0 {
					return true
				}
			case cmpExact:
				if c == 0 {
					return true
				}
			}
		}
		return false

	case textModeWholeWord:
		words := extractFoldedWords(raw, false)
		if len(tc.tokens) == 0 {
			return false
		}
		// Single quoted phrase after "=" matches full phrase normalized to single spaces or full folded value.
		if len(tc.tokens) == 1 && tc.tokens[0].quoted {
			phraseWords := extractFoldedWords(tc.tokens[0].folded, false)
			if len(phraseWords) == 0 {
				return strings.Contains(foldFindText(raw), tc.tokens[0].folded)
			}
			return matchConsecutiveWords(words, phraseWords, false)
		}
		foldedFull := foldFindText(raw)
		for _, tok := range tc.tokens {
			if tok.hasWildcard {
				matched := false
				for _, w := range words {
					if matchWildcard(tok.folded, w) {
						matched = true
						break
					}
				}
				if !matched && tok.hasPunct && matchWildcard(tok.folded, foldedFull) {
					matched = true
				}
				if !matched {
					return false
				}
				continue
			}
			plain := stripPatternMarkers(tok.folded)
			matched := false
			for _, w := range words {
				if w == plain {
					matched = true
					break
				}
			}
			if !matched {
				return false
			}
		}
		return true

	case textModeRelaxed:
		words := extractFoldedWords(raw, true)
		if len(tc.tokens) == 0 {
			return false
		}
		for _, tok := range tc.tokens {
			if !matchWordToken(words, foldRelaxed(raw), tok) {
				return false
			}
		}
		return true

	default: // textModeWordStart
		words := extractFoldedWords(raw, false)
		foldedFull := foldFindText(raw)
		if len(tc.tokens) == 0 {
			return false
		}
		for _, tok := range tc.tokens {
			if !matchWordToken(words, foldedFull, tok) {
				return false
			}
		}
		return true
	}
}

func matchWordToken(words []string, foldedFull string, tok textToken) bool {
	if tok.quoted {
		sub := tok.folded
		idx := 0
		for {
			pos := strings.Index(foldedFull[idx:], sub)
			if pos < 0 {
				return false
			}
			abs := idx + pos
			if abs == 0 {
				return true
			}
			// Must align at a word/separator boundary.
			rPrev := rune(foldedFull[abs-1])
			if abs > 0 {
				prevRunes := []rune(foldedFull[:abs])
				rPrev = prevRunes[len(prevRunes)-1]
			}
			if !isWordRune(rPrev) {
				return true
			}
			idx = abs + 1
		}
	}
	if tok.hasWildcard {
		for _, w := range words {
			if matchWildcard(tok.folded, w) {
				return true
			}
		}
		if tok.hasPunct && matchWildcard(tok.folded, foldedFull) {
			return true
		}
		return false
	}
	plain := stripPatternMarkers(tok.folded)
	if !tok.hasPunct {
		for _, w := range words {
			if strings.HasPrefix(w, plain) {
				return true
			}
		}
		return false
	}
	// Literal token containing punctuation (e.g. "first+tag", "%", "\*"):
	// match at start of string or directly after whitespace/non-word separator,
	// with whitespace/end after if it ends with non-word punctuation like "%".
	idx := 0
	for {
		pos := strings.Index(foldedFull[idx:], plain)
		if pos < 0 {
			return false
		}
		abs := idx + pos
		leftOK := abs == 0
		if !leftOK {
			prevRunes := []rune(foldedFull[:abs])
			leftOK = !isWordRune(prevRunes[len(prevRunes)-1])
		}
		if leftOK {
			return true
		}
		idx = abs + 1
	}
}

func matchConsecutiveWords(haystack, needle []string, prefixLast bool) bool {
	if len(needle) == 0 || len(needle) > len(haystack) {
		return false
	}
	for i := 0; i <= len(haystack)-len(needle); i++ {
		ok := true
		for j := 0; j < len(needle); j++ {
			if j == len(needle)-1 && prefixLast {
				if !strings.HasPrefix(haystack[i+j], needle[j]) {
					ok = false
					break
				}
			} else if haystack[i+j] != needle[j] {
				ok = false
				break
			}
		}
		if ok {
			return true
		}
	}
	return false
}

// ------------------------------------------------------------ evaluation engine

func (rc *recordCtx) executeFindRequests(
	ctx context.Context,
	ds *tableDataset,
	reqs []compiledFindRequest,
) ([]map[string]interface{}, *Error) {
	if len(ds.rows) == 0 {
		return nil, nil
	}

	// Preload related rows and duplicate frequency tables for all criteria fields.
	relCache := map[string]map[string][]map[string]interface{}{} // occName -> parentID -> relRows
	calcCache := map[string]map[string]any{}                     // table\0col\0rep -> rowID -> value
	dupMaps := map[string]map[string]int{}                       // fieldKey -> normKey -> count

	loadRelated := func(f schema.LayoutField) error {
		if _, ok := relCache[f.OccurrenceName]; ok {
			return nil
		}
		path, err := rc.bfsOccurrencePath(ctx, rc.reqLayout.Occurrence, f.OccurrenceName)
		if err != nil {
			relCache[f.OccurrenceName] = map[string][]map[string]interface{}{}
			return nil
		}
		m := make(map[string][]map[string]interface{}, len(ds.rows))
		var allRel []map[string]interface{}
		for _, r := range ds.rows {
			pid := fmt.Sprint(r["id"])
			loaded, _, rerr := rc.reader.RelatedAlong(ctx, rc.reqLayout.Table, rc.reqLayout.Occurrence, path, pid, nil)
			if rerr == nil && len(loaded) > 0 {
				m[pid] = loaded
				allRel = append(allRel, loaded...)
			}
		}
		if len(allRel) > 0 {
			_ = rc.reader.AttachSourceText(ctx, f.TableName, allRel)
		}
		relCache[f.OccurrenceName] = m
		return nil
	}

	getCalcValue := func(f schema.LayoutField, rep int, row map[string]interface{}) (any, bool) {
		key := fmt.Sprintf("%s\x00%s\x00%d", f.TableName, f.Column.Name, rep)
		rowID := fmt.Sprint(row["id"])
		if m, ok := calcCache[key]; ok {
			v, exists := m[rowID]
			return v, exists
		}
		// Initialize map for this calculation column/rep.
		m := make(map[string]any, len(ds.rows))
		calcCache[key] = m

		if f.Column.CalculationFormula == nil {
			return nil, false
		}
		spec := data.ReadStoredCalculation(*f.Column.CalculationFormula)
		// Only pre-evaluate unstored calculations on demand; stored calcs are in row + sourcetext.
		if spec.Stored != nil && *spec.Stored {
			for _, r := range ds.rows {
				rid := fmt.Sprint(r["id"])
				if val, has := rc.evaluateLayoutCalc(ctx, f, rep, r); has {
					m[rid] = val
				}
			}
			v, exists := m[rowID]
			return v, exists
		}

		// Local unstored calcs first.
		localOK := true
		for _, r := range ds.rows {
			rid := fmt.Sprint(r["id"])
			val, has := rc.evaluateLayoutCalc(ctx, f, rep, r)
			if !has {
				localOK = false
				break
			}
			m[rid] = val
		}
		if !localOK {
			ids := make([]string, len(ds.rows))
			for i, r := range ds.rows {
				ids[i] = fmt.Sprint(r["id"])
			}
			evals, err := rc.reader.EvaluateExpressionsForRecords(
				ctx, f.TableName, rc.reqLayout.Occurrence, ids, []string{spec.Formula}, spec.ResultType, data.EvaluationEnv{},
			)
			if err == nil && len(evals) == len(ds.rows) {
				for i, r := range ds.rows {
					rid := fmt.Sprint(r["id"])
					if len(evals[i]) == 1 && evals[i][0].Err == nil && evals[i][0].Evaluation != nil {
						ev := evals[i][0].Evaluation
						if ev.Value != nil {
							m[rid] = ev.Value
						} else if ev.Text != "" {
							m[rid] = ev.Text
						}
					}
				}
			}
		}
		v, exists := m[rowID]
		return v, exists
	}

	cellValue := func(f schema.LayoutField, rep int, row map[string]interface{}) (any, string, bool) {
		kind, _ := f.Column.FieldKind()
		repKey := repetition.Key(f.Column.Name, rep)
		rawVal := row[repKey]
		texts, _ := row[sourcetext.Key].(map[string]string)
		srcText := texts[repKey]
		if kind == "calculation" {
			unstored := false
			if f.Column.CalculationFormula != nil {
				if st := data.ReadStoredCalculation(*f.Column.CalculationFormula).Stored; st != nil && !*st {
					unstored = true
				}
			}
			if (rawVal == nil && srcText == "") || unstored {
				if cv, ok := rc.evaluateLayoutCalc(ctx, f, rep, row); ok {
					return cv, "", true
				}
				if rawVal == nil && srcText == "" {
					if cv, ok := getCalcValue(f, rep, row); ok {
						return cv, "", true
					}
				}
			}
		}
		return rawVal, srcText, false
	}

	ensureDuplicatesMap := func(f schema.LayoutField, rep int) map[string]int {
		key := fmt.Sprintf("%s\x00%s\x00%d", f.OccurrenceName, f.Column.Name, rep)
		if m, ok := dupMaps[key]; ok {
			return m
		}
		m := map[string]int{}
		var rowsToScan []map[string]interface{}
		if !f.Related {
			rowsToScan = ds.rows
		} else {
			seenRel := map[string]bool{}
			for _, list := range relCache[f.OccurrenceName] {
				for _, rr := range list {
					rid := fmt.Sprint(rr["id"])
					if !seenRel[rid] {
						seenRel[rid] = true
						rowsToScan = append(rowsToScan, rr)
					}
				}
			}
		}
		maxRep := max(f.Column.Options().MaxRepeat, 1)
		startRep, endRep := 1, maxRep
		if rep > 0 {
			startRep, endRep = rep, rep
		}
		for _, r := range rowsToScan {
			// A single record only contributes unique keys within itself, or per repetition?
			// FileMaker indexes values per field across records.
			for rp := startRep; rp <= endRep; rp++ {
				rv, st, _ := cellValue(f, rp, r)
				if nk, ok := normalizedDupKey(f, rv, st); ok {
					m[nk]++
				}
			}
		}
		dupMaps[key] = m
		return m
	}

	for _, req := range reqs {
		for _, c := range req.criteria {
			if c.field.Related {
				_ = loadRelated(c.field)
			}
		}
	}
	for _, req := range reqs {
		for _, c := range req.criteria {
			if c.op.kind == opDuplicates {
				ensureDuplicatesMap(c.field, c.rep)
			}
		}
	}

	matchesCell := func(c compiledCriterion, rep int, row map[string]interface{}) bool {
		rv, st, fromCalc := cellValue(c.field, rep, row)
		_, result := c.field.Column.FieldKind()
		if fromCalc {
			st = ""
		}
		if c.op.kind == opDuplicates {
			nk, ok := normalizedDupKey(c.field, rv, st)
			if !ok {
				return false
			}
			m := ensureDuplicatesMap(c.field, c.rep)
			return m[nk] > 1
		}
		return evalCellOp(c.op, result, rv, st)
	}

	matchesCriterion := func(c compiledCriterion, row map[string]interface{}) bool {
		maxRep := max(c.field.Column.Options().MaxRepeat, 1)
		if c.rep > 0 {
			return matchesCell(c, c.rep, row)
		}
		if c.op.kind == opEmpty {
			for rp := 1; rp <= maxRep; rp++ {
				rv, st, fromCalc := cellValue(c.field, rp, row)
				if fromCalc {
					st = ""
				}
				if !isCellEmpty(rv, st) {
					return false
				}
			}
			return true
		}
		for rp := 1; rp <= maxRep; rp++ {
			if matchesCell(c, rp, row) {
				return true
			}
		}
		return false
	}

	matchesRow := func(row map[string]interface{}, req compiledFindRequest) bool {
		pid := fmt.Sprint(row["id"])
		var relByOcc map[string][]compiledCriterion
		for _, c := range req.criteria {
			if !c.field.Related {
				if !matchesCriterion(c, row) {
					return false
				}
			} else {
				if relByOcc == nil {
					relByOcc = map[string][]compiledCriterion{}
				}
				relByOcc[c.field.OccurrenceName] = append(relByOcc[c.field.OccurrenceName], c)
			}
		}
		for occName, critList := range relByOcc {
			candidates := relCache[occName][pid]
			occMatched := false
			for _, rr := range candidates {
				allOK := true
				for _, c := range critList {
					if !matchesCriterion(c, rr) {
						allOK = false
						break
					}
				}
				if allOK {
					occMatched = true
					break
				}
			}
			if !occMatched {
				return false
			}
		}
		return true
	}

	selected := make([]bool, len(ds.rows))
	if reqs[0].omit {
		for i := range selected {
			selected[i] = true
		}
	}
	for _, req := range reqs {
		for i, row := range ds.rows {
			if req.omit && !selected[i] {
				continue
			}
			if !req.omit && selected[i] {
				continue
			}
			if matchesRow(row, req) {
				selected[i] = !req.omit
			}
		}
	}

	var out []map[string]interface{}
	for i, row := range ds.rows {
		if selected[i] {
			out = append(out, row)
		}
	}
	return out, nil
}

func isCellEmpty(rv any, st string) bool {
	if st != "" {
		return false
	}
	if rv == nil {
		return true
	}
	if s, ok := rv.(string); ok {
		return s == ""
	}
	return false
}

func cellText(rv any, st string, result string) string {
	if st != "" {
		return st
	}
	if rv == nil {
		return ""
	}
	switch result {
	case "date":
		return formatDateValue(rv, 0)
	case "time":
		return formatTimeValue(rv)
	case "timeStamp":
		return formatTimestampValue(rv, 0)
	case "number":
		switch x := rv.(type) {
		case decimal.Decimal:
			return dbal.TrimNumericText(x.String())
		case string:
			return x
		default:
			return fmt.Sprint(formatNumberValue(rv))
		}
	default:
		return formatTextValue(rv)
	}
}

func cellDecimal(rv any, st string) (decimal.Decimal, bool) {
	if st != "" {
		if d, err := decimal.NewFromString(strings.TrimSpace(st)); err == nil {
			return d, true
		}
	}
	if rv == nil {
		return decimal.Zero, false
	}
	switch x := rv.(type) {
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

func cellDateDay(rv any, st string) (time.Time, bool) {
	if y, m, d, ok := parseAnyDate(formatDateValue(rv, 2)); ok {
		return time.Date(y, time.Month(m), d, 0, 0, 0, 0, time.UTC), true
	}
	if y, m, d, ok := parseAnyDate(st); ok {
		return time.Date(y, time.Month(m), d, 0, 0, 0, 0, time.UTC), true
	}
	return time.Time{}, false
}

func cellDuration(rv any, st string) (decimal.Decimal, bool) {
	if st != "" {
		if d, ok := parseDurationText(st); ok {
			return d, true
		}
	}
	if rv == nil {
		return decimal.Zero, false
	}
	if d, ok := parseDurationText(formatTimeValue(rv)); ok {
		return d, true
	}
	return decimal.Zero, false
}

func cellTimestampInstant(rv any, st string) (time.Time, bool) {
	if rv != nil {
		if t, err := parseTimestampString(formatTimestampValue(rv, 2)); err == nil {
			return t, true
		}
	}
	if st != "" {
		if t, err := parseTimestampString(st); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

func normalizedDupKey(f schema.LayoutField, rv any, st string) (string, bool) {
	if isCellEmpty(rv, st) {
		return "", false
	}
	_, result := f.Column.FieldKind()
	switch result {
	case "number":
		if d, ok := cellDecimal(rv, st); ok {
			return "n:" + d.String(), true
		}
		return "t:" + foldFindText(cellText(rv, st, "text")), true
	case "date":
		if tm, ok := cellDateDay(rv, st); ok {
			return "d:" + tm.Format("2006-01-02"), true
		}
		return "", false
	case "time":
		if d, ok := cellDuration(rv, st); ok {
			return "m:" + d.String(), true
		}
		return "", false
	case "timeStamp":
		if tm, ok := cellTimestampInstant(rv, st); ok {
			return "s:" + tm.UTC().Format(time.RFC3339Nano), true
		}
		return "", false
	default:
		k := foldFindText(cellText(rv, st, "text"))
		if k == "" {
			return "", false
		}
		return "t:" + k, true
	}
}

func hasASCIIDigit(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= '0' && s[i] <= '9' {
			return true
		}
	}
	return false
}

func evalCellOp(op findOp, result string, rv any, st string) bool {
	empty := isCellEmpty(rv, st)
	switch op.kind {
	case opEmpty:
		return empty
	case opAnyNonEmpty:
		return !empty
	case opInvalid:
		if empty {
			return false
		}
		switch result {
		case "number":
			txt := st
			if txt == "" && rv != nil {
				txt = formatTextValue(rv)
			}
			return !hasASCIIDigit(txt)
		case "date":
			_, ok := cellDateDay(rv, st)
			return !ok
		case "time":
			_, ok := cellDuration(rv, st)
			return !ok
		case "timeStamp":
			_, ok := cellTimestampInstant(rv, st)
			return !ok
		default:
			return false
		}
	case opNumber:
		d, ok := cellDecimal(rv, st)
		if !ok {
			return false
		}
		switch op.cmp {
		case cmpRange:
			if op.hasLo && d.LessThan(op.numLo) {
				return false
			}
			if op.hasHi && d.GreaterThan(op.numHi) {
				return false
			}
			return true
		case cmpExact:
			return d.Equal(op.numLo)
		case cmpLT:
			return d.LessThan(op.numLo)
		case cmpLE:
			return d.LessThanOrEqual(op.numLo)
		case cmpGT:
			return d.GreaterThan(op.numLo)
		case cmpGE:
			return d.GreaterThanOrEqual(op.numLo)
		}
	case opDate:
		tm, ok := cellDateDay(rv, st)
		if !ok {
			return false
		}
		switch op.cmp {
		case cmpRange:
			if op.hasLo && tm.Before(op.timeLo) {
				return false
			}
			if op.hasHi && !tm.Before(op.timeHi) {
				return false
			}
			return true
		case cmpExact:
			return !tm.Before(op.timeLo) && tm.Before(op.timeHi)
		case cmpLT:
			return tm.Before(op.timeLo)
		case cmpLE:
			return tm.Before(op.timeHi)
		case cmpGT:
			return !tm.Before(op.timeHi)
		case cmpGE:
			return !tm.Before(op.timeLo)
		}
	case opTime:
		d, ok := cellDuration(rv, st)
		if !ok {
			return false
		}
		switch op.cmp {
		case cmpRange:
			if op.hasLo && d.LessThan(op.durLo) {
				return false
			}
			if op.hasHi {
				// Minute-precision upper bound H:MM includes [lo, lo+60s).
				if op.durLo.Equal(op.durHi) || op.durHi.Sub(op.durLo).Equal(decimal.Zero) {
					return d.LessThanOrEqual(op.durHi)
				}
				return d.LessThanOrEqual(op.durHi)
			}
			return true
		case cmpExact:
			if op.durLo.Equal(op.durHi) {
				return d.Equal(op.durLo)
			}
			return !d.LessThan(op.durLo) && d.LessThan(op.durHi)
		case cmpLT:
			return d.LessThan(op.durLo)
		case cmpLE:
			return d.LessThanOrEqual(op.durHi)
		case cmpGT:
			return d.GreaterThan(op.durHi)
		case cmpGE:
			return !d.LessThan(op.durLo)
		}
	case opTimestamp:
		tm, ok := cellTimestampInstant(rv, st)
		if !ok {
			return false
		}
		switch op.cmp {
		case cmpRange:
			if op.hasLo && tm.Before(op.timeLo) {
				return false
			}
			if op.hasHi && !tm.Before(op.timeHi) {
				return false
			}
			return true
		case cmpExact:
			return !tm.Before(op.timeLo) && tm.Before(op.timeHi)
		case cmpLT:
			return tm.Before(op.timeLo)
		case cmpLE:
			return tm.Before(op.timeHi)
		case cmpGT:
			return !tm.Before(op.timeHi)
		case cmpGE:
			return !tm.Before(op.timeLo)
		}
	case opText:
		return op.textOp.matches(cellText(rv, st, result))
	}
	return false
}
