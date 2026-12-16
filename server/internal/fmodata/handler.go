package fmodata

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/file4base/file4base-app/server/internal/auth"
	"github.com/file4base/file4base-app/server/internal/data"
	"github.com/file4base/file4base-app/server/internal/dbal"
	"github.com/file4base/file4base-app/server/internal/fmdapi"
	"github.com/file4base/file4base-app/server/internal/schema"
	"github.com/file4base/file4base-app/server/internal/sourcetext"
	"github.com/file4base/file4base-app/server/internal/validation"
)

const odataPrefix = "/fmi/odata/v4"

// Handler serves FileMaker OData v4 endpoints under /fmi/odata/v4.
type Handler struct {
	cfg  fmdapi.Config
	deps fmdapi.Deps
}

// New constructs an OData v4 handler with the same database aliases and auth
// dependencies configured for the FileMaker Data API.
func New(cfg fmdapi.Config, deps fmdapi.Deps) *Handler {
	if cfg.MaxBodyBytes <= 0 {
		cfg.MaxBodyBytes = fmdapi.DefaultMaxBodyBytes
	}
	if deps.ClientIP == nil {
		deps.ClientIP = func(r *http.Request) string { return r.RemoteAddr }
	}
	return &Handler{cfg: cfg, deps: deps}
}

type odataAuthCtx struct {
	database string
	driver   dbal.DatabaseDriver
	svc      *schema.Service
	dataSvc  *data.Service
	user     *schema.AuthUser
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("OData-Version", "4.0")
	w.Header().Set("Cache-Control", "no-cache")

	path := strings.TrimPrefix(r.URL.Path, odataPrefix)
	path = strings.TrimPrefix(path, "/")
	path = strings.TrimSuffix(path, "/")
	if path == "" {
		writeODataError(w, http.StatusNotFound, "404", "Database name is required in OData path")
		return
	}

	parts := strings.Split(path, "/")
	dbAliasName, err := url.PathUnescape(parts[0])
	if err != nil {
		writeODataError(w, http.StatusBadRequest, "400", "Invalid database name in path")
		return
	}

	ac, ok := h.authenticate(w, r, dbAliasName)
	if !ok {
		return
	}

	// Service document: GET /fmi/odata/v4/{database}
	if len(parts) == 1 {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			writeODataError(w, http.StatusMethodNotAllowed, "405", "Method not allowed")
			return
		}
		h.serveServiceDocument(w, r, ac)
		return
	}

	seg1, err := url.PathUnescape(parts[1])
	if err != nil {
		writeODataError(w, http.StatusBadRequest, "400", "Invalid resource name")
		return
	}

	// Metadata document: GET /fmi/odata/v4/{database}/$metadata
	if len(parts) == 2 && seg1 == "$metadata" {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			writeODataError(w, http.StatusMethodNotAllowed, "405", "Method not allowed")
			return
		}
		h.serveMetadata(w, r, ac)
		return
	}

	// Collection count: GET /fmi/odata/v4/{database}/{entitySet}/$count
	if len(parts) == 3 && parts[2] == "$count" {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			writeODataError(w, http.StatusMethodNotAllowed, "405", "Method not allowed")
			return
		}
		h.serveCount(w, r, ac, seg1)
		return
	}

	if len(parts) > 2 {
		writeODataError(w, http.StatusNotFound, "404", "Resource not found")
		return
	}

	// Single entity: {entitySet}({key})
	if idx := strings.Index(seg1, "("); idx > 0 && strings.HasSuffix(seg1, ")") {
		entitySet := seg1[:idx]
		rawKey := seg1[idx+1 : len(seg1)-1]
		switch r.Method {
		case http.MethodGet, http.MethodHead:
			h.serveSingleEntity(w, r, ac, entitySet, rawKey)
		case http.MethodPatch:
			h.patchEntity(w, r, ac, entitySet, rawKey)
		case http.MethodDelete:
			h.deleteEntity(w, r, ac, entitySet, rawKey)
		default:
			writeODataError(w, http.StatusMethodNotAllowed, "405", "Method not allowed")
		}
		return
	}

	// Entity set collection: {entitySet}
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		h.serveCollection(w, r, ac, seg1)
	case http.MethodPost:
		h.createEntity(w, r, ac, seg1)
	default:
		writeODataError(w, http.StatusMethodNotAllowed, "405", "Method not allowed")
	}
}

