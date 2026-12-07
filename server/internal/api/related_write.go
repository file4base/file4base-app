package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/file4base/file4base-app/server/internal/data"
	"github.com/file4base/file4base-app/server/internal/dbal"
	"github.com/file4base/file4base-app/server/internal/telemetry"
)

// recordTxOpener opens the read-write transaction a request's write runs in,
// on the solution the session is signed in to.
type recordTxOpener func(ctx context.Context) (*dbal.TxDriver, error)

type recordTxOpenerKey struct{}

// withRecordTxOpener returns a context carrying the opener of the request's
// transactions (set by the authentication middleware).
func withRecordTxOpener(ctx context.Context, open recordTxOpener) context.Context {
	return context.WithValue(ctx, recordTxOpenerKey{}, open)
}

// openRecordTx opens a transaction on the request's solution.
func openRecordTx(ctx context.Context) (*dbal.TxDriver, error) {
	open, ok := ctx.Value(recordTxOpenerKey{}).(recordTxOpener)
	if !ok || open == nil {
		return nil, errors.New("this request has no solution to write in")
	}
	return open(ctx)
}

// RelatedFirstWriteBody writes a record to the first record at the end of a
// path, provided it is the one the person saw.
type RelatedFirstWriteBody struct {
	// Context is the occurrence the record is seen from: the layout's.
	Context string `json:"context"`
	// Path names the occurrences reached in turn, the last being written.
	Path     []string `json:"path"`
	RecordID string   `json:"record_id"`
	// ExpectID is the record the person saw at the end of the path.
	ExpectID string                 `json:"expect_id"`
	Record   map[string]interface{} `json:"record"`
}

// UpdateFirstRelatedAlong writes the first record at the end of a path related
// to one record, as an update of that record would, when it is still the one
// the person saw (#206). The check and the write run in one transaction, so a
// change made in between is never written over.
//
//	POST /api/v1/data/{table}/related-first/update
//
// The answer is the updated record. A record that is no longer first answers
// 409 with type "related_changed" and the record now there as "current"; a
// conflicting concurrent change that the database refused answers 409 too.
func (h *DataHandler) UpdateFirstRelatedAlong(w http.ResponseWriter, r *http.Request) {
	table := requestTable(r)
	reader, ok := h.authorizeFields(w, r, table, false, "", true)
	if !ok {
		return
	}
	var body RelatedFirstWriteBody
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		telemetry.WriteProblem(w, r, http.StatusBadRequest, "Invalid JSON", "Request body contains invalid JSON format")
		return
	}
	if len(body.Path) == 0 {
		telemetry.WriteProblem(w, r, http.StatusBadRequest, "Missing Path",
			"the occurrences to follow must be given as \"path\"")
		return
	}
	if body.RecordID == "" || body.ExpectID == "" {
		telemetry.WriteProblem(w, r, http.StatusBadRequest, "Missing Record",
			"the record in hand as \"record_id\" and the record written as \"expect_id\" must be given")
		return
	}

	// The record written is of the last occurrence's table, which is
	// authorized as any record of that table is.
	end, external, err := reader.PathEnd(r.Context(), table, body.Context, body.Path)
	if errors.Is(err, data.ErrNoAccess) {
		writeForbidden(w, r, "you do not have access to a table on the way: "+err.Error())
		return
	}
	if err != nil {
		writeDataError(w, r, http.StatusBadRequest, "Related Records Error", err)
		return
	}
	if external {
		telemetry.WriteProblem(w, r, http.StatusUnprocessableEntity, "Another Solution's Record",
			data.ErrPathEndExternal.Error())
		return
	}
	svc, ok := h.authorizeFields(w, r, end, true, "edit", true)
	if !ok {
		return
	}
	policy, ok := policyFor(w, r, end)
	if !ok {
		return
	}
	if !refuseWritten(w, r, policy, body.Record) {
		return
	}

	tx, err := openRecordTx(r.Context())
	if err != nil {
		telemetry.WriteInternalError(w, r, err)
		return
	}
	defer func() { _ = tx.Rollback() }()
	txSvc := svc.OnTransaction(tx)

	updated, current, err := txSvc.UpdateFirstRelatedAlong(entryContext(r), table, body.Context, body.Path,
		body.RecordID, body.ExpectID, body.Record)
	switch {
	case errors.Is(err, data.ErrFirstRelatedChanged):
		if current != nil {
			policy.strip(current)
		}
		writeRelatedChanged(w, current)
		return
	case isTxConflict(err):
		writeTxConflict(w, r)
		return
	case err != nil:
		writeDataError(w, r, http.StatusBadRequest, "Data Update Error", err)
		return
	}
	records := []map[string]interface{}{updated}
	if err := txSvc.AttachSourceText(r.Context(), end, records); err != nil {
		writeDataError(w, r, http.StatusInternalServerError, "Internal Server Error", err)
		return
	}
	if err := txSvc.AttachContainerMeta(r.Context(), end, records); err != nil {
		writeDataError(w, r, http.StatusInternalServerError, "Internal Server Error", err)
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		if isTxConflict(err) {
			writeTxConflict(w, r)
			return
		}
		telemetry.WriteInternalError(w, r, err)
		return
	}
	// The table written is the last occurrence's, not the one the request
	// names: its clients are told it changed, now it is committed.
	data.NoteWrite(r.Context(), end)
	policy.strip(updated)

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(updated)
}

// writeRelatedChanged answers that the first related record is another one
// now, with the one there, so the client can show it.
func writeRelatedChanged(w http.ResponseWriter, current map[string]interface{}) {
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(http.StatusConflict)
	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"type":    "related_changed",
		"title":   "Related Record Changed",
		"status":  http.StatusConflict,
		"detail":  data.ErrFirstRelatedChanged.Error() + "; nothing was saved",
		"current": current,
	})
}

func writeTxConflict(w http.ResponseWriter, r *http.Request) {
	telemetry.WriteProblem(w, r, http.StatusConflict, "Conflict",
		"the record changed while it was being saved; nothing was saved, try again")
}

// isTxConflict reports whether the database refused a transaction because of
// a concurrent change: a serialization failure (PostgreSQL), a deadlock or a
// lock wait timeout (MariaDB), or a SQLite file held by another writer.
func isTxConflict(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	for _, marker := range []string{
		"could not serialize access", "SQLSTATE 40001", "Deadlock found", "Lock wait timeout exceeded",
		"database is locked", "database table is locked",
	} {
		if strings.Contains(msg, marker) {
			return true
		}
	}
	return false
}
