package fmdapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/file4base/file4base-app/server/internal/auth"
	"github.com/file4base/file4base-app/server/internal/autoenter"
	"github.com/file4base/file4base-app/server/internal/containermeta"
	"github.com/file4base/file4base-app/server/internal/data"
	"github.com/file4base/file4base-app/server/internal/dbal"
	"github.com/file4base/file4base-app/server/internal/repetition"
	"github.com/file4base/file4base-app/server/internal/schema"
	"github.com/file4base/file4base-app/server/internal/sourcetext"
	"github.com/file4base/file4base-app/server/internal/validation"
	"github.com/shopspring/decimal"
)

func (h *Handler) createRecord(w http.ResponseWriter, req *request) {
	token, sess, apiErr := h.prepareWriteSession(req, endpointSpecs[epCreate])
	if apiErr != nil {
		writeError(w, apiErr)
		return
	}
	body := Value{Kind: KindObject}
	if req.body != nil {
		body = *req.body
	}
	hooks := parseScriptHooks(body)

	ctx := req.Context()
	rc, apiErr := h.newWriteRecordCtx(ctx, req, token, sess, body)
	if apiErr != nil {
		writeError(w, apiErr)
		return
	}
	if err := rc.checkTableCreate(ctx, rc.reqLayout.Table); err != nil {
		writeError(w, err)
		return
	}
	if err := hooks.resolveAll(ctx, rc.svc, rc.sess); err != nil {
		writeError(w, err)
		return
	}

	dataSvc := rc.writeDataService(ctx)
	reserveFailed := func() {
		_ = dataSvc.ReserveFailedCreate(ctx, rc.reqLayout.Table)
	}

	entryScript, prohibitScript := writeOptionsScriptMode(body)
	if entryScript || prohibitScript {
		ctx = data.AsScript(ctx)
	}

	fdVal, _ := body.Get("fieldData")
	fieldIdx := rc.buildWriteFieldIndex()

	ownRecord := map[string]interface{}{}
	ownTexts := map[string]string{}
	explicitEmpty := []string{}
	globalsToSet := []struct {
		field schema.LayoutField
		rep   int
		val   Value
	}{}
	type relWrite struct {
		occName string
		fields  map[string]interface{}
		texts   map[string]string
	}
	relOrder := []string{}
	relWrites := map[string]*relWrite{}
	enteredValues := map[string]interface{}{}

	for _, m := range fdVal.Members {
		baseName, rep, hasSuffix, repValid := parseWriteFieldKey(m.Key)
		f, found := fieldIdx[strings.ToLower(strings.TrimSpace(baseName))]
		if !found {
			reserveFailed()
			writeError(w, engineError("102"))
			return
		}
		if err := rc.checkFieldWritable(ctx, f, prohibitScript); err != nil {
			reserveFailed()
			writeError(w, err)
			return
		}
		maxRep := max(f.Column.Options().MaxRepeat, 1)
		if hasSuffix && (!repValid || rep < 1 || rep > maxRep) {
			reserveFailed()
			writeError(w, engineError("111"))
			return
		}
		if f.Column.Options().Global {
			globalsToSet = append(globalsToSet, struct {
				field schema.LayoutField
				rep   int
				val   Value
			}{field: f, rep: max(rep, 1), val: m.Value})
			continue
		}

		dbVal, srcText, hasSrc, ignore, valErr := parseWriteFieldValue(f.Column, m.Value, rc.dateFmt)
		if valErr != nil {
			reserveFailed()
			writeError(w, valErr)
			return
		}
		if ignore {
			continue
		}

		colKey := repetition.Key(f.Column.Name, max(rep, 1))
		if !f.Related {
			if m.Value.Kind == KindString && m.Value.Text == "" {
				explicitEmpty = append(explicitEmpty, colKey)
			}
			ownRecord[colKey] = dbVal
			if hasSrc {
				ownTexts[colKey] = srcText
			}
			if rep <= 1 && !hasSrc {
				enteredValues[f.Column.Name] = dbVal
				if err := dataSvc.CheckFieldEntered(ctx, rc.reqLayout.Table, "", enteredValues, f.Column.Name); err != nil {
					reserveFailed()
					writeError(w, mapWriteError(err, false))
					return
				}
			}
			continue
		}

		occKey := strings.ToLower(f.OccurrenceName)
		rw := relWrites[occKey]
		if rw == nil {
			rw = &relWrite{
				occName: f.OccurrenceName,
				fields:  map[string]interface{}{},
				texts:   map[string]string{},
			}
			relWrites[occKey] = rw
			relOrder = append(relOrder, occKey)
		}
		rw.fields[colKey] = dbVal
		if hasSrc {
			rw.texts[colKey] = srcText
		}
	}

	portalOps, portalErr := rc.parseCreatePortals(ctx, body)
	if portalErr != nil {
		reserveFailed()
		writeError(w, portalErr)
		return
	}

	globalMeta := rc.copySeedGlobals(ctx, dataSvc, ownRecord, ownTexts)

	var preOut, presortOut, postOut scriptOutcome
	if hooks.prerequest.present {
		preDS, ldErr := rc.loadDataset(ctx, rc.reqLayout.Table)
		if ldErr != nil {
			reserveFailed()
			writeError(w, engineError("-1"))
			return
		}
		preRunner := newScriptRunner(rc, rc.reqLayout, preDS, preDS.rows, 0, nil, nil)
		var serr *Error
		preOut, serr = preRunner.runInvocation(ctx, hooks.prerequest)
		if serr != nil {
			reserveFailed()
			writeError(w, serr)
			return
		}
		delete(rc.allRowsCache, strings.ToLower(rc.reqLayout.Table))
	}

	inserted, insErr := dataSvc.InsertRow(ctx, rc.reqLayout.Table, ownRecord)
	if insErr != nil {
		writeError(w, mapWriteError(insErr, false))
		return
	}
	parentRowID := fmt.Sprint(inserted["id"])

	if len(globalMeta) > 0 {
		_ = containermeta.Put(ctx, rc.driver.DB(), rc.driver.Dialect(), rc.reqLayout.Table, parentRowID, globalMeta)
	}

	// Clear any explicit "" on auto-enter constant fields (e.g. Source: "") when
	// InsertRow populated a constant value on a new record.
	if len(explicitEmpty) > 0 {
		clearUpdates := map[string]interface{}{}
		for _, k := range explicitEmpty {
			if v, exists := inserted[k]; exists && v != nil && fmt.Sprint(v) != "" {
				clearUpdates[k] = nil
			}
		}
		if len(clearUpdates) > 0 {
			if _, uerr := dataSvc.UpdateRow(ctx, rc.reqLayout.Table, parentRowID, clearUpdates); uerr != nil {
				_ = dataSvc.DeleteRow(ctx, rc.reqLayout.Table, parentRowID)
				writeError(w, mapWriteError(uerr, false))
				return
			}
		}
	}

	if len(ownTexts) > 0 {
		db := rc.driver.DB()
		dialect := rc.driver.Dialect()
		if err := sourcetext.Ensure(ctx, db); err == nil {
			_ = sourcetext.Put(ctx, db, dialect, rc.reqLayout.Table, parentRowID, ownTexts)
		}
	}

	// Reset modId to 0 after any explicit-empty auto-enter cleanup above.
	if len(explicitEmpty) > 0 {
		_ = resetRowModID(ctx, rc.driver, rc.reqLayout.Table, parentRowID)
	}

	// Apply session globals from fieldData.
	for _, g := range globalsToSet {
		_ = h.setSessionGlobalValue(rc.tokenHash, rc.reqLayout.Table, g.field.Column, g.rep, g.val)
	}

	// Create related rows from outside-portal related fields in fieldData.
	for _, occKey := range relOrder {
		rw := relWrites[occKey]
		if err := rc.createDirectRelatedRow(ctx, dataSvc, parentRowID, rw.occName, rw.fields, rw.texts); err != nil {
			_ = dataSvc.DeleteRow(ctx, rc.reqLayout.Table, parentRowID)
			writeError(w, err)
			return
		}
	}

	// Create portal rows requested in portalData.
	for _, op := range portalOps {
		for _, pr := range op.creates {
			if _, _, err := rc.createPortalRow(ctx, dataSvc, parentRowID, op.portal, pr.fields, pr.texts); err != nil {
				_ = dataSvc.DeleteRow(ctx, rc.reqLayout.Table, parentRowID)
				writeError(w, err)
				return
			}
		}
	}

	if hooks.presort.present || hooks.post.present {
		delete(rc.allRowsCache, strings.ToLower(rc.reqLayout.Table))
		postDS, ldErr := rc.loadDataset(ctx, rc.reqLayout.Table)
		if ldErr != nil {
			writeError(w, engineError("-1"))
			return
		}
		idx := rowIndexByID(postDS.rows, parentRowID)
		postRunner := newScriptRunner(rc, rc.reqLayout, postDS, postDS.rows, idx, nil, nil)
		if hooks.presort.present {
			var serr *Error
			presortOut, serr = postRunner.runInvocation(ctx, hooks.presort)
			if serr != nil {
				writeError(w, serr)
				return
			}
		}
		if hooks.post.present {
			var serr *Error
			postOut, serr = postRunner.runInvocation(ctx, hooks.post)
			if serr != nil {
				writeError(w, serr)
				return
			}
		}
	}

	identities, idErr := dataSvc.RecordIdentities(ctx, rc.reqLayout.Table, []string{parentRowID})
	if idErr != nil {
		writeError(w, engineError("-1"))
		return
	}
	ident := identities[parentRowID]
	resp := prependScriptOutcomes(preOut, presortOut, postOut, Object{
		{"recordId", strconv.FormatInt(ident.RecordID, 10)},
		{"modId", strconv.FormatInt(ident.ModID, 10)},
	})
	writeOK(w, resp, true)
}

