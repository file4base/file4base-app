package fmdapi

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/file4base/file4base-app/server/internal/containermeta"
	"github.com/file4base/file4base-app/server/internal/repetition"
	"github.com/file4base/file4base-app/server/internal/schema"
	"github.com/file4base/file4base-app/server/internal/sourcetext"
)

type globalKey struct {
	table string
	col   string
	rep   int
}

type plainContainerText string

type sessionGlobalValue struct {
	rawText        string
	value          any
	plainText      bool
	containerBytes []byte
	containerMeta  *containermeta.Entry
}

func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func (h *Handler) clearSessionGlobals(token string) {
	if token == "" {
		return
	}
	key := hashToken(token)
	if h.globals != nil {
		h.globalsMu.Lock()
		delete(h.globals, key)
		h.globalsMu.Unlock()
	}
	if h.vars != nil {
		h.varsMu.Lock()
		delete(h.vars, key)
		h.varsMu.Unlock()
	}
}

func (h *Handler) patchGlobals(w http.ResponseWriter, req *request) {
	token, sess, apiErr := h.bearerWithToken(req, true)
	if apiErr != nil {
		writeError(w, apiErr)
		return
	}
	if req.body == nil || req.body.Kind != KindObject {
		writeError(w, frontError(http.StatusBadRequest, "10", "globalFields is missing"))
		return
	}
	gfVal, ok := req.body.Get("globalFields")
	if !ok {
		writeError(w, frontError(http.StatusBadRequest, "10", "globalFields is missing"))
		return
	}
	if gfVal.Kind != KindObject {
		writeError(w, schemaTypeError("globalFields", "object", gfVal))
		return
	}
	if len(gfVal.Members) == 0 {
		writeError(w, engineError("102"))
		return
	}

	ctx := req.Context()
	driver, derr := h.deps.Databases.DriverFor(ctx, sess.Database)
	if derr != nil {
		writeError(w, engineError("-1"))
		return
	}
	svc := schema.NewService(driver)

	tables, err := svc.ListTables(ctx)
	if err != nil {
		writeError(w, engineError("-1"))
		return
	}
	occs, err := svc.ListTableOccurrences(ctx)
	if err != nil {
		writeError(w, engineError("-1"))
		return
	}

	tableByID := make(map[string]schema.TableMetadata, len(tables))
	tableByName := make(map[string]schema.TableMetadata, len(tables))
	for _, t := range tables {
		tableByID[t.ID] = t
		tableByName[strings.ToLower(t.Name)] = t
		if t.DisplayName != "" {
			tableByName[strings.ToLower(t.DisplayName)] = t
		}
	}
	occToTable := make(map[string]schema.TableMetadata, len(occs))
	for _, o := range occs {
		if o.External != nil || o.BaseTableID == "" {
			continue
		}
		if t, ok := tableByID[o.BaseTableID]; ok {
			occToTable[strings.ToLower(o.Name)] = t
		}
	}

	tableCols := make(map[string]map[string]schema.ColumnMetadata, len(tables))
	for _, t := range tables {
		cols := make(map[string]schema.ColumnMetadata, len(t.Columns)*2)
		for _, c := range t.Columns {
			cols[strings.ToLower(c.Name)] = c
			if c.DisplayName != "" {
				cols[strings.ToLower(c.DisplayName)] = c
			}
		}
		tableCols[strings.ToLower(t.Name)] = cols
	}

	canEditTable := map[string]bool{}
	restrictedByTable := map[string]map[string]string{}
	staged := make(map[globalKey]sessionGlobalValue, len(gfVal.Members))

	for _, member := range gfVal.Members {
		occName, fieldExpr, hasSep := strings.Cut(member.Key, "::")
		if !hasSep || strings.TrimSpace(occName) == "" || strings.TrimSpace(fieldExpr) == "" {
			writeError(w, engineError("413"))
			return
		}
		fieldName, rep, repOK := parseGlobalFieldRep(fieldExpr)
		if !repOK {
			writeError(w, engineError("111"))
			return
		}

		tbl, foundTbl := occToTable[strings.ToLower(strings.TrimSpace(occName))]
		if !foundTbl {
			tbl, foundTbl = tableByName[strings.ToLower(strings.TrimSpace(occName))]
		}
		if !foundTbl {
			writeError(w, engineError("102"))
			return
		}
		col, foundCol := tableCols[strings.ToLower(tbl.Name)][strings.ToLower(fieldName)]
		if !foundCol {
			writeError(w, engineError("102"))
			return
		}

		opts := col.Options()
		if !opts.Global {
			writeError(w, engineError("413"))
			return
		}
		maxRep := max(opts.MaxRepeat, col.MaxRepetitions, 1)
		if rep < 1 || rep > maxRep {
			writeError(w, engineError("111"))
			return
		}

		if !sess.IsAdmin() {
			tl := strings.ToLower(tbl.Name)
			editable, cached := canEditTable[tl]
			if !cached {
				_, editOK, _, terr := svc.TableRights(ctx, sess.UserID, tbl.Name)
				if terr != nil {
					writeError(w, engineError("-1"))
					return
				}
				editable = editOK
				canEditTable[tl] = editable
			}
			if !editable {
				writeError(w, engineError("201"))
				return
			}
			rfields, rcached := restrictedByTable[tl]
			if !rcached {
				rf, rerr := svc.RestrictedFields(ctx, sess.UserID, tbl.Name)
				if rerr != nil {
					writeError(w, engineError("-1"))
					return
				}
				rfields = rf
				restrictedByTable[tl] = rfields
			}
			if acc := rfields[col.Name]; acc == schema.FieldNoAccess || acc == schema.FieldViewOnly {
				writeError(w, engineError("201"))
				return
			}
		}

		entry, vErr := parseGlobalPatchValue(col, member.Value)
		if vErr != nil {
			writeError(w, vErr)
			return
		}
		staged[globalKey{
			table: strings.ToLower(tbl.Name),
			col:   strings.ToLower(col.Name),
			rep:   rep,
		}] = entry
	}

	th := hashToken(token)
	h.globalsMu.Lock()
	if h.globals == nil {
		h.globals = make(map[string]map[globalKey]sessionGlobalValue)
	}
	sessGlobals := h.globals[th]
	if sessGlobals == nil {
		sessGlobals = make(map[globalKey]sessionGlobalValue, len(staged))
		h.globals[th] = sessGlobals
	}
	for k, v := range staged {
		sessGlobals[k] = v
	}
	h.globalsMu.Unlock()

	writeOK(w, emptyObject, true)
}

