package fmdapi

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io"
	"mime"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/file4base/file4base-app/server/internal/containermeta"
	"github.com/file4base/file4base-app/server/internal/data"
	"github.com/file4base/file4base-app/server/internal/dbal"
	"github.com/file4base/file4base-app/server/internal/repetition"
	"github.com/file4base/file4base-app/server/internal/schema"
)

func (h *Handler) uploadContainer(w http.ResponseWriter, req *request) {
	token, sess, apiErr := h.bearerWithToken(req, true)
	if apiErr != nil {
		writeError(w, apiErr)
		return
	}

	req.Body = http.MaxBytesReader(w, req.Body, h.cfg.MaxUploadBytes)
	mr, err := req.MultipartReader()
	if err != nil {
		writeError(w, frontError(http.StatusBadRequest, "10", "Request validation failed: Parameter (upload) is required"))
		return
	}

	ctx := req.Context()
	driver, derr := h.deps.Databases.DriverFor(ctx, sess.Database)
	if derr != nil {
		writeError(w, engineError("-1"))
		return
	}
	svc := schema.NewService(driver)

	layout, lerr := resolveAccessibleLayout(ctx, svc, sess, req.params["layout"])
	if lerr != nil {
		writeError(w, lerr)
		return
	}

	if !sess.IsAdmin() {
		lvl, laErr := svc.LayoutAccess(ctx, sess.UserID, layout.Layout.ID)
		if laErr != nil {
			writeError(w, engineError("-1"))
			return
		}
		_, canEdit, _, trErr := svc.TableRights(ctx, sess.UserID, layout.Table)
		if trErr != nil {
			writeError(w, engineError("-1"))
			return
		}
		if lvl == schema.AccessNone || lvl == schema.AccessReadOnly || !canEdit {
			writeError(w, engineError("9"))
			return
		}
	}

	targetRecordID, parseErr := strconv.ParseInt(strings.TrimSpace(req.params["recordId"]), 10, 64)
	if parseErr != nil || targetRecordID <= 0 {
		writeError(w, engineError("101"))
		return
	}
	dataSvc := data.NewService(driver).WithAccount(sess.Username)
	rowID, findErr := dataSvc.FindByRecordID(ctx, layout.Table, targetRecordID)
	if errors.Is(findErr, data.ErrRecordNotFound) {
		writeError(w, engineError("101"))
		return
	}
	if findErr != nil {
		writeError(w, engineError("-1"))
		return
	}

	tables, terr := svc.ListTables(ctx)
	if terr != nil {
		writeError(w, engineError("-1"))
		return
	}
	var tblMeta *schema.TableMetadata
	for i := range tables {
		if strings.EqualFold(tables[i].Name, layout.Table) {
			tblMeta = &tables[i]
			break
		}
	}
	if tblMeta == nil {
		writeError(w, engineError("102"))
		return
	}

	fieldParam := strings.TrimSpace(req.params["field"])
	var col *schema.ColumnMetadata
	for i := range tblMeta.Columns {
		c := &tblMeta.Columns[i]
		if strings.EqualFold(c.Name, fieldParam) || (c.DisplayName != "" && strings.EqualFold(c.DisplayName, fieldParam)) {
			col = c
			break
		}
	}
	if col == nil {
		writeError(w, engineError("102"))
		return
	}

	if col.FieldType == dbal.FieldTypeCalculation || col.FieldType == dbal.FieldTypeSummary {
		writeError(w, engineError("201"))
		return
	}
	if col.FieldType != dbal.FieldTypeContainer {
		writeError(w, engineError("408"))
		return
	}

	if !sess.IsAdmin() {
		restricted, rfErr := svc.RestrictedFields(ctx, sess.UserID, layout.Table)
		if rfErr != nil {
			writeError(w, engineError("-1"))
			return
		}
		if acc := restricted[col.Name]; acc == schema.FieldNoAccess || acc == schema.FieldViewOnly {
			writeError(w, engineError("201"))
			return
		}
	}

	opts := col.Options()
	maxRep := max(opts.MaxRepeat, col.MaxRepetitions, 1)
	rep := 1
	if repRaw := strings.TrimSpace(req.params["repetition"]); repRaw != "" {
		parsedRep, repErr := strconv.Atoi(repRaw)
		if repErr != nil || parsedRep < 1 || parsedRep > maxRep {
			writeError(w, engineError("111"))
			return
		}
		rep = parsedRep
	}

	ident, idErr := dataSvc.RecordIdentity(ctx, layout.Table, rowID)
	if idErr != nil {
		writeError(w, engineError("-1"))
		return
	}

	q := parseQuery(req.URL.RawQuery)
	var modIDFilter *int64
	if mv, ok := q.Get("modId"); ok {
		parsedMod, mErr := strconv.ParseInt(strings.TrimSpace(mv.Text), 10, 64)
		if mErr != nil || parsedMod < 0 {
			writeError(w, engineError("960"))
			return
		}
		if ident.ModID != parsedMod {
			writeError(w, engineError("306"))
			return
		}
		modIDFilter = &parsedMod
	}

	if !opts.Global {
		releaseLock, ok := h.tryLockRecord(sess.Database, layout.Table, rowID)
		if !ok {
			writeError(w, engineError("301"))
			return
		}
		defer releaseLock()
	}

	var (
		hasFile  bool
		filename string
		mimeType string
		fileData []byte
	)
	for {
		part, perr := mr.NextPart()
		if errors.Is(perr, io.EOF) {
			break
		}
		if perr != nil {
			writeError(w, frontError(http.StatusBadRequest, "10", "Request validation failed: Parameter (upload) is required"))
			return
		}
		if part.FileName() == "" {
			_, _ = io.Copy(io.Discard, part)
			_ = part.Close()
			continue
		}
		if part.FormName() != "upload" {
			_ = part.Close()
			writeError(w, frontError(http.StatusOK, "1630", "Unexpected field"))
			return
		}
		if !hasFile {
			b, rerr := io.ReadAll(part)
			_ = part.Close()
			if rerr != nil {
				writeError(w, engineError("-1"))
				return
			}
			hasFile = true
			filename = filepath.Base(strings.TrimSpace(part.FileName()))
			mimeType = strings.TrimSpace(part.Header.Get("Content-Type"))
			fileData = b
		} else {
			_, _ = io.Copy(io.Discard, part)
			_ = part.Close()
		}
	}
	if !hasFile {
		writeError(w, frontError(http.StatusBadRequest, "10", "Request validation failed: Parameter (upload) is required"))
		return
	}

	if mimeType == "" || strings.EqualFold(mimeType, "application/octet-stream") {
		if ext := filepath.Ext(filename); ext != "" {
			if guessed := mime.TypeByExtension(ext); guessed != "" {
				mimeType = guessed
			}
		}
		if mimeType == "" {
			mimeType = http.DetectContentType(fileData)
		}
	}
	sum := sha256.Sum256(fileData)
	metaEntry := containermeta.Entry{
		Filename:  filename,
		MimeType:  mimeType,
		SizeBytes: int64(len(fileData)),
		SHA256:    hex.EncodeToString(sum[:]),
	}

	if opts.Global {
		b64 := base64.StdEncoding.EncodeToString(fileData)
		th := hashToken(token)
		h.globalsMu.Lock()
		if h.globals == nil {
			h.globals = make(map[string]map[globalKey]sessionGlobalValue)
		}
		sessGlobals := h.globals[th]
		if sessGlobals == nil {
			sessGlobals = make(map[globalKey]sessionGlobalValue)
			h.globals[th] = sessGlobals
		}
		entryCopy := metaEntry
		sessGlobals[globalKey{
			table: strings.ToLower(layout.Table),
			col:   strings.ToLower(col.Name),
			rep:   rep,
		}] = sessionGlobalValue{
			value:          b64,
			containerBytes: fileData,
			containerMeta:  &entryCopy,
		}
		h.globalsMu.Unlock()

		writeOK(w, Object{{"modId", strconv.FormatInt(ident.ModID, 10)}}, true)
		return
	}

	repKey := repetition.Key(col.Name, rep)
	var storedVal interface{}
	if rep == 1 {
		storedVal = fileData
	} else {
		storedVal = base64.StdEncoding.EncodeToString(fileData)
	}
	updates := map[string]interface{}{
		repKey: storedVal,
	}
	var upErr error
	if modIDFilter != nil {
		_, upErr = dataSvc.UpdateRowIfModID(ctx, layout.Table, rowID, *modIDFilter, updates)
	} else {
		_, upErr = dataSvc.UpdateRow(ctx, layout.Table, rowID, updates)
	}
	if errors.Is(upErr, data.ErrModIDMismatch) {
		writeError(w, engineError("306"))
		return
	}
	if upErr != nil {
		writeError(w, engineError("-1"))
		return
	}

	if err := containermeta.Put(ctx, driver.DB(), driver.Dialect(), layout.Table, rowID, map[string]containermeta.Entry{
		repKey: metaEntry,
	}); err != nil {
		writeError(w, engineError("-1"))
		return
	}

	newIdent, idErr := dataSvc.RecordIdentity(ctx, layout.Table, rowID)
	if idErr != nil {
		writeError(w, engineError("-1"))
		return
	}
	writeOK(w, Object{{"modId", strconv.FormatInt(newIdent.ModID, 10)}}, true)
}