func (h *Handler) editRecord(w http.ResponseWriter, req *request) {
	token, sess, apiErr := h.prepareWriteSession(req, endpointSpecs[epEdit])
	if apiErr != nil {
		writeError(w, apiErr)
		return
	}
	body := Value{Kind: KindObject}
	if req.body != nil {
		body = *req.body
	}
	hooks := parseScriptHooks(body)

	ctx := req.Context()
	rc, apiErr := h.newWriteRecordCtx(ctx, req, token, sess, body)
	if apiErr != nil {
		writeError(w, apiErr)
		return
	}
	if err := rc.checkTableEdit(ctx, rc.reqLayout.Table); err != nil {
		writeError(w, err)
		return
	}
	if err := hooks.resolveAll(ctx, rc.svc, rc.sess); err != nil {
		writeError(w, err)
		return
	}

	targetRecordID, parseErr := strconv.ParseInt(strings.TrimSpace(req.params["recordId"]), 10, 64)
	if parseErr != nil || targetRecordID <= 0 {
		writeError(w, engineError("101"))
		return
	}

	dataSvc := rc.writeDataService(ctx)
	rowID, findErr := dataSvc.FindByRecordID(ctx, rc.reqLayout.Table, targetRecordID)
	if errors.Is(findErr, data.ErrRecordNotFound) {
		writeError(w, engineError("101"))
		return
	}
	if findErr != nil {
		writeError(w, engineError("-1"))
		return
	}

	releaseLock, ok := h.tryLockRecord(rc.sess.Database, rc.reqLayout.Table, rowID)
	if !ok {
		writeError(w, engineError("301"))
		return
	}
	defer releaseLock()

	hasExpectModID := false
	var expectModID int64
	if mv, ok := body.Get("modId"); ok {
		parsed, err := strconv.ParseInt(mv.Text, 10, 64)
		if err != nil || parsed < 0 {
			writeError(w, engineError("306"))
			return
		}
		hasExpectModID = true
		expectModID = parsed
	}

	identities, idErr := dataSvc.RecordIdentities(ctx, rc.reqLayout.Table, []string{rowID})
	if idErr != nil {
		writeError(w, engineError("-1"))
		return
	}
	curIdent := identities[rowID]
	if hasExpectModID && curIdent.ModID != expectModID {
		writeError(w, engineError("306"))
		return
	}

	var preOut, presortOut, postOut scriptOutcome
	if hooks.prerequest.present {
		preDS, ldErr := rc.loadDataset(ctx, rc.reqLayout.Table)
		if ldErr != nil {
			writeError(w, engineError("-1"))
			return
		}
		preRunner := newScriptRunner(rc, rc.reqLayout, preDS, preDS.rows, rowIndexByID(preDS.rows, rowID), nil, nil)
		var serr *Error
		preOut, serr = preRunner.runInvocation(ctx, hooks.prerequest)
		if serr != nil {
			writeError(w, serr)
			return
		}
		delete(rc.allRowsCache, strings.ToLower(rc.reqLayout.Table))
	}

	entryScript, prohibitScript := writeOptionsScriptMode(body)
	if entryScript || prohibitScript {
		ctx = data.AsScript(ctx)
	}

	fieldIdx := rc.buildWriteFieldIndex()
	ownUpdates := map[string]interface{}{}
	ownTexts := map[string]string{}
	globalsToSet := []struct {
		field schema.LayoutField
		rep   int
		val   Value
	}{}
	type relWrite struct {
		occName string
		fields  map[string]interface{}
		texts   map[string]string
	}
	relOrder := []string{}
	relWrites := map[string]*relWrite{}
	var deleteRelated []Value

	if fdVal, hasFD := body.Get("fieldData"); hasFD {
		for _, m := range fdVal.Members {
			if m.Key == "deleteRelated" {
				if m.Value.Kind == KindArray {
					for _, el := range m.Value.Elems {
						deleteRelated = append(deleteRelated, el)
					}
				} else {
					deleteRelated = append(deleteRelated, m.Value)
				}
				continue
			}

			baseName, rep, hasSuffix, repValid := parseWriteFieldKey(m.Key)
			f, found := fieldIdx[strings.ToLower(strings.TrimSpace(baseName))]
			if !found {
				writeError(w, engineError("102"))
				return
			}
			if err := rc.checkFieldWritable(ctx, f, prohibitScript); err != nil {
				writeError(w, err)
				return
			}
			maxRep := max(f.Column.Options().MaxRepeat, 1)
			if hasSuffix && (!repValid || rep < 1 || rep > maxRep) {
				writeError(w, engineError("111"))
				return
			}
			if f.Column.Options().Global {
				globalsToSet = append(globalsToSet, struct {
					field schema.LayoutField
					rep   int
					val   Value
				}{field: f, rep: max(rep, 1), val: m.Value})
				continue
			}

			dbVal, srcText, hasSrc, ignore, valErr := parseWriteFieldValue(f.Column, m.Value, rc.dateFmt)
			if valErr != nil {
				writeError(w, valErr)
				return
			}
			if ignore {
				continue
			}
			colKey := repetition.Key(f.Column.Name, max(rep, 1))
			if !f.Related {
				ownUpdates[colKey] = dbVal
				if hasSrc {
					ownTexts[colKey] = srcText
				}
				continue
			}

			occKey := strings.ToLower(f.OccurrenceName)
			rw := relWrites[occKey]
			if rw == nil {
				rw = &relWrite{
					occName: f.OccurrenceName,
					fields:  map[string]interface{}{},
					texts:   map[string]string{},
				}
				relWrites[occKey] = rw
				relOrder = append(relOrder, occKey)
			}
			rw.fields[colKey] = dbVal
			if hasSrc {
				rw.texts[colKey] = srcText
			}
		}
	}

	for _, dr := range deleteRelated {
		if err := rc.executeDeleteRelated(ctx, dataSvc, rowID, dr); err != nil {
			writeError(w, err)
			return
		}
	}

	portalOps, portalErr := rc.parseEditPortals(ctx, body, rowID, prohibitScript)
	if portalErr != nil {
		writeError(w, portalErr)
		return
	}

	if len(ownUpdates) > 0 {
		var uerr error
		if hasExpectModID {
			_, uerr = dataSvc.UpdateRowIfModID(ctx, rc.reqLayout.Table, rowID, expectModID, ownUpdates)
		} else {
			_, uerr = dataSvc.UpdateRow(ctx, rc.reqLayout.Table, rowID, ownUpdates)
		}
		if uerr != nil {
			writeError(w, mapWriteError(uerr, false))
			return
		}
		if len(ownTexts) > 0 {
			db := rc.driver.DB()
			dialect := rc.driver.Dialect()
			if err := sourcetext.Ensure(ctx, db); err == nil {
				_ = sourcetext.Put(ctx, db, dialect, rc.reqLayout.Table, rowID, ownTexts)
			}
		}
	}

	for _, g := range globalsToSet {
		_ = h.setSessionGlobalValue(rc.tokenHash, rc.reqLayout.Table, g.field.Column, g.rep, g.val)
	}

	for _, occKey := range relOrder {
		rw := relWrites[occKey]
		if err := rc.updateDirectRelatedRow(ctx, dataSvc, rowID, rw.occName, rw.fields, rw.texts); err != nil {
			writeError(w, err)
			return
		}
	}

	var newPortalInfo []Object
	for _, op := range portalOps {
		infoTableName := op.portal.Occurrence
		if op.portal.Name == "" {
			infoTableName = strings.ToLower(op.portal.Occurrence)
		}
		for _, upd := range op.edits {
			if err := rc.updatePortalRow(ctx, dataSvc, op.table, upd); err != nil {
				writeError(w, err)
				return
			}
		}
		for _, cr := range op.creates {
			recIDStr, modIDStr, err := rc.createPortalRow(ctx, dataSvc, rowID, op.portal, cr.fields, cr.texts)
			if err != nil {
				writeError(w, err)
				return
			}
			for range cr.fieldCount {
				newPortalInfo = append(newPortalInfo, Object{
					{"tableName", infoTableName},
					{"recordId", recIDStr},
					{"modId", modIDStr},
				})
			}
		}
	}

	if hooks.presort.present || hooks.post.present {
		delete(rc.allRowsCache, strings.ToLower(rc.reqLayout.Table))
		postDS, ldErr := rc.loadDataset(ctx, rc.reqLayout.Table)
		if ldErr != nil {
			writeError(w, engineError("-1"))
			return
		}
		postRunner := newScriptRunner(rc, rc.reqLayout, postDS, postDS.rows, rowIndexByID(postDS.rows, rowID), nil, nil)
		if hooks.presort.present {
			var serr *Error
			presortOut, serr = postRunner.runInvocation(ctx, hooks.presort)
			if serr != nil {
				writeError(w, serr)
				return
			}
		}
		if hooks.post.present {
			var serr *Error
			postOut, serr = postRunner.runInvocation(ctx, hooks.post)
			if serr != nil {
				writeError(w, serr)
				return
			}
		}
	}

	finalIDs, err := dataSvc.RecordIdentities(ctx, rc.reqLayout.Table, []string{rowID})
	if err != nil {
		writeError(w, engineError("-1"))
		return
	}
	resp := Object{
		{"modId", strconv.FormatInt(finalIDs[rowID].ModID, 10)},
	}
	if len(newPortalInfo) > 0 {
		resp = append(resp, Field{"newPortalRecordInfo", newPortalInfo})
	}
	writeOK(w, prependScriptOutcomes(preOut, presortOut, postOut, resp), true)
}