func (h *Handler) resolveDatabase(alias string) (string, bool) {
	for _, a := range h.cfg.Databases {
		if strings.EqualFold(a.Name, alias) {
			return a.Database, true
		}
	}
	return "", false
}

func (h *Handler) authenticate(w http.ResponseWriter, r *http.Request, alias string) (*odataAuthCtx, bool) {
	ctx := r.Context()
	dbName, ok := h.resolveDatabase(alias)
	if !ok {
		writeODataError(w, http.StatusNotFound, "404", "Database not found")
		return nil, false
	}
	_, exists, err := h.deps.Databases.LookupDatabase(ctx, dbName)
	if err != nil {
		writeODataError(w, http.StatusInternalServerError, "500", "Database lookup failed")
		return nil, false
	}
	if !exists {
		writeODataError(w, http.StatusNotFound, "404", "Database not found")
		return nil, false
	}
	driver, err := h.deps.Databases.DriverFor(ctx, dbName)
	if err != nil {
		writeODataError(w, http.StatusInternalServerError, "500", "Failed opening database")
		return nil, false
	}
	svc := schema.NewService(driver)
	if !svc.HasSystemCatalog(ctx) {
		writeODataError(w, http.StatusNotFound, "404", "Database catalog not initialized")
		return nil, false
	}

	username, password, hasBasic := r.BasicAuth()
	if !hasBasic || strings.TrimSpace(username) == "" {
		w.Header().Set("WWW-Authenticate", `Basic realm="File4Base OData"`)
		writeODataError(w, http.StatusUnauthorized, "401", "HTTP Basic credentials are required")
		return nil, false
	}

	clientIP := h.deps.ClientIP(r)
	throttleKey := auth.LoginThrottleKey(dbName, username, clientIP)
	if h.deps.Throttle != nil {
		if allowed, _ := h.deps.Throttle.Allow(throttleKey); !allowed {
			writeODataError(w, http.StatusTooManyRequests, "429", "Too many authentication attempts")
			return nil, false
		}
	}
	if err := svc.EnsureSystemTables(ctx); err != nil {
		writeODataError(w, http.StatusInternalServerError, "500", "Database error")
		return nil, false
	}
	if h.deps.ServerAccounts != nil && !strings.Contains(username, "@") {
		reaches, err := h.deps.ServerAccounts.ServerAccountReaches(ctx, username, dbName)
		if err != nil {
			writeODataError(w, http.StatusInternalServerError, "500", "Authentication check failed")
			return nil, false
		}
		if reaches {
			if h.deps.Throttle != nil {
				h.deps.Throttle.Fail(throttleKey)
			}
			schema.BurnPasswordCheck(password)
			writeODataError(w, http.StatusUnauthorized, "401", "Server accounts cannot authenticate via OData")
			return nil, false
		}
	}

	user, err := svc.Authenticate(ctx, username, password)
	if err != nil {
		if h.deps.Throttle != nil && !errors.Is(err, schema.ErrMFARequired) {
			h.deps.Throttle.Fail(throttleKey)
		}
		writeODataError(w, http.StatusUnauthorized, "401", "Invalid credentials")
		return nil, false
	}
	if h.deps.Throttle != nil {
		h.deps.Throttle.Succeed(throttleKey)
	}
	if schema.IsServerAccountMirror(user.ID) {
		writeODataError(w, http.StatusUnauthorized, "401", "Server accounts cannot authenticate via OData")
		return nil, false
	}

	allowed, err := svc.AccountAllowsFMOData(ctx, user.ID)
	if err != nil {
		writeODataError(w, http.StatusInternalServerError, "500", "Privilege check failed")
		return nil, false
	}
	if !allowed {
		writeODataError(w, http.StatusForbidden, "403", "Account does not have OData (fmodata) privilege")
		return nil, false
	}

	return &odataAuthCtx{
		database: dbName,
		driver:   driver,
		svc:      svc,
		dataSvc:  data.NewService(driver).WithAccount(user.Username),
		user:     user,
	}, true
}