func (h *Handler) setSessionGlobalValue(tokenHash, table string, col schema.ColumnMetadata, rep int, val Value) *Error {
	entry, vErr := parseGlobalPatchValue(col, val)
	if vErr != nil {
		return vErr
	}
	h.globalsMu.Lock()
	if h.globals == nil {
		h.globals = make(map[string]map[globalKey]sessionGlobalValue)
	}
	sessGlobals := h.globals[tokenHash]
	if sessGlobals == nil {
		sessGlobals = make(map[globalKey]sessionGlobalValue)
		h.globals[tokenHash] = sessGlobals
	}
	sessGlobals[globalKey{
		table: strings.ToLower(table),
		col:   strings.ToLower(col.Name),
		rep:   rep,
	}] = entry
	h.globalsMu.Unlock()
	return nil
}

func parseGlobalFieldRep(expr string) (string, int, bool) {
	trimmed := strings.TrimSpace(expr)
	if !strings.HasSuffix(trimmed, ")") {
		return trimmed, 1, true
	}
	open := strings.LastIndexByte(trimmed, '(')
	if open <= 0 {
		return trimmed, 1, false
	}
	nStr := strings.TrimSpace(trimmed[open+1 : len(trimmed)-1])
	n, err := strconv.Atoi(nStr)
	if err != nil || n < 1 {
		return trimmed, 0, false
	}
	return strings.TrimSpace(trimmed[:open]), n, true
}

func jsonGlobalScalarText(v Value) (string, *Error) {
	switch v.Kind {
	case KindNull:
		return "", nil
	case KindString, KindNumber:
		return v.Text, nil
	case KindBool:
		if v.Bool {
			return "1", nil
		}
		return "0", nil
	default:
		return "", engineError("413")
	}
}