func (h *Handler) deleteRecord(w http.ResponseWriter, req *request) {
	token, sess, apiErr := h.prepareWriteSession(req, endpointSpecs[epDelete])
	if apiErr != nil {
		writeError(w, apiErr)
		return
	}
	q := parseQuery(req.URL.RawQuery)
	hooks := parseScriptHooks(q)

	ctx := req.Context()
	rc, apiErr := h.newWriteRecordCtx(ctx, req, token, sess, Value{Kind: KindObject})
	if apiErr != nil {
		writeError(w, apiErr)
		return
	}
	if err := rc.checkTableDelete(ctx, rc.reqLayout.Table); err != nil {
		writeError(w, err)
		return
	}
	if err := hooks.resolveAll(ctx, rc.svc, rc.sess); err != nil {
		writeError(w, err)
		return
	}

	targetRecordID, parseErr := strconv.ParseInt(strings.TrimSpace(req.params["recordId"]), 10, 64)
	if parseErr != nil || targetRecordID <= 0 {
		writeError(w, engineError("101"))
		return
	}
	dataSvc := rc.writeDataService(ctx)
	rowID, findErr := dataSvc.FindByRecordID(ctx, rc.reqLayout.Table, targetRecordID)
	if errors.Is(findErr, data.ErrRecordNotFound) {
		writeError(w, engineError("101"))
		return
	}
	if findErr != nil {
		writeError(w, engineError("-1"))
		return
	}

	releaseLock, ok := h.tryLockRecord(rc.sess.Database, rc.reqLayout.Table, rowID)
	if !ok {
		writeError(w, engineError("301"))
		return
	}
	defer releaseLock()

	var preOut, presortOut, postOut scriptOutcome
	if hooks.prerequest.present {
		preDS, ldErr := rc.loadDataset(ctx, rc.reqLayout.Table)
		if ldErr != nil {
			writeError(w, engineError("-1"))
			return
		}
		preRunner := newScriptRunner(rc, rc.reqLayout, preDS, preDS.rows, rowIndexByID(preDS.rows, rowID), nil, nil)
		var serr *Error
		preOut, serr = preRunner.runInvocation(ctx, hooks.prerequest)
		if serr != nil {
			writeError(w, serr)
			return
		}
		delete(rc.allRowsCache, strings.ToLower(rc.reqLayout.Table))
	}

	if derr := dataSvc.DeleteRow(ctx, rc.reqLayout.Table, rowID); derr != nil {
		writeError(w, mapWriteError(derr, false))
		return
	}

	if hooks.presort.present || hooks.post.present {
		delete(rc.allRowsCache, strings.ToLower(rc.reqLayout.Table))
		postDS, ldErr := rc.loadDataset(ctx, rc.reqLayout.Table)
		if ldErr != nil {
			writeError(w, engineError("-1"))
			return
		}
		postRunner := newScriptRunner(rc, rc.reqLayout, postDS, postDS.rows, 0, nil, nil)
		if hooks.presort.present {
			var serr *Error
			presortOut, serr = postRunner.runInvocation(ctx, hooks.presort)
			if serr != nil {
				writeError(w, serr)
				return
			}
		}
		if hooks.post.present {
			var serr *Error
			postOut, serr = postRunner.runInvocation(ctx, hooks.post)
			if serr != nil {
				writeError(w, serr)
				return
			}
		}
	}
	writeOK(w, prependScriptOutcomes(preOut, presortOut, postOut, Object{}), true)
}