func (h *Handler) resolveReadableTable(ctx context.Context, ac *odataAuthCtx, entitySet string) (*schema.TableMetadata, map[string]string, error) {
	tables, err := ac.svc.ListTables(ctx)
	if err != nil {
		return nil, nil, err
	}
	var tbl *schema.TableMetadata
	for i := range tables {
		if strings.EqualFold(tables[i].Name, entitySet) ||
			(tables[i].DisplayName != "" && strings.EqualFold(tables[i].DisplayName, entitySet)) {
			tbl = &tables[i]
			break
		}
	}
	if tbl == nil {
		return nil, nil, errEntitySetNotFound
	}
	lvl, err := ac.svc.TableAccess(ctx, ac.user.ID, tbl.Name)
	if err != nil {
		return nil, nil, err
	}
	if lvl == schema.AccessNone {
		return nil, nil, errForbiddenTable
	}
	restricted, err := ac.svc.RestrictedFields(ctx, ac.user.ID, tbl.Name)
	if err != nil {
		return nil, nil, err
	}
	return tbl, restricted, nil
}

var (
	errEntitySetNotFound = errors.New("entity set not found")
	errForbiddenTable    = errors.New("table access denied")
)

func entitySetName(tbl schema.TableMetadata) string {
	if tbl.DisplayName != "" {
		return tbl.DisplayName
	}
	return tbl.Name
}

func propName(c schema.ColumnMetadata) string {
	if c.DisplayName != "" {
		return c.DisplayName
	}
	return c.Name
}

func contextURLPrefix(r *http.Request, db string) string {
	return fmt.Sprintf("%s/%s/$metadata", odataPrefix, url.PathEscape(db))
}

func (h *Handler) serveServiceDocument(w http.ResponseWriter, r *http.Request, ac *odataAuthCtx) {
	ctx := r.Context()
	tables, err := ac.svc.ListTables(ctx)
	if err != nil {
		writeODataError(w, http.StatusInternalServerError, "500", "Failed reading tables")
		return
	}
	type item struct {
		Name string `json:"name"`
		Kind string `json:"kind"`
		URL  string `json:"url"`
	}
	sets := make([]item, 0, len(tables))
	for _, t := range tables {
		lvl, lerr := ac.svc.TableAccess(ctx, ac.user.ID, t.Name)
		if lerr != nil || lvl == schema.AccessNone {
			continue
		}
		name := entitySetName(t)
		sets = append(sets, item{Name: name, Kind: "EntitySet", URL: url.PathEscape(name)})
	}
	sort.Slice(sets, func(i, j int) bool { return sets[i].Name < sets[j].Name })
	writeODataJSON(w, http.StatusOK, map[string]any{
		"@odata.context": contextURLPrefix(r, ac.database),
		"value":          sets,
	})
}