func parseGlobalPatchValue(col schema.ColumnMetadata, v Value) (sessionGlobalValue, *Error) {
	text, apiErr := jsonGlobalScalarText(v)
	if apiErr != nil {
		return sessionGlobalValue{}, apiErr
	}
	_, result := col.FieldKind()
	switch result {
	case "date":
		if strings.TrimSpace(text) == "" {
			return sessionGlobalValue{value: ""}, nil
		}
		d, ok := parseStrictGlobalDate(text)
		if !ok {
			return sessionGlobalValue{}, engineError("500")
		}
		return sessionGlobalValue{value: d.Format("2006-01-02")}, nil
	case "time":
		if strings.TrimSpace(text) == "" {
			return sessionGlobalValue{value: ""}, nil
		}
		if _, ok := parseDurationText(text); !ok {
			return sessionGlobalValue{}, engineError("500")
		}
		return sessionGlobalValue{rawText: text, value: text}, nil
	case "timeStamp":
		if strings.TrimSpace(text) == "" {
			return sessionGlobalValue{value: ""}, nil
		}
		if _, err := parseTimestampString(text); err != nil {
			return sessionGlobalValue{}, engineError("500")
		}
		return sessionGlobalValue{rawText: text, value: text}, nil
	case "container":
		return sessionGlobalValue{plainText: true, rawText: text, value: plainContainerText(text)}, nil
	default:
		return sessionGlobalValue{rawText: text, value: text}, nil
	}
}

func parseStrictGlobalDate(s string) (time.Time, bool) {
	s = strings.TrimSpace(s)
	for _, layout := range []string{"01/02/2006", "1/2/2006", "2006-01-02"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC(), true
		}
	}
	return time.Time{}, false
}

func (h *Handler) sessionGlobalsForTable(tokenHash, table string) map[globalKey]sessionGlobalValue {
	if tokenHash == "" || h == nil || h.globals == nil {
		return nil
	}
	tl := strings.ToLower(table)
	h.globalsMu.RLock()
	defer h.globalsMu.RUnlock()
	all := h.globals[tokenHash]
	if len(all) == 0 {
		return nil
	}
	var filtered map[globalKey]sessionGlobalValue
	for k, v := range all {
		if k.table == tl {
			if filtered == nil {
				filtered = make(map[globalKey]sessionGlobalValue)
			}
			filtered[k] = v
		}
	}
	return filtered
}

func (rc *recordCtx) hasSessionGlobals() bool {
	if rc.handler == nil || rc.tokenHash == "" {
		return false
	}
	rc.handler.globalsMu.RLock()
	defer rc.handler.globalsMu.RUnlock()
	return len(rc.handler.globals[rc.tokenHash]) > 0
}

func (rc *recordCtx) overlaySessionGlobals(table string, rows []map[string]interface{}) {
	overrides := rc.handler.sessionGlobalsForTable(rc.tokenHash, table)
	if len(overrides) == 0 {
		return
	}
	for _, row := range rows {
		texts, _ := row[sourcetext.Key].(map[string]string)
		newTexts := make(map[string]string, len(texts)+len(overrides))
		for k, v := range texts {
			newTexts[k] = v
		}
		metaMap, _ := row[containermeta.Key].(map[string]containermeta.Entry)
		var newMeta map[string]containermeta.Entry
		if len(metaMap) > 0 {
			newMeta = make(map[string]containermeta.Entry, len(metaMap))
			for k, v := range metaMap {
				newMeta[k] = v
			}
		}

		for k, ov := range overrides {
			repKey := repetition.Key(k.col, k.rep)
			row[repKey] = ov.value
			if ov.plainText {
				delete(newTexts, repKey)
				if newMeta != nil {
					delete(newMeta, repKey)
				}
				continue
			}
			if ov.containerMeta != nil {
				delete(newTexts, repKey)
				if newMeta == nil {
					newMeta = make(map[string]containermeta.Entry)
				}
				newMeta[repKey] = *ov.containerMeta
				continue
			}
			if ov.rawText != "" {
				newTexts[repKey] = ov.rawText
			} else {
				delete(newTexts, repKey)
			}
		}
		if len(newTexts) > 0 {
			row[sourcetext.Key] = newTexts
		} else {
			delete(row, sourcetext.Key)
		}
		if newMeta != nil {
			row[containermeta.Key] = newMeta
		}
		_ = fmt.Sprintf("")
	}
}