func (h *Handler) duplicateRecord(w http.ResponseWriter, req *request) {
	token, sess, apiErr := h.prepareWriteSession(req, endpointSpecs[epDuplicate])
	if apiErr != nil {
		writeError(w, apiErr)
		return
	}
	body := Value{Kind: KindObject}
	if req.body != nil {
		body = *req.body
	}
	hooks := parseScriptHooks(body)

	ctx := req.Context()
	rc, apiErr := h.newWriteRecordCtx(ctx, req, token, sess, body)
	if apiErr != nil {
		writeError(w, apiErr)
		return
	}
	if err := rc.checkTableCreate(ctx, rc.reqLayout.Table); err != nil {
		writeError(w, err)
		return
	}
	if err := hooks.resolveAll(ctx, rc.svc, rc.sess); err != nil {
		writeError(w, err)
		return
	}

	targetRecordID, parseErr := strconv.ParseInt(strings.TrimSpace(req.params["recordId"]), 10, 64)
	if parseErr != nil || targetRecordID <= 0 {
		writeError(w, engineError("101"))
		return
	}
	dataSvc := rc.writeDataService(ctx)
	rowID, findErr := dataSvc.FindByRecordID(ctx, rc.reqLayout.Table, targetRecordID)
	if errors.Is(findErr, data.ErrRecordNotFound) {
		writeError(w, engineError("101"))
		return
	}
	if findErr != nil {
		writeError(w, engineError("-1"))
		return
	}

	releaseLock, ok := h.tryLockRecord(rc.sess.Database, rc.reqLayout.Table, rowID)
	if !ok {
		writeError(w, engineError("301"))
		return
	}
	defer releaseLock()

	var preOut, presortOut, postOut scriptOutcome
	if hooks.prerequest.present {
		preDS, ldErr := rc.loadDataset(ctx, rc.reqLayout.Table)
		if ldErr != nil {
			writeError(w, engineError("-1"))
			return
		}
		preRunner := newScriptRunner(rc, rc.reqLayout, preDS, preDS.rows, rowIndexByID(preDS.rows, rowID), nil, nil)
		var serr *Error
		preOut, serr = preRunner.runInvocation(ctx, hooks.prerequest)
		if serr != nil {
			writeError(w, serr)
			return
		}
		delete(rc.allRowsCache, strings.ToLower(rc.reqLayout.Table))
	}

	dup, dupErr := dataSvc.DuplicateRow(ctx, rc.reqLayout.Table, rowID)
	if dupErr != nil {
		writeError(w, mapWriteError(dupErr, true))
		return
	}
	newRowID := fmt.Sprint(dup["id"])

	if hooks.presort.present || hooks.post.present {
		delete(rc.allRowsCache, strings.ToLower(rc.reqLayout.Table))
		postDS, ldErr := rc.loadDataset(ctx, rc.reqLayout.Table)
		if ldErr != nil {
			writeError(w, engineError("-1"))
			return
		}
		idx := rowIndexByID(postDS.rows, newRowID)
		postRunner := newScriptRunner(rc, rc.reqLayout, postDS, postDS.rows, idx, nil, nil)
		if hooks.presort.present {
			var serr *Error
			presortOut, serr = postRunner.runInvocation(ctx, hooks.presort)
			if serr != nil {
				writeError(w, serr)
				return
			}
		}
		if hooks.post.present {
			var serr *Error
			postOut, serr = postRunner.runInvocation(ctx, hooks.post)
			if serr != nil {
				writeError(w, serr)
				return
			}
		}
	}

	identities, idErr := dataSvc.RecordIdentities(ctx, rc.reqLayout.Table, []string{newRowID})
	if idErr != nil {
		writeError(w, engineError("-1"))
		return
	}
	ident := identities[newRowID]
	resp := prependScriptOutcomes(preOut, presortOut, postOut, Object{
		{"recordId", strconv.FormatInt(ident.RecordID, 10)},
		{"modId", strconv.FormatInt(ident.ModID, 10)},
	})
	writeOK(w, resp, true)
}

// ------------------------------------------------------------ shared helpers

func (h *Handler) prepareWriteSession(req *request, spec endpointSpec) (string, auth.Session, *Error) {
	header, present := authorization(req.Request)
	if !present {
		return "", auth.Session{}, errAuthorizationRequired
	}
	if spec.body != nil {
		if err := spec.body(req.body); err != nil {
			return "", auth.Session{}, err
		}
	}
	token, err := bearerToken(header)
	if err != nil {
		return "", auth.Session{}, err
	}
	sess, err := h.session(req, token, true)
	if err != nil {
		return "", auth.Session{}, err
	}
	return token, sess, nil
}

func writeOptionsScriptMode(body Value) (entryScript, prohibitScript bool) {
	ov, ok := body.Get("options")
	if !ok {
		return false, false
	}
	if ev, ok := ov.Get("entrymode"); ok && ev.Text == "script" {
		entryScript = true
	}
	if pv, ok := ov.Get("prohibitmode"); ok && pv.Text == "script" {
		prohibitScript = true
	}
	return entryScript, prohibitScript
}

func (h *Handler) newWriteRecordCtx(ctx context.Context, req *request, token string, sess auth.Session, body Value) (*recordCtx, *Error) {
	driver, derr := h.deps.Databases.DriverFor(ctx, sess.Database)
	if derr != nil {
		return nil, engineError("-1")
	}
	svc := schema.NewService(driver)
	reqLayout, lerr := resolveAccessibleLayout(ctx, svc, sess, req.params["layout"])
	if lerr != nil {
		return nil, lerr
	}
	df := 0
	if dv, ok := body.Get("dateformats"); ok {
		df, _ = dateFormats(dv)
	}
	access, aerr := newLayoutFieldAccess(ctx, driver, sess)
	if aerr != nil {
		return nil, engineError("-1")
	}
	return &recordCtx{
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
		respLayout:   reqLayout,
		dateFmt:      df,
		access:       access,
		allRowsCache: map[string]*tableDataset{},
		summaryCache: map[string]any{},
		calcCache:    map[string]*parsedCalc{},
	}, nil
}

func (rc *recordCtx) writeDataService(ctx context.Context) *data.Service {
	ds := data.NewService(rc.driver).WithDatabase(rc.sess.Database).WithAccount(rc.sess.Username)
	if !rc.sess.IsAdmin() {
		ds.WithReadAccess(func(ctx context.Context, table string) (bool, error) {
			lvl, err := rc.svc.TableAccess(ctx, rc.sess.UserID, table)
			return lvl != schema.AccessNone, err
		})
		ds.WithHiddenFields(func(ctx context.Context, table string) (map[string]bool, error) {
			rules, err := rc.svc.RestrictedFields(ctx, rc.sess.UserID, table)
			if err != nil {
				return nil, err
			}
			hidden := make(map[string]bool, len(rules))
			for name, acc := range rules {
				if acc == schema.FieldNoAccess {
					hidden[strings.ToLower(name)] = true
				}
			}
			return hidden, nil
		})
		ds.WithWriteAccess(func(ctx context.Context, tableName, action string) error {
			canCreate, canEdit, canDelete, err := rc.svc.TableRights(ctx, rc.sess.UserID, tableName)
			if err != nil {
				return err
			}
			allowed := false
			switch action {
			case data.ActionCreate:
				allowed = canCreate
			case data.ActionEdit:
				allowed = canEdit
			case data.ActionDelete:
				allowed = canDelete
			}
			if !allowed {
				return &data.PermissionError{Account: rc.sess.Username, Table: tableName, Action: action}
			}
			return nil
		})
	}
	return ds
}