func (h *Handler) serveMetadata(w http.ResponseWriter, r *http.Request, ac *odataAuthCtx) {
	ctx := r.Context()
	tables, err := ac.svc.ListTables(ctx)
	if err != nil {
		writeODataError(w, http.StatusInternalServerError, "500", "Failed reading tables")
		return
	}
	sort.Slice(tables, func(i, j int) bool { return entitySetName(tables[i]) < entitySetName(tables[j]) })

	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="utf-8"?>`)
	b.WriteString(`<edmx:Edmx Version="4.0" xmlns:edmx="http://docs.oasis-open.org/odata/ns/edmx">`)
	b.WriteString(`<edmx:DataServices>`)
	b.WriteString(`<Schema Namespace="File4Base" xmlns="http://docs.oasis-open.org/odata/ns/edm">`)

	var entitySets strings.Builder
	for _, tbl := range tables {
		lvl, lerr := ac.svc.TableAccess(ctx, ac.user.ID, tbl.Name)
		if lerr != nil || lvl == schema.AccessNone {
			continue
		}
		restricted, rerr := ac.svc.RestrictedFields(ctx, ac.user.ID, tbl.Name)
		if rerr != nil {
			continue
		}
		name := entitySetName(tbl)
		escapedName := xmlEscape(name)
		b.WriteString(fmt.Sprintf(`<EntityType Name="%s"><Key><PropertyRef Name="id"/></Key>`, escapedName))
		hasID := false
		for _, c := range tbl.Columns {
			if restricted[c.Name] == schema.FieldNoAccess {
				continue
			}
			pn := propName(c)
			if strings.EqualFold(pn, "id") {
				hasID = true
			}
			b.WriteString(fmt.Sprintf(`<Property Name="%s" Type="%s"/>`, xmlEscape(pn), edmType(c.FieldType)))
		}
		if !hasID {
			b.WriteString(`<Property Name="id" Type="Edm.String"/>`)
		}
		b.WriteString(`</EntityType>`)
		entitySets.WriteString(fmt.Sprintf(`<EntitySet Name="%s" EntityType="File4Base.%s"/>`, escapedName, escapedName))
	}

	b.WriteString(`<EntityContainer Name="Container">`)
	b.WriteString(entitySets.String())
	b.WriteString(`</EntityContainer></Schema></edmx:DataServices></edmx:Edmx>`)

	w.Header().Set("Content-Type", "application/xml; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, b.String())
}

func xmlEscape(s string) string {
	var b strings.Builder
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

func edmType(ft dbal.AgnosticFieldType) string {
	switch ft {
	case dbal.FieldTypeNumber:
		return "Edm.Decimal"
	case dbal.FieldTypeDate:
		return "Edm.Date"
	case dbal.FieldTypeTimestamp:
		return "Edm.DateTimeOffset"
	case dbal.FieldTypeBoolean:
		return "Edm.Boolean"
	case dbal.FieldTypeContainer:
		return "Edm.Binary"
	default:
		return "Edm.String"
	}
}

func (h *Handler) resolveColumnMap(tbl *schema.TableMetadata, restricted map[string]string) (byName map[string]schema.ColumnMetadata, resolveField func(string) (string, bool, bool)) {
	byName = make(map[string]schema.ColumnMetadata, len(tbl.Columns)*2)
	for _, c := range tbl.Columns {
		byName[strings.ToLower(c.Name)] = c
		if c.DisplayName != "" {
			byName[strings.ToLower(c.DisplayName)] = c
		}
	}
	resolveField = func(ref string) (string, bool, bool) {
		k := strings.ToLower(strings.TrimSpace(ref))
		if k == "id" {
			return "id", true, false
		}
		col, ok := byName[k]
		if !ok {
			return "", false, false
		}
		if restricted[col.Name] == schema.FieldNoAccess {
			return col.Name, true, true
		}
		return col.Name, true, false
	}
	return byName, resolveField
}

func (h *Handler) loadAllTableRows(ctx context.Context, ac *odataAuthCtx, tableName string) ([]map[string]any, error) {
	var all []map[string]any
	for offset := 0; ; offset += data.MaxPageSize {
		page, err := ac.dataSvc.ListRows(ctx, tableName, data.QueryOptions{
			Limit:  data.MaxPageSize,
			Offset: offset,
			SortBy: "id",
		})
		if err != nil {
			return nil, err
		}
		if len(page) == 0 {
			break
		}
		_ = ac.dataSvc.AttachSourceText(ctx, tableName, page)
		all = append(all, page...)
		if len(page) < data.MaxPageSize {
			break
		}
	}
	return all, nil
}

func (h *Handler) queryEntities(w http.ResponseWriter, r *http.Request, ac *odataAuthCtx, entitySet string, allowCount bool) (*schema.TableMetadata, map[string]string, []map[string]any, queryOptions, bool) {
	ctx := r.Context()
	tbl, restricted, err := h.resolveReadableTable(ctx, ac, entitySet)
	if errors.Is(err, errEntitySetNotFound) {
		writeODataError(w, http.StatusNotFound, "404", "Entity set not found")
		return nil, nil, nil, queryOptions{}, false
	}
	if errors.Is(err, errForbiddenTable) {
		writeODataError(w, http.StatusForbidden, "403", "Table access denied")
		return nil, nil, nil, queryOptions{}, false
	}
	if err != nil {
		writeODataError(w, http.StatusInternalServerError, "500", "Failed reading table metadata")
		return nil, nil, nil, queryOptions{}, false
	}

	opts, err := parseQueryOptions(r.URL.Query(), allowCount)
	if err != nil {
		writeODataError(w, http.StatusBadRequest, "400", err.Error())
		return nil, nil, nil, queryOptions{}, false
	}

	_, resolveField := h.resolveColumnMap(tbl, restricted)
	for _, ref := range opts.referencedFields() {
		_, exists, denied := resolveField(ref)
		if !exists {
			writeODataError(w, http.StatusBadRequest, "400", fmt.Sprintf("Unknown field %q", ref))
			return nil, nil, nil, queryOptions{}, false
		}
		if denied {
			writeODataError(w, http.StatusForbidden, "403", fmt.Sprintf("Field %q access is denied", ref))
			return nil, nil, nil, queryOptions{}, false
		}
	}

	rows, err := h.loadAllTableRows(ctx, ac, tbl.Name)
	if err != nil {
		writeODataError(w, http.StatusInternalServerError, "500", "Failed reading records")
		return nil, nil, nil, queryOptions{}, false
	}

	resolvePlain := func(ref string) (string, bool) {
		colKey, exists, denied := resolveField(ref)
		return colKey, exists && !denied
	}

	var matched []map[string]any
	if opts.Filter == nil {
		matched = rows
	} else {
		matched = make([]map[string]any, 0, len(rows))
		for _, row := range rows {
			okMatch, ferr := opts.Filter.eval(row, resolvePlain)
			if ferr != nil {
				writeODataError(w, http.StatusBadRequest, "400", ferr.Error())
				return nil, nil, nil, queryOptions{}, false
			}
			if okMatch {
				matched = append(matched, row)
			}
		}
	}

	if len(opts.OrderBy) > 0 {
		sort.SliceStable(matched, func(i, j int) bool {
			for _, term := range opts.OrderBy {
				k, _ := resolvePlain(term.Field)
				cmp := compareAny(matched[i][k], matched[j][k])
				if cmp == 0 {
					continue
				}
				if term.Desc {
					return cmp > 0
				}
				return cmp < 0
			}
			return false
		})
	}
	return tbl, restricted, matched, opts, true
}

func (h *Handler) serveCount(w http.ResponseWriter, r *http.Request, ac *odataAuthCtx, entitySet string) {
	_, _, matched, _, ok := h.queryEntities(w, r, ac, entitySet, false)
	if !ok {
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, strconv.Itoa(len(matched)))
}

func (h *Handler) serveCollection(w http.ResponseWriter, r *http.Request, ac *odataAuthCtx, entitySet string) {
	tbl, restricted, matched, opts, ok := h.queryEntities(w, r, ac, entitySet, true)
	if !ok {
		return
	}
	total := len(matched)
	start := min(opts.Skip, total)
	end := total
	if opts.Top != nil && start+*opts.Top < end {
		end = start + *opts.Top
	}
	paged := matched[start:end]

	entities := make([]map[string]any, 0, len(paged))
	for _, row := range paged {
		entities = append(entities, formatEntity(tbl, restricted, row, opts.Select))
	}
	body := map[string]any{
		"@odata.context": fmt.Sprintf("%s#%s", contextURLPrefix(r, ac.database), url.PathEscape(entitySetName(*tbl))),
		"value":          entities,
	}
	if opts.Count {
		body["@odata.count"] = total
	}
	writeODataJSON(w, http.StatusOK, body)
}

func (h *Handler) findRowByKey(ctx context.Context, ac *odataAuthCtx, tableName, rawKey string) (map[string]any, string, error) {
	trimmed := strings.TrimSpace(rawKey)
	if len(trimmed) >= 2 && strings.HasPrefix(trimmed, "'") && strings.HasSuffix(trimmed, "'") {
		trimmed = strings.ReplaceAll(trimmed[1:len(trimmed)-1], "''", "'")
	}
	if trimmed == "" {
		return nil, "", data.ErrRecordNotFound
	}
	// First try direct UUID/primary-key lookup, then numeric FileMaker recordId.
	row, err := ac.dataSvc.GetRow(ctx, tableName, trimmed)
	if err == nil {
		return row, trimmed, nil
	}
	if recID, perr := strconv.ParseInt(trimmed, 10, 64); perr == nil && recID > 0 {
		if rowID, ferr := ac.dataSvc.FindByRecordID(ctx, tableName, recID); ferr == nil {
			row, err := ac.dataSvc.GetRow(ctx, tableName, rowID)
			if err == nil {
				return row, rowID, nil
			}
		}
	}
	return nil, "", data.ErrRecordNotFound
}

func (h *Handler) serveSingleEntity(w http.ResponseWriter, r *http.Request, ac *odataAuthCtx, entitySet, rawKey string) {
	ctx := r.Context()
	tbl, restricted, err := h.resolveReadableTable(ctx, ac, entitySet)
	if errors.Is(err, errEntitySetNotFound) {
		writeODataError(w, http.StatusNotFound, "404", "Entity set not found")
		return
	}
	if errors.Is(err, errForbiddenTable) {
		writeODataError(w, http.StatusForbidden, "403", "Table access denied")
		return
	}
	if err != nil {
		writeODataError(w, http.StatusInternalServerError, "500", "Failed reading table")
		return
	}
	opts, err := parseQueryOptions(r.URL.Query(), false)
	if err != nil {
		writeODataError(w, http.StatusBadRequest, "400", err.Error())
		return
	}
	_, resolveField := h.resolveColumnMap(tbl, restricted)
	for _, ref := range opts.Select {
		_, exists, denied := resolveField(ref)
		if !exists {
			writeODataError(w, http.StatusBadRequest, "400", fmt.Sprintf("Unknown field %q", ref))
			return
		}
		if denied {
			writeODataError(w, http.StatusForbidden, "403", fmt.Sprintf("Field %q access is denied", ref))
			return
		}
	}

	row, _, err := h.findRowByKey(ctx, ac, tbl.Name, rawKey)
	if err != nil {
		writeODataError(w, http.StatusNotFound, "404", "Entity not found")
		return
	}
	_ = ac.dataSvc.AttachSourceText(ctx, tbl.Name, []map[string]any{row})
	entity := formatEntity(tbl, restricted, row, opts.Select)
	entity["@odata.context"] = fmt.Sprintf("%s#%s/$entity", contextURLPrefix(r, ac.database), url.PathEscape(entitySetName(*tbl)))
	writeODataJSON(w, http.StatusOK, entity)
}

func (h *Handler) createEntity(w http.ResponseWriter, r *http.Request, ac *odataAuthCtx, entitySet string) {
	ctx := r.Context()
	tbl, restricted, err := h.resolveReadableTable(ctx, ac, entitySet)
	if errors.Is(err, errEntitySetNotFound) {
		writeODataError(w, http.StatusNotFound, "404", "Entity set not found")
		return
	}
	if errors.Is(err, errForbiddenTable) {
		writeODataError(w, http.StatusForbidden, "403", "Table access denied")
		return
	}
	if err != nil {
		writeODataError(w, http.StatusInternalServerError, "500", "Failed reading table")
		return
	}
	canCreate, _, _, err := ac.svc.TableRights(ctx, ac.user.ID, tbl.Name)
	if err != nil {
		writeODataError(w, http.StatusInternalServerError, "500", "Privilege check failed")
		return
	}
	if !canCreate {
		writeODataError(w, http.StatusForbidden, "403", "Create access denied")
		return
	}
	payload, ok := h.readJSONMap(w, r)
	if !ok {
		return
	}
	values, code, msg := mapInputFields(tbl, restricted, payload)
	if code != "" {
		writeODataError(w, statusFromCode(code), code, msg)
		return
	}
	created, err := ac.dataSvc.InsertRow(ctx, tbl.Name, values)
	if err != nil {
		status, errCode, errMsg := mapDataWriteError(err)
		writeODataError(w, status, errCode, errMsg)
		return
	}
	entity := formatEntity(tbl, restricted, created, nil)
	entity["@odata.context"] = fmt.Sprintf("%s#%s/$entity", contextURLPrefix(r, ac.database), url.PathEscape(entitySetName(*tbl)))
	writeODataJSON(w, http.StatusCreated, entity)
}

func (h *Handler) patchEntity(w http.ResponseWriter, r *http.Request, ac *odataAuthCtx, entitySet, rawKey string) {
	ctx := r.Context()
	tbl, restricted, err := h.resolveReadableTable(ctx, ac, entitySet)
	if errors.Is(err, errEntitySetNotFound) {
		writeODataError(w, http.StatusNotFound, "404", "Entity set not found")
		return
	}
	if errors.Is(err, errForbiddenTable) {
		writeODataError(w, http.StatusForbidden, "403", "Table access denied")
		return
	}
	if err != nil {
		writeODataError(w, http.StatusInternalServerError, "500", "Failed reading table")
		return
	}
	_, canEdit, _, err := ac.svc.TableRights(ctx, ac.user.ID, tbl.Name)
	if err != nil {
		writeODataError(w, http.StatusInternalServerError, "500", "Privilege check failed")
		return
	}
	if !canEdit {
		writeODataError(w, http.StatusForbidden, "403", "Edit access denied")
		return
	}
	_, rowID, err := h.findRowByKey(ctx, ac, tbl.Name, rawKey)
	if err != nil {
		writeODataError(w, http.StatusNotFound, "404", "Entity not found")
		return
	}
	payload, ok := h.readJSONMap(w, r)
	if !ok {
		return
	}
	values, code, msg := mapInputFields(tbl, restricted, payload)
	if code != "" {
		writeODataError(w, statusFromCode(code), code, msg)
		return
	}
	updated, err := ac.dataSvc.UpdateRow(ctx, tbl.Name, rowID, values)
	if err != nil {
		status, errCode, errMsg := mapDataWriteError(err)
		writeODataError(w, status, errCode, errMsg)
		return
	}
	entity := formatEntity(tbl, restricted, updated, nil)
	entity["@odata.context"] = fmt.Sprintf("%s#%s/$entity", contextURLPrefix(r, ac.database), url.PathEscape(entitySetName(*tbl)))
	writeODataJSON(w, http.StatusOK, entity)
}

func (h *Handler) deleteEntity(w http.ResponseWriter, r *http.Request, ac *odataAuthCtx, entitySet, rawKey string) {
	ctx := r.Context()
	tbl, _, err := h.resolveReadableTable(ctx, ac, entitySet)
	if errors.Is(err, errEntitySetNotFound) {
		writeODataError(w, http.StatusNotFound, "404", "Entity set not found")
		return
	}
	if errors.Is(err, errForbiddenTable) {
		writeODataError(w, http.StatusForbidden, "403", "Table access denied")
		return
	}
	if err != nil {
		writeODataError(w, http.StatusInternalServerError, "500", "Failed reading table")
		return
	}
	_, _, canDelete, err := ac.svc.TableRights(ctx, ac.user.ID, tbl.Name)
	if err != nil {
		writeODataError(w, http.StatusInternalServerError, "500", "Privilege check failed")
		return
	}
	if !canDelete {
		writeODataError(w, http.StatusForbidden, "403", "Delete access denied")
		return
	}
	_, rowID, err := h.findRowByKey(ctx, ac, tbl.Name, rawKey)
	if err != nil {
		writeODataError(w, http.StatusNotFound, "404", "Entity not found")
		return
	}
	if err := ac.dataSvc.DeleteRow(ctx, tbl.Name, rowID); err != nil {
		status, errCode, errMsg := mapDataWriteError(err)
		writeODataError(w, status, errCode, errMsg)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) readJSONMap(w http.ResponseWriter, r *http.Request) (map[string]any, bool) {
	r.Body = http.MaxBytesReader(w, r.Body, h.cfg.MaxBodyBytes)
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		writeODataError(w, http.StatusBadRequest, "400", "Failed reading request body")
		return nil, false
	}
	var out map[string]any
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.UseNumber()
	if err := dec.Decode(&out); err != nil || out == nil {
		writeODataError(w, http.StatusBadRequest, "400", "Request body must be a JSON object")
		return nil, false
	}
	return out, true
}

func mapInputFields(tbl *schema.TableMetadata, restricted map[string]string, payload map[string]any) (map[string]any, string, string) {
	byName := make(map[string]schema.ColumnMetadata, len(tbl.Columns)*2)
	for _, c := range tbl.Columns {
		byName[strings.ToLower(c.Name)] = c
		if c.DisplayName != "" {
			byName[strings.ToLower(c.DisplayName)] = c
		}
	}
	out := make(map[string]any, len(payload))
	for k, v := range payload {
		if strings.HasPrefix(k, "@odata.") {
			continue
		}
		if strings.EqualFold(k, "id") {
			continue
		}
		col, ok := byName[strings.ToLower(k)]
		if !ok {
			return nil, "400", fmt.Sprintf("Unknown field %q", k)
		}
		if acc := restricted[col.Name]; acc == schema.FieldNoAccess || acc == schema.FieldViewOnly {
			return nil, "403", fmt.Sprintf("Field %q cannot be modified", k)
		}
		if col.FieldType == dbal.FieldTypeContainer {
			if s, ok := v.(string); ok {
				b, err := base64.StdEncoding.DecodeString(s)
				if err != nil {
					return nil, "400", fmt.Sprintf("Container field %q must be base64", k)
				}
				out[col.Name] = b
				continue
			}
		}
		out[col.Name] = v
	}
	return out, "", ""
}

func formatEntity(tbl *schema.TableMetadata, restricted map[string]string, row map[string]any, selectFields []string) map[string]any {
	selected := map[string]bool{}
	for _, s := range selectFields {
		selected[strings.ToLower(strings.TrimSpace(s))] = true
	}
	texts, _ := row[sourcetext.Key].(map[string]string)

	out := make(map[string]any, len(tbl.Columns)+1)
	if len(selected) == 0 || selected["id"] {
		if id, ok := row["id"]; ok {
			out["id"] = id
		}
	}
	for _, c := range tbl.Columns {
		if restricted[c.Name] == schema.FieldNoAccess {
			continue
		}
		pn := propName(c)
		if len(selected) > 0 && !selected[strings.ToLower(c.Name)] && !selected[strings.ToLower(pn)] {
			continue
		}
		v := row[c.Name]
		if t, ok := texts[c.Name]; ok && t != "" {
			v = t
		} else if tm, ok := v.(time.Time); ok {
			if c.FieldType == dbal.FieldTypeDate {
				v = tm.UTC().Format("2006-01-02")
			} else {
				v = tm.UTC().Format(time.RFC3339)
			}
		}
		out[pn] = v
	}
	return out
}

func statusFromCode(code string) int {
	if code == "403" {
		return http.StatusForbidden
	}
	return http.StatusBadRequest
}

func mapDataWriteError(err error) (int, string, string) {
	if errors.Is(err, data.ErrRecordNotFound) {
		return http.StatusNotFound, "404", "Entity not found"
	}
	var ve *validation.Error
	if errors.As(err, &ve) {
		return http.StatusUnprocessableEntity, "422", ve.Message
	}
	var perm *data.PermissionError
	if errors.As(err, &perm) || errors.Is(err, data.ErrNoPermission) {
		return http.StatusForbidden, "403", "Insufficient privileges"
	}
	if errors.Is(err, data.ErrInvalidValue) {
		return http.StatusBadRequest, "400", err.Error()
	}
	return http.StatusInternalServerError, "500", "Write failed"
}

func writeODataJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; odata.metadata=minimal; charset=utf-8")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(payload)
}

func writeODataError(w http.ResponseWriter, status int, code, message string) {
	writeODataJSON(w, status, map[string]any{
		"error": map[string]string{
			"code":    code,
			"message": message,
		},
	})
}