func (rc *recordCtx) checkTableCreate(ctx context.Context, table string) *Error {
	if rc.sess.IsAdmin() || table == "" {
		return nil
	}
	canCreate, _, _, err := rc.svc.TableRights(ctx, rc.sess.UserID, table)
	if err != nil {
		return engineError("-1")
	}
	if !canCreate {
		return engineError("200")
	}
	return nil
}

func (rc *recordCtx) checkTableEdit(ctx context.Context, table string) *Error {
	if rc.sess.IsAdmin() || table == "" {
		return nil
	}
	_, canEdit, _, err := rc.svc.TableRights(ctx, rc.sess.UserID, table)
	if err != nil {
		return engineError("-1")
	}
	if !canEdit {
		return engineError("201")
	}
	return nil
}

func (rc *recordCtx) checkTableDelete(ctx context.Context, table string) *Error {
	if rc.sess.IsAdmin() || table == "" {
		return nil
	}
	_, _, canDelete, err := rc.svc.TableRights(ctx, rc.sess.UserID, table)
	if err != nil {
		return engineError("-1")
	}
	if !canDelete {
		return engineError("200")
	}
	return nil
}

func (rc *recordCtx) buildWriteFieldIndex() map[string]schema.LayoutField {
	idx := map[string]schema.LayoutField{}
	add := func(key string, f schema.LayoutField) {
		lk := strings.ToLower(strings.TrimSpace(key))
		if lk == "" {
			return
		}
		if _, exists := idx[lk]; !exists {
			idx[lk] = f
		}
	}
	for _, f := range rc.reqLayout.Fields {
		add(f.DataAPIName(), f)
		if !f.Related && rc.reqLayout.Occurrence != "" {
			add(rc.reqLayout.Occurrence+"::"+f.Column.Name, f)
		}
	}
	return idx
}

func parseWriteFieldKey(raw string) (base string, rep int, hasSuffix, valid bool) {
	if strings.HasSuffix(raw, ")") {
		if open := strings.LastIndexByte(raw, '('); open > 0 {
			inner := raw[open+1 : len(raw)-1]
			n, err := strconv.Atoi(inner)
			if err != nil || strconv.Itoa(n) != inner || n < 1 {
				return raw[:open], n, true, false
			}
			return raw[:open], n, true, true
		}
	}
	return raw, 1, false, true
}

func (rc *recordCtx) checkFieldWritable(ctx context.Context, f schema.LayoutField, prohibitScript bool) *Error {
	hidden, herr := rc.access.hides(ctx, f)
	if herr != nil {
		return engineError("-1")
	}
	if hidden {
		return engineError("102")
	}
	if !rc.sess.IsAdmin() {
		rules, ferr := rc.svc.RestrictedFields(ctx, rc.sess.UserID, f.TableName)
		if ferr != nil {
			return engineError("-1")
		}
		switch rules[f.Column.Name] {
		case schema.FieldNoAccess:
			return engineError("102")
		case schema.FieldViewOnly:
			return engineError("201")
		}
	}
	kind, _ := f.Column.FieldKind()
	if kind == "calculation" || kind == "summary" {
		return engineError("201")
	}
	if !prohibitScript && f.Column.DefaultValue != nil {
		if ae, err := autoenter.Parse(f.Column.DefaultValue); err == nil && ae.ProhibitModification {
			return engineError("201")
		}
	}
	return nil
}

func parseWriteFieldValue(col schema.ColumnMetadata, val Value, dateFmt int) (dbVal any, srcText string, hasSrc bool, ignore bool, apiErr *Error) {
	switch val.Kind {
	case KindNull, KindArray, KindObject:
		return nil, "", false, false, engineError("1708")
	case KindBool:
		_, result := col.FieldKind()
		if result == "container" {
			return nil, "", false, true, nil
		}
		if result == "number" {
			if val.Bool {
				return json.Number("1"), "", false, false, nil
			}
			return json.Number("0"), "", false, false, nil
		}
		if val.Bool {
			return "1", "", false, false, nil
		}
		return "0", "", false, false, nil
	case KindNumber, KindString:
	default:
		return nil, "", false, false, engineError("1708")
	}

	_, result := col.FieldKind()
	if result == "container" {
		return nil, "", false, true, nil
	}
	if val.Kind == KindString && val.Text == "" {
		return nil, "", false, false, nil
	}

	switch result {
	case "number":
		txt := val.Text
		if val.Kind == KindNumber {
			// Accept JSON numbers as exact decimals/scientific notation.
			if d, err := decimal.NewFromString(txt); err == nil {
				return json.Number(dbal.TrimNumericText(d.String())), "", false, false, nil
			}
			return json.Number(txt), "", false, false, nil
		}
		trimmed := strings.TrimSpace(txt)
		clean := strings.ReplaceAll(trimmed, ",", "")
		if d, err := decimal.NewFromString(clean); err == nil {
			if isValidJSONNumber(clean) && clean != dbal.TrimNumericText(d.String()) {
				return json.Number(clean), clean, true, false, nil
			}
			return json.Number(clean), "", false, false, nil
		}
		if col.Options().Numeric {
			return nil, "", false, false, engineError("502")
		}
		// Loose non-numeric text on a non-strict number field keeps its raw text in sourcetext.
		return nil, txt, true, false, nil

	case "date":
		y, m, d, ok := parseWriteDate(val.Text, dateFmt)
		if !ok {
			return nil, "", false, false, engineError("500")
		}
		return fmt.Sprintf("%04d-%02d-%02d", y, m, d), "", false, false, nil

	case "time":
		trimmed := strings.TrimSpace(val.Text)
		if secs, ok := parseDurationText(trimmed); ok && !secs.IsNegative() && secs.LessThan(decimal.NewFromInt(86400)) {
			whole := secs.Floor().IntPart()
			frac := secs.Sub(decimal.NewFromInt(whole))
			ns := int(frac.Mul(decimal.New(1, 9)).Round(0).IntPart())
			h := int(whole / 3600)
			mi := int((whole % 3600) / 60)
			sec := int(whole % 60)
			return time.Date(1, 1, 1, h, mi, sec, ns, time.UTC), "", false, false, nil
		}
		if col.Options().TimeOfDay {
			return nil, "", false, false, engineError("508")
		}
		// Negative, >=24h, or permissive invalid times store nil + sourcetext.
		return nil, val.Text, true, false, nil

	case "timeStamp":
		tm, ok := parseWriteTimestamp(val.Text, dateFmt)
		if !ok {
			return nil, "", false, false, engineError("500")
		}
		return tm.UTC(), "", false, false, nil

	default:
		return val.Text, "", false, false, nil
	}
}

func parseWriteDate(raw string, dateFmt int) (int, int, int, bool) {
	s := strings.TrimSpace(raw)
	if dateFmt == 2 {
		parts := strings.Split(s, "-")
		if len(parts) != 3 || len(parts[0]) != 4 {
			return 0, 0, 0, false
		}
		y, err1 := strconv.Atoi(parts[0])
		m, err2 := strconv.Atoi(parts[1])
		d, err3 := strconv.Atoi(parts[2])
		if err1 != nil || err2 != nil || err3 != nil || !validDateYMD(y, m, d) {
			return 0, 0, 0, false
		}
		return y, m, d, true
	}
	parts := strings.Split(s, "/")
	if len(parts) != 3 || len(parts[2]) != 4 {
		return 0, 0, 0, false
	}
	m, err1 := strconv.Atoi(parts[0])
	d, err2 := strconv.Atoi(parts[1])
	y, err3 := strconv.Atoi(parts[2])
	if err1 != nil || err2 != nil || err3 != nil || !validDateYMD(y, m, d) {
		return 0, 0, 0, false
	}
	return y, m, d, true
}

func validDateYMD(y, m, d int) bool {
	if y < 1 || y > 4000 || m < 1 || m > 12 || d < 1 || d > 31 {
		return false
	}
	tm := time.Date(y, time.Month(m), d, 0, 0, 0, 0, time.UTC)
	return tm.Year() == y && int(tm.Month()) == m && tm.Day() == d
}

func parseWriteTimestamp(raw string, dateFmt int) (time.Time, bool) {
	s := strings.TrimSpace(raw)
	datePart, timePart, hasTime := strings.Cut(s, " ")
	if !hasTime || strings.Contains(datePart, "T") {
		return time.Time{}, false
	}
	y, m, d, ok := parseWriteDate(datePart, dateFmt)
	if !ok {
		return time.Time{}, false
	}
	secs, ok := parseDurationText(strings.TrimSpace(timePart))
	if !ok || secs.IsNegative() || secs.GreaterThanOrEqual(decimal.NewFromInt(86400)) {
		return time.Time{}, false
	}
	whole := secs.Floor().IntPart()
	frac := secs.Sub(decimal.NewFromInt(whole))
	ns := int(frac.Mul(decimal.New(1, 9)).Round(0).IntPart())
	return time.Date(y, time.Month(m), d, int(whole/3600), int((whole%3600)/60), int(whole%60), ns, time.UTC), true
}

func resetRowModID(ctx context.Context, driver dbal.DatabaseDriver, tableName, rowID string) error {
	dialect := driver.Dialect()
	q := fmt.Sprintf(
		"UPDATE %s SET %s = 0 WHERE %s = %s",
		dialect.QuoteIdentifier(tableName),
		dialect.QuoteIdentifier(dbal.ModCountColumn),
		dialect.QuoteIdentifier("id"),
		dialect.Placeholder(1),
	)
	_, err := driver.DB().ExecContext(ctx, q, rowID)
	return err
}

func mapWriteError(err error, duplicate bool) *Error {
	if duplicate && errors.Is(err, validation.ErrValidation) {
		return engineError("1")
	}
	if errors.Is(err, data.ErrProhibitedModification) {
		return engineError("201")
	}
	if errors.Is(err, data.ErrModIDMismatch) {
		return engineError("306")
	}
	if errors.Is(err, data.ErrRecordNotFound) {
		return engineError("101")
	}
	if errors.Is(err, data.ErrCreationNotAllowed) {
		if duplicate {
			return engineError("1")
		}
		return engineError("101")
	}
	var perm *data.PermissionError
	if errors.As(err, &perm) {
		if perm.Action == data.ActionEdit {
			return engineError("201")
		}
		return engineError("200")
	}
	if errors.Is(err, data.ErrNoPermission) {
		return engineError("200")
	}
	var ve *validation.Error
	if errors.As(err, &ve) {
		switch ve.Rule {
		case "not_empty":
			return engineError("509")
		case "unique":
			return engineError("504")
		case "range":
			return engineError("503")
		case "max_length":
			return engineError("511")
		case "calculation":
			return engineError("507")
		case "value_list":
			return engineError("506")
		case "strict_type":
			if strings.Contains(ve.Message, "Date") || strings.Contains(ve.Message, "Year") {
				return engineError("500")
			}
			return engineError("502")
		}
		return engineError("503")
	}
	return engineError("-1")
}

// ------------------------------------------------------------ related & portal helpers

func (rc *recordCtx) createDirectRelatedRow(
	ctx context.Context,
	dataSvc *data.Service,
	parentRowID, occName string,
	fields map[string]interface{},
	texts map[string]string,
) *Error {
	rel, targetOcc, relTable, apiErr := rc.resolveDirectRelationship(ctx, occName)
	if apiErr != nil {
		return apiErr
	}
	inserted, err := dataSvc.CreateRelatedRowFrom(ctx, data.LocalOrigin(rc.reqLayout.Table), parentRowID, rel.ID, targetOcc, fields)
	if err != nil {
		return mapWriteError(err, false)
	}
	if len(texts) > 0 {
		newRowID := fmt.Sprint(inserted["id"])
		db := rc.driver.DB()
		dialect := rc.driver.Dialect()
		if err := sourcetext.Ensure(ctx, db); err == nil {
			_ = sourcetext.Put(ctx, db, dialect, relTable, newRowID, texts)
		}
	}
	return nil
}

func (rc *recordCtx) updateDirectRelatedRow(
	ctx context.Context,
	dataSvc *data.Service,
	parentRowID, occName string,
	fields map[string]interface{},
	texts map[string]string,
) *Error {
	path, err := rc.bfsOccurrencePath(ctx, rc.reqLayout.Occurrence, occName)
	if err != nil || len(path) == 0 {
		return engineError("110")
	}
	targetTable := rc.tableOfOccurrence(ctx, occName)
	if targetTable == "" {
		return engineError("110")
	}
	firsts, rerr := rc.firstRelatedRowsUCA(ctx, rc.reqLayout.Table, rc.reqLayout.Occurrence, path, targetTable, []string{parentRowID})
	if rerr != nil {
		return engineError("-1")
	}
	targetRow := firsts[parentRowID]
	if targetRow == nil {
		return rc.createDirectRelatedRow(ctx, dataSvc, parentRowID, occName, fields, texts)
	}
	targetID := fmt.Sprint(targetRow["id"])
	if _, uerr := dataSvc.UpdateRow(ctx, targetTable, targetID, fields); uerr != nil {
		return mapWriteError(uerr, false)
	}
	if len(texts) > 0 {
		db := rc.driver.DB()
		dialect := rc.driver.Dialect()
		if err := sourcetext.Ensure(ctx, db); err == nil {
			_ = sourcetext.Put(ctx, db, dialect, targetTable, targetID, texts)
		}
	}
	return nil
}

func (rc *recordCtx) resolveDirectRelationship(ctx context.Context, targetOccName string) (schema.RelationshipMetadata, string, string, *Error) {
	if err := rc.ensureCatalog(ctx); err != nil {
		return schema.RelationshipMetadata{}, "", "", engineError("-1")
	}
	fromOcc, ok1 := rc.occByName[strings.ToLower(strings.TrimSpace(rc.reqLayout.Occurrence))]
	targetOcc, ok2 := rc.occByName[strings.ToLower(strings.TrimSpace(targetOccName))]
	if !ok1 || !ok2 {
		return schema.RelationshipMetadata{}, "", "", engineError("110")
	}
	relTable := rc.tableOfOccurrence(ctx, targetOcc.Name)
	for _, rel := range rc.rels {
		if (rel.LeftOccurrenceID == fromOcc.ID && rel.RightOccurrenceID == targetOcc.ID) ||
			(rel.RightOccurrenceID == fromOcc.ID && rel.LeftOccurrenceID == targetOcc.ID) {
			return rel, targetOcc.Name, relTable, nil
		}
	}
	return schema.RelationshipMetadata{}, "", "", engineError("101")
}

type portalCreateEntry struct {
	fields     map[string]interface{}
	texts      map[string]string
	fieldCount int
}

type portalEditEntry struct {
	rowID      string
	hasModID   bool
	modID      int64
	fields     map[string]interface{}
	texts      map[string]string
}

type portalWritePlan struct {
	portal  schema.LayoutPortal
	table   string
	creates []portalCreateEntry
	edits   []portalEditEntry
}

func (rc *recordCtx) matchPortalForWrite(key string) (schema.LayoutPortal, bool) {
	lk := strings.ToLower(strings.TrimSpace(key))
	for _, p := range rc.reqLayout.Portals {
		if strings.ToLower(p.DataAPIName()) == lk || strings.ToLower(p.Occurrence) == lk {
			return p, true
		}
	}
	return schema.LayoutPortal{}, false
}

func portalFieldMap(p schema.LayoutPortal) map[string]schema.LayoutField {
	m := make(map[string]schema.LayoutField, len(p.Fields))
	for _, f := range p.Fields {
		m[strings.ToLower(f.DataAPIName())] = f
	}
	return m
}

func (rc *recordCtx) parseCreatePortals(ctx context.Context, body Value) ([]portalWritePlan, *Error) {
	pdVal, ok := body.Get("portalData")
	if !ok {
		return nil, nil
	}
	var plans []portalWritePlan
	for _, pm := range pdVal.Members {
		p, found := rc.matchPortalForWrite(pm.Key)
		if !found {
			return nil, engineError("110")
		}
		if pm.Value.Kind != KindArray {
			return nil, engineError("1708")
		}
		tbl := rc.tableOfOccurrence(ctx, p.Occurrence)
		pFields := portalFieldMap(p)
		plan := portalWritePlan{portal: p, table: tbl}
		for _, el := range pm.Value.Elems {
			if el.Kind != KindObject {
				return nil, engineError("1708")
			}
			entry := portalCreateEntry{
				fields: map[string]interface{}{},
				texts:  map[string]string{},
			}
			for _, m := range el.Members {
				if m.Key == "recordId" || m.Key == "modId" {
					continue
				}
				baseName, rep, hasSuffix, repValid := parseWriteFieldKey(m.Key)
				f, ok := pFields[strings.ToLower(strings.TrimSpace(baseName))]
				if !ok {
					return nil, engineError("102")
				}
				if err := rc.checkFieldWritable(ctx, f, false); err != nil {
					return nil, err
				}
				maxRep := max(f.Column.Options().MaxRepeat, 1)
				if hasSuffix && (!repValid || rep < 1 || rep > maxRep) {
					return nil, engineError("111")
				}
				dbVal, srcText, hasSrc, ignore, valErr := parseWriteFieldValue(f.Column, m.Value, rc.dateFmt)
				if valErr != nil {
					return nil, valErr
				}
				if !ignore {
					colKey := repetition.Key(f.Column.Name, max(rep, 1))
					entry.fields[colKey] = dbVal
					if hasSrc {
						entry.texts[colKey] = srcText
					}
					entry.fieldCount++
				}
			}
			plan.creates = append(plan.creates, entry)
		}
		plans = append(plans, plan)
	}
	return plans, nil
}

func (rc *recordCtx) parseEditPortals(ctx context.Context, body Value, parentRowID string, prohibitScript bool) ([]portalWritePlan, *Error) {
	pdVal, ok := body.Get("portalData")
	if !ok {
		return nil, nil
	}
	var plans []portalWritePlan
	for _, pm := range pdVal.Members {
		p, found := rc.matchPortalForWrite(pm.Key)
		if !found {
			return nil, engineError("110")
		}
		if pm.Value.Kind != KindArray {
			return nil, engineError("1708")
		}
		tbl := rc.tableOfOccurrence(ctx, p.Occurrence)
		pFields := portalFieldMap(p)
		plan := portalWritePlan{portal: p, table: tbl}

		var relByRecID map[int64]string
		loadRelByRecID := func() (map[int64]string, *Error) {
			if relByRecID != nil {
				return relByRecID, nil
			}
			path, err := rc.bfsOccurrencePath(ctx, rc.reqLayout.Occurrence, p.Occurrence)
			if err != nil || len(path) == 0 {
				return nil, engineError("110")
			}
			rows, _, rerr := rc.reader.RelatedAlong(ctx, rc.reqLayout.Table, rc.reqLayout.Occurrence, path, parentRowID, nil)
			if rerr != nil {
				return nil, engineError("-1")
			}
			ids := make([]string, len(rows))
			for i, r := range rows {
				ids[i] = fmt.Sprint(r["id"])
			}
			idMap, ierr := rc.reader.RecordIdentities(ctx, tbl, ids)
			if ierr != nil {
				return nil, engineError("-1")
			}
			relByRecID = make(map[int64]string, len(idMap))
			for rowKey, ident := range idMap {
				relByRecID[ident.RecordID] = rowKey
			}
			return relByRecID, nil
		}

		for _, el := range pm.Value.Elems {
			if el.Kind != KindObject {
				return nil, engineError("1708")
			}
			if recVal, hasRecID := el.Get("recordId"); hasRecID {
				recNum, perr := strconv.ParseInt(strings.TrimSpace(recVal.Text), 10, 64)
				if perr != nil || recNum <= 0 {
					return nil, engineError("101")
				}
				editEntry := portalEditEntry{
					fields: map[string]interface{}{},
					texts:  map[string]string{},
				}
				if modVal, hasMod := el.Get("modId"); hasMod {
					mNum, merr := strconv.ParseInt(strings.TrimSpace(modVal.Text), 10, 64)
					if merr != nil || mNum < 0 {
						return nil, engineError("306")
					}
					editEntry.hasModID = true
					editEntry.modID = mNum
				}
				for _, m := range el.Members {
					if m.Key == "recordId" || m.Key == "modId" {
						continue
					}
					baseName, rep, hasSuffix, repValid := parseWriteFieldKey(m.Key)
					f, ok := pFields[strings.ToLower(strings.TrimSpace(baseName))]
					if !ok {
						return nil, engineError("102")
					}
					if err := rc.checkFieldWritable(ctx, f, prohibitScript); err != nil {
						return nil, err
					}
					maxRep := max(f.Column.Options().MaxRepeat, 1)
					if hasSuffix && (!repValid || rep < 1 || rep > maxRep) {
						return nil, engineError("111")
					}
					dbVal, srcText, hasSrc, ignore, valErr := parseWriteFieldValue(f.Column, m.Value, rc.dateFmt)
					if valErr != nil {
						return nil, valErr
					}
					if !ignore {
						colKey := repetition.Key(f.Column.Name, max(rep, 1))
						editEntry.fields[colKey] = dbVal
						if hasSrc {
							editEntry.texts[colKey] = srcText
						}
					}
				}
				byRec, rerr := loadRelByRecID()
				if rerr != nil {
					return nil, rerr
				}
				targetRowID, ok := byRec[recNum]
				if !ok {
					return nil, engineError("101")
				}
				editEntry.rowID = targetRowID
				plan.edits = append(plan.edits, editEntry)
				continue
			}

			// New portal row (no recordId).
			createEntry := portalCreateEntry{
				fields: map[string]interface{}{},
				texts:  map[string]string{},
			}
			for _, m := range el.Members {
				if m.Key == "modId" {
					continue
				}
				baseName, rep, hasSuffix, repValid := parseWriteFieldKey(m.Key)
				f, ok := pFields[strings.ToLower(strings.TrimSpace(baseName))]
				if !ok {
					return nil, engineError("102")
				}
				if err := rc.checkFieldWritable(ctx, f, prohibitScript); err != nil {
					return nil, err
				}
				maxRep := max(f.Column.Options().MaxRepeat, 1)
				if hasSuffix && (!repValid || rep < 1 || rep > maxRep) {
					return nil, engineError("111")
				}
				dbVal, srcText, hasSrc, ignore, valErr := parseWriteFieldValue(f.Column, m.Value, rc.dateFmt)
				if valErr != nil {
					return nil, valErr
				}
				if !ignore {
					colKey := repetition.Key(f.Column.Name, max(rep, 1))
					createEntry.fields[colKey] = dbVal
					if hasSrc {
						createEntry.texts[colKey] = srcText
					}
					createEntry.fieldCount++
				}
			}
			plan.creates = append(plan.creates, createEntry)
		}
		plans = append(plans, plan)
	}
	return plans, nil
}

func (rc *recordCtx) createPortalRow(
	ctx context.Context,
	dataSvc *data.Service,
	parentRowID string,
	p schema.LayoutPortal,
	fields map[string]interface{},
	texts map[string]string,
) (string, string, *Error) {
	rel, targetOcc, relTable, apiErr := rc.resolveDirectRelationship(ctx, p.Occurrence)
	if apiErr != nil {
		return "", "", apiErr
	}
	inserted, err := dataSvc.CreateRelatedRowFrom(ctx, data.LocalOrigin(rc.reqLayout.Table), parentRowID, rel.ID, targetOcc, fields)
	if err != nil {
		return "", "", mapWriteError(err, false)
	}
	newRowID := fmt.Sprint(inserted["id"])
	if len(texts) > 0 {
		db := rc.driver.DB()
		dialect := rc.driver.Dialect()
		if err := sourcetext.Ensure(ctx, db); err == nil {
			_ = sourcetext.Put(ctx, db, dialect, relTable, newRowID, texts)
		}
	}
	ids, idErr := dataSvc.RecordIdentities(ctx, relTable, []string{newRowID})
	if idErr != nil {
		return "", "", engineError("-1")
	}
	ident := ids[newRowID]
	return strconv.FormatInt(ident.RecordID, 10), strconv.FormatInt(ident.ModID, 10), nil
}

func (rc *recordCtx) updatePortalRow(ctx context.Context, dataSvc *data.Service, table string, upd portalEditEntry) *Error {
	if len(upd.fields) == 0 {
		return nil
	}
	var err error
	if upd.hasModID {
		_, err = dataSvc.UpdateRowIfModID(ctx, table, upd.rowID, upd.modID, upd.fields)
	} else {
		_, err = dataSvc.UpdateRow(ctx, table, upd.rowID, upd.fields)
	}
	if err != nil {
		return mapWriteError(err, false)
	}
	if len(upd.texts) > 0 {
		db := rc.driver.DB()
		dialect := rc.driver.Dialect()
		if err := sourcetext.Ensure(ctx, db); err == nil {
			_ = sourcetext.Put(ctx, db, dialect, table, upd.rowID, upd.texts)
		}
	}
	return nil
}

func (rc *recordCtx) copySeedGlobals(
	ctx context.Context,
	dataSvc *data.Service,
	ownRecord map[string]interface{},
	ownTexts map[string]string,
) map[string]containermeta.Entry {
	if err := rc.ensureCatalog(ctx); err != nil {
		return nil
	}
	tbl := rc.tableMeta[strings.ToLower(rc.reqLayout.Table)]
	if tbl == nil {
		return nil
	}
	var globalCols []schema.ColumnMetadata
	for _, c := range tbl.Columns {
		if c.Options().Global {
			globalCols = append(globalCols, c)
		}
	}
	if len(globalCols) == 0 {
		return nil
	}
	seedRows, err := dataSvc.ListRows(ctx, rc.reqLayout.Table, data.QueryOptions{Limit: 1})
	if err != nil || len(seedRows) == 0 {
		return nil
	}
	_ = dataSvc.AttachSourceText(ctx, rc.reqLayout.Table, seedRows)
	_ = dataSvc.AttachContainerMeta(ctx, rc.reqLayout.Table, seedRows)
	seed := seedRows[0]
	seedTexts, _ := seed[sourcetext.Key].(map[string]string)
	seedMeta, _ := seed[containermeta.Key].(map[string]containermeta.Entry)
	copiedMeta := map[string]containermeta.Entry{}

	for _, c := range globalCols {
		maxRep := max(c.Options().MaxRepeat, c.MaxRepetitions, 1)
		for rep := 1; rep <= maxRep; rep++ {
			k := repetition.Key(c.Name, rep)
			if _, exists := ownRecord[k]; exists {
				continue
			}
			if v, ok := seed[k]; ok && v != nil {
				ownRecord[k] = v
			}
			if st, ok := seedTexts[k]; ok && st != "" {
				if _, set := ownTexts[k]; !set {
					ownTexts[k] = st
				}
			}
			if me, ok := seedMeta[k]; ok {
				copiedMeta[k] = me
			}
		}
	}
	return copiedMeta
}

func (rc *recordCtx) executeDeleteRelated(ctx context.Context, dataSvc *data.Service, parentRowID string, val Value) *Error {
	if val.Kind != KindString {
		return engineError("1708")
	}
	occName, recStr, hasDot := strings.Cut(val.Text, ".")
	if !hasDot || strings.TrimSpace(occName) == "" {
		return engineError("1708")
	}
	targetRecID, err := strconv.ParseInt(strings.TrimSpace(recStr), 10, 64)
	if err != nil || targetRecID <= 0 {
		return engineError("1708")
	}
	if err := rc.ensureCatalog(ctx); err != nil {
		return engineError("-1")
	}
	occ, ok := rc.occByName[strings.ToLower(strings.TrimSpace(occName))]
	if !ok {
		return engineError("110")
	}
	path, perr := rc.bfsOccurrencePath(ctx, rc.reqLayout.Occurrence, occ.Name)
	if perr != nil || len(path) == 0 {
		return engineError("110")
	}
	relTable := rc.tableOfOccurrence(ctx, occ.Name)
	if relTable == "" {
		return engineError("110")
	}
	rows, _, rerr := rc.reader.RelatedAlong(ctx, rc.reqLayout.Table, rc.reqLayout.Occurrence, path, parentRowID, nil)
	if rerr != nil {
		return engineError("-1")
	}
	ids := make([]string, len(rows))
	for i, r := range rows {
		ids[i] = fmt.Sprint(r["id"])
	}
	idMap, ierr := rc.reader.RecordIdentities(ctx, relTable, ids)
	if ierr != nil {
		return engineError("-1")
	}
	targetRowID := ""
	for rowKey, ident := range idMap {
		if ident.RecordID == targetRecID {
			targetRowID = rowKey
			break
		}
	}
	if targetRowID == "" {
		return engineError("101")
	}
	if derr := rc.checkTableDelete(ctx, relTable); derr != nil {
		return derr
	}
	if derr := dataSvc.DeleteRow(ctx, relTable, targetRowID); derr != nil {
		return mapWriteError(derr, false)
	}
	return nil
}
