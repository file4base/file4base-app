package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/file4base/file4base-app/server/internal/control"
	"github.com/file4base/file4base-app/server/internal/dbal"
	"github.com/file4base/file4base-app/server/internal/telemetry"
	"github.com/go-chi/chi/v5"
)

// maxServerAccountRequestBytes bounds one server-account request body.
const maxServerAccountRequestBytes = 1 << 16

// maxGrantBatchBytes bounds a POST /grants/batch body: an overview of a few
// dozen accounts by a few dozen databases.
const maxGrantBatchBytes = 1 << 21

// maxGrantBatchChanges bounds the changes of one batch.
const maxGrantBatchChanges = 10000

// The server access API (docs/specs/server_access_model.md, section 4, and
// docs/api/API_REFERENCE.md, "Server accounts"): accounts, server roles and
// grants. Every route needs administer_server (a super-owner session, or a
// console session of an administer_server account); the manage_accounts
// delegation is reserved, so no bounded delegate exists yet.
// A password is accepted on write and never returned.

// effectiveAccessPath takes the database it reports on as ?database=, as
// spec 4 names it; requestedDatabase does not read that one as the database
// the session must be bound to.
const effectiveAccessPath = "/api/v1/server/access/effective"

// registerServerAccountRoutes mounts the server access routes under /api/v1/server.
func (h *ServerAdminHandler) registerServerAccountRoutes(r chi.Router) {
	r.Group(func(r chi.Router) {
		r.Use(RequireSuperOwner)
		r.Get("/access-model", h.GetAccessModel)
		r.Get("/accounts", h.ListServerAccounts)
		r.Post("/accounts", h.CreateServerAccount)
		r.Get("/accounts/{id}", h.GetServerAccount)
		r.Patch("/accounts/{id}", h.UpdateServerAccount)
		r.Delete("/accounts/{id}", h.DeleteServerAccount)
		r.Put("/accounts/{id}/password", h.SetServerAccountPassword)
		r.Put("/accounts/{id}/roles", h.SetServerAccountRoles)
		r.Get("/accounts/{id}/grants", h.ListAccountGrants)
		r.Put("/accounts/{id}/grants", h.ReplaceAccountGrants)
		r.Put("/accounts/{id}/grants/{database}", h.PutAccountGrant)
		r.Delete("/accounts/{id}/grants/{database}", h.DeleteAccountGrant)
		r.Get("/accounts/{id}/access", h.AccountAccess)
		r.Get("/groups/{id}/grants", h.ListGroupGrants)
		r.Put("/groups/{id}/grants", writeGroupsReserved)
		r.Put("/groups/{id}/grants/{database}", writeGroupsReserved)
		r.Delete("/groups/{id}/grants/{database}", writeGroupsReserved)
		r.Get("/databases/{database}/grants", h.DatabaseGrants)
		r.Get("/databases/{database}/access", h.DatabaseAccess)
		r.Get("/access/effective", h.EffectiveAccess)
		r.Get("/access/matrix", h.AccessMatrix)
		r.Post("/grants/batch", h.BatchGrants)
	})
}

// --- request shapes -------------------------------------------------------

type createServerAccountRequest struct {
	Name       string          `json:"name"`
	Password   string          `json:"password"`
	Active     *bool           `json:"active"`
	Roles      []string        `json:"roles"`
	AuthMethod string          `json:"auth_method"`
	MFA        json.RawMessage `json:"mfa"`
}

type updateServerAccountRequest struct {
	Name       *string         `json:"name"`
	Active     *bool           `json:"active"`
	AuthMethod string          `json:"auth_method"`
	MFA        json.RawMessage `json:"mfa"`
}

type setServerAccountPasswordRequest struct {
	Password string `json:"password"`
	// MustChangePassword makes the holder choose a new password before any
	// session opens.
	MustChangePassword bool `json:"must_change_password"`
}

type setServerAccountRolesRequest struct {
	Roles []string `json:"roles"`
}

type replaceGrantsRequest struct {
	Grants []control.Grant `json:"grants"`
}

type grantBatchChange struct {
	Principal control.Principal `json:"principal"`
	Database  string            `json:"database"`
	Grant     json.RawMessage   `json:"grant"`
	Revision  *int64            `json:"revision"`
}

type grantBatchRequest struct {
	Changes []grantBatchChange `json:"changes"`
}

// --- responses ------------------------------------------------------------

type pagination struct {
	Page       int `json:"page"`
	PageSize   int `json:"page_size"`
	TotalCount int `json:"total_count"`
	TotalPages int `json:"total_pages"`
}

type listResponse struct {
	Data       any        `json:"data"`
	Pagination pagination `json:"pagination"`
}

type accountWithWarnings struct {
	*control.ServerAccount
	Warnings []nameCollision `json:"warnings,omitempty"`
}

type grantsResponse struct {
	Account  *control.ServerAccount `json:"account"`
	Grants   []control.Grant        `json:"grants"`
	Warnings []nameCollision        `json:"warnings,omitempty"`
}

type accountRef struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Active bool   `json:"active"`
}

// --- accounts ---------------------------------------------------------------

// ListServerAccounts answers one page of server accounts.
func (h *ServerAdminHandler) ListServerAccounts(w http.ResponseWriter, r *http.Request) {
	page, size, ok := pageParams(w, r)
	if !ok {
		return
	}
	qs := r.URL.Query()
	q := control.ServerAccountQuery{Q: qs.Get("q"), Name: qs.Get("filter[name]"), Page: page, PageSize: size}
	if v := qs.Get("filter[active]"); v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			writeInvalidParam(w, r, "filter[active]", "true or false")
			return
		}
		q.Active = &b
	}
	if role := qs.Get("filter[role]"); role != "" {
		if !knownServerRole(role) {
			writeInvalidParam(w, r, "filter[role]", "not a server role")
			return
		}
		q.Role = role
	}
	sortKey, ok := accountSort(qs.Get("sort"))
	if !ok {
		writeInvalidParam(w, r, "sort", "name or updated_at, with :asc or :desc")
		return
	}
	q.Sort = sortKey
	if qs.Get("filter[group]") != "" {
		// Groups are reserved: no account belongs to one.
		writeJSON(w, http.StatusOK, listResponse{Data: []control.ServerAccount{}, Pagination: paginate(page, size, 0)})
		return
	}
	accounts, total, err := h.controlStore.ListServerAccounts(r.Context(), q)
	if err != nil {
		writeServerAccountError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, listResponse{Data: accounts, Pagination: paginate(page, size, total)})
}

// GetServerAccount answers one server account.
func (h *ServerAdminHandler) GetServerAccount(w http.ResponseWriter, r *http.Request) {
	acc, err := h.controlStore.GetServerAccount(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeServerAccountError(w, r, err)
		return
	}
	writeAccount(w, http.StatusOK, accountWithWarnings{ServerAccount: acc})
}

// CreateServerAccount adds a server account, with no grant.
func (h *ServerAdminHandler) CreateServerAccount(w http.ResponseWriter, r *http.Request) {
	var req createServerAccountRequest
	if !decodeStrict(w, r, maxServerAccountRequestBytes, &req) {
		return
	}
	if !checkReservedAccountFields(w, r, req.AuthMethod, req.MFA) {
		return
	}
	acc, err := h.controlStore.CreateServerAccount(r.Context(), control.NewServerAccount{
		Name: req.Name, Password: req.Password, Active: req.Active, Roles: req.Roles,
	})
	if err != nil {
		h.auditAccess(r, "Create Server Account", strings.TrimSpace(req.Name), err, nil, nil)
		writeServerAccountError(w, r, err)
		return
	}
	h.auditAccess(r, "Create Server Account", acc.Name, nil, nil, h.snapshot(r, acc.ID))
	writeAccount(w, http.StatusCreated, accountWithWarnings{acc, serverAccountCollisions(r.Context(), h.dbMgr, h.controlStore, acc)})
}

// UpdateServerAccount renames an account or changes its active state.
func (h *ServerAdminHandler) UpdateServerAccount(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	rev, ok := ifMatchRevision(w, r)
	if !ok {
		return
	}
	var req updateServerAccountRequest
	if !decodeStrict(w, r, maxServerAccountRequestBytes, &req) {
		return
	}
	if !checkReservedAccountFields(w, r, req.AuthMethod, req.MFA) {
		return
	}
	before := h.snapshot(r, id)
	acc, err := h.controlStore.UpdateServerAccount(r.Context(), id, rev,
		control.ServerAccountChanges{Name: req.Name, Active: req.Active})
	h.auditAccess(r, "Change Server Account", h.targetName(before, id), err, before, h.snapshotIf(r, id, err))
	if err != nil {
		writeServerAccountError(w, r, err)
		return
	}
	h.keepOwnConsoleSession(r, id)
	out := accountWithWarnings{ServerAccount: acc}
	if req.Name != nil {
		out.Warnings = serverAccountCollisions(r.Context(), h.dbMgr, h.controlStore, acc)
	}
	writeAccount(w, http.StatusOK, out)
}

// SetServerAccountPassword replaces an account's password, and with
// must_change_password makes its holder change it at the next sign-in. The
// audit records only that the password changed, and whether it must be
// changed.
func (h *ServerAdminHandler) SetServerAccountPassword(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	rev, ok := ifMatchRevision(w, r)
	if !ok {
		return
	}
	var req setServerAccountPasswordRequest
	if !decodeStrict(w, r, maxServerAccountRequestBytes, &req) {
		return
	}
	before := h.snapshot(r, id)
	acc, err := h.controlStore.SetServerAccountPassword(r.Context(), id, rev, req.Password, req.MustChangePassword)
	h.auditAccess(r, "Set Server Account Password", h.targetName(before, id), err, nil,
		map[string]any{"changed": "password", "must_change_password": req.MustChangePassword})
	if err != nil {
		writeServerAccountError(w, r, err)
		return
	}
	h.keepOwnConsoleSession(r, id)
	writeAccount(w, http.StatusOK, accountWithWarnings{ServerAccount: acc})
}

// SetServerAccountRoles replaces an account's server roles.
func (h *ServerAdminHandler) SetServerAccountRoles(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	rev, ok := ifMatchRevision(w, r)
	if !ok {
		return
	}
	var req setServerAccountRolesRequest
	if !decodeStrict(w, r, maxServerAccountRequestBytes, &req) {
		return
	}
	before := h.snapshot(r, id)
	acc, err := h.controlStore.SetServerAccountRoles(r.Context(), id, rev, req.Roles)
	h.auditAccess(r, "Change Server Account Roles", h.targetName(before, id), err, before, h.snapshotIf(r, id, err))
	if err != nil {
		writeServerAccountError(w, r, err)
		return
	}
	h.keepOwnConsoleSession(r, id)
	writeAccount(w, http.StatusOK, accountWithWarnings{ServerAccount: acc})
}

// DeleteServerAccount removes an account, its roles and its grants.
func (h *ServerAdminHandler) DeleteServerAccount(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	rev, ok := ifMatchRevision(w, r)
	if !ok {
		return
	}
	before := h.snapshot(r, id)
	err := h.controlStore.DeleteServerAccount(r.Context(), id, rev)
	h.auditAccess(r, "Delete Server Account", h.targetName(before, id), err, before, nil)
	if err != nil {
		writeServerAccountError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// --- grants -----------------------------------------------------------------

// ListAccountGrants answers an account's own grants, "*" first.
func (h *ServerAdminHandler) ListAccountGrants(w http.ResponseWriter, r *http.Request) {
	page, size, ok := pageParams(w, r)
	if !ok {
		return
	}
	grants, err := h.controlStore.ListAccountGrants(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeServerAccountError(w, r, err)
		return
	}
	qs := r.URL.Query()
	var def *control.Grant
	for i := range grants {
		if grants[i].Database == control.AllDatabases {
			def = &grants[i]
		}
	}
	differs, ok := boolFilter(w, r, "filter[differs_from_default]")
	if !ok {
		return
	}
	dataAPI := qs.Get("filter[data_api]")
	if dataAPI != "" && dataAPI != control.PathOff && dataAPI != control.PathRO && dataAPI != control.PathRW {
		writeInvalidParam(w, r, "filter[data_api]", "off, ro or rw")
		return
	}
	out := []control.Grant{}
	for _, g := range grants {
		if db := qs.Get("filter[database]"); db != "" && g.Database != db {
			continue
		}
		if differs != nil && *differs != (g.Database != control.AllDatabases && grantDiffers(g, def)) {
			continue
		}
		// paths.data_api is reserved: every grant has it off.
		if dataAPI != "" && dataAPI != control.PathOff {
			continue
		}
		out = append(out, g)
	}
	writeJSON(w, http.StatusOK, pageOf(out, page, size))
}

// ReplaceAccountGrants replaces an account's whole grant set atomically.
func (h *ServerAdminHandler) ReplaceAccountGrants(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	rev, ok := ifMatchRevision(w, r)
	if !ok {
		return
	}
	var req replaceGrantsRequest
	if !decodeStrict(w, r, maxGrantBatchBytes, &req) {
		return
	}
	before := h.snapshot(r, id)
	err := h.controlStore.ReplaceAccountGrants(r.Context(), id, rev, req.Grants)
	h.auditAccess(r, "Replace Server Account Grants", h.targetName(before, id), err, before, h.snapshotIf(r, id, err))
	if err != nil {
		writeServerAccountError(w, r, prefixGrantError(err, "grants"))
		return
	}
	h.keepOwnConsoleSession(r, id)
	h.writeGrants(w, r, id)
}

// PutAccountGrant stores one grant of an account; {database} is a name or *.
func (h *ServerAdminHandler) PutAccountGrant(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	database, ok := databaseParam(w, r)
	if !ok {
		return
	}
	rev, ok := ifMatchRevision(w, r)
	if !ok {
		return
	}
	var g control.Grant
	if !decodeStrict(w, r, maxServerAccountRequestBytes, &g) {
		return
	}
	if g.Database != "" && strings.TrimSpace(g.Database) != database {
		writeInvalidParam(w, r, "database", "the body names another database than the path")
		return
	}
	g.Database = database
	before := h.snapshot(r, id)
	err := h.controlStore.PutAccountGrant(r.Context(), id, rev, g)
	h.auditAccess(r, "Change Server Account Grant", h.targetName(before, id), err, before, h.snapshotIf(r, id, err))
	if err != nil {
		writeServerAccountError(w, r, err)
		return
	}
	h.keepOwnConsoleSession(r, id)
	h.writeGrants(w, r, id)
}

// DeleteAccountGrant deletes one grant; a named grant falls back to *.
func (h *ServerAdminHandler) DeleteAccountGrant(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	database, ok := databaseParam(w, r)
	if !ok {
		return
	}
	rev, ok := ifMatchRevision(w, r)
	if !ok {
		return
	}
	before := h.snapshot(r, id)
	err := h.controlStore.DeleteAccountGrant(r.Context(), id, rev, database)
	h.auditAccess(r, "Delete Server Account Grant", h.targetName(before, id), err, before, h.snapshotIf(r, id, err))
	if err != nil {
		writeServerAccountError(w, r, err)
		return
	}
	h.keepOwnConsoleSession(r, id)
	h.writeGrants(w, r, id)
}

// BatchGrants applies grant changes for several accounts, all or nothing.
func (h *ServerAdminHandler) BatchGrants(w http.ResponseWriter, r *http.Request) {
	var req grantBatchRequest
	if !decodeStrict(w, r, maxGrantBatchBytes, &req) {
		return
	}
	if len(req.Changes) == 0 || len(req.Changes) > maxGrantBatchChanges {
		writeInvalidParam(w, r, "changes", fmt.Sprintf("between 1 and %d changes", maxGrantBatchChanges))
		return
	}
	changes := make([]control.GrantChange, 0, len(req.Changes))
	ids := []string{}
	seen := map[string]bool{}
	for i, c := range req.Changes {
		ch := control.GrantChange{Principal: c.Principal, Database: c.Database, Revision: control.AnyRevision}
		if c.Revision != nil {
			ch.Revision = *c.Revision
		}
		raw := bytes.TrimSpace(c.Grant)
		switch {
		case len(raw) == 0:
			writeInvalidParam(w, r, fmt.Sprintf("changes[%d].grant", i), "required: a grant, or null to delete it")
			return
		case string(raw) != "null":
			var g control.Grant
			dec := json.NewDecoder(bytes.NewReader(raw))
			dec.DisallowUnknownFields()
			if err := dec.Decode(&g); err != nil {
				writeInvalidParam(w, r, fmt.Sprintf("changes[%d].grant", i), err.Error())
				return
			}
			ch.Grant = &g
		}
		changes = append(changes, ch)
		if c.Principal.Type == control.PrincipalAccount && !seen[c.Principal.ID] {
			seen[c.Principal.ID] = true
			ids = append(ids, c.Principal.ID)
		}
	}
	befores := map[string]any{}
	for _, id := range ids {
		befores[id] = h.snapshot(r, id)
	}
	err := h.controlStore.ApplyGrantChanges(r.Context(), changes)
	if err != nil {
		h.auditAccess(r, "Change Server Grants (batch)", fmt.Sprintf("%d accounts", len(ids)), err, nil, nil)
		writeServerAccountError(w, r, prefixGrantError(err, "changes"))
		return
	}
	type revised struct {
		ID       string `json:"id"`
		Revision int64  `json:"revision"`
	}
	out := struct {
		Accounts []revised       `json:"accounts"`
		Warnings []nameCollision `json:"warnings,omitempty"`
	}{Accounts: []revised{}}
	for _, id := range ids {
		h.keepOwnConsoleSession(r, id)
		acc, err := h.controlStore.GetServerAccount(r.Context(), id)
		if err != nil {
			continue
		}
		h.auditAccess(r, "Change Server Grants (batch)", acc.Name, nil, befores[id], h.snapshot(r, id))
		out.Accounts = append(out.Accounts, revised{acc.ID, acc.Revision})
		out.Warnings = append(out.Warnings, serverAccountCollisions(r.Context(), h.dbMgr, h.controlStore, acc)...)
	}
	writeJSON(w, http.StatusOK, out)
}

// ListGroupGrants answers an empty list: groups are reserved.
func (h *ServerAdminHandler) ListGroupGrants(w http.ResponseWriter, r *http.Request) {
	page, size, ok := pageParams(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, pageOf([]control.Grant{}, page, size))
}

func writeGroupsReserved(w http.ResponseWriter, r *http.Request) {
	writeReserved(w, r, []string{"principal.type"})
}

// --- access reads -------------------------------------------------------------

// accessCell is the effective access of one account in one database.
type accessCell struct {
	control.Access
	// DiffersFromDefault is set when a grant of the database itself applies
	// and gives other access than the account's "*" grant would.
	DiffersFromDefault bool `json:"differs_from_default"`
}

// accessModel holds the accounts and grants of one read, to resolve cells.
type accessModel struct {
	accounts []control.ServerAccount
	named    map[string]map[string]*control.Grant // account id -> database -> grant
	all      map[string]*control.Grant            // account id -> "*" grant
}

func (h *ServerAdminHandler) loadAccessModel(r *http.Request) (*accessModel, error) {
	accounts, _, err := h.controlStore.ListServerAccounts(r.Context(), control.ServerAccountQuery{})
	if err != nil {
		return nil, err
	}
	grants, err := h.controlStore.ListAllAccountGrants(r.Context())
	if err != nil {
		return nil, err
	}
	m := &accessModel{accounts: accounts, named: map[string]map[string]*control.Grant{}, all: map[string]*control.Grant{}}
	for i := range grants {
		g := &grants[i]
		if g.Database == control.AllDatabases {
			m.all[g.Principal.ID] = g
			continue
		}
		if m.named[g.Principal.ID] == nil {
			m.named[g.Principal.ID] = map[string]*control.Grant{}
		}
		m.named[g.Principal.ID][g.Database] = g
	}
	return m, nil
}

func (m *accessModel) cell(accountID, database string) accessCell {
	named := m.named[accountID][database]
	c := accessCell{Access: control.Resolve(named, m.all[accountID])}
	if named != nil {
		c.DiffersFromDefault = grantDiffers(*named, m.all[accountID])
	}
	return c
}

// grantDiffers reports whether a named grant gives other access than the
// default would.
func grantDiffers(named control.Grant, def *control.Grant) bool {
	a, b := control.Resolve(&named, nil), control.Resolve(def, nil)
	a.Source, b.Source = "", ""
	return a != b
}

// accessFilter is filter[min_level] and filter[path] of the access reads.
type accessFilter struct {
	minRank int
	path    string
}

func parseAccessFilter(w http.ResponseWriter, r *http.Request) (accessFilter, bool) {
	var f accessFilter
	qs := r.URL.Query()
	if lvl := qs.Get("filter[min_level]"); lvl != "" {
		known := false
		for _, l := range control.Levels() {
			known = known || l == lvl
		}
		if !known {
			writeInvalidParam(w, r, "filter[min_level]", "none, read_only, read_write or full")
			return f, false
		}
		f.minRank = control.LevelRank(lvl)
	}
	switch f.path = qs.Get("filter[path]"); f.path {
	case "", "client", "data_api", "odata":
	default:
		writeInvalidParam(w, r, "filter[path]", "client, data_api or odata")
		return f, false
	}
	return f, true
}

func (f accessFilter) match(a control.Access) bool {
	if control.LevelRank(a.Level) < f.minRank {
		return false
	}
	switch f.path {
	case "client":
		return a.Paths.Client && control.LevelRank(a.Level) > 0
	case "data_api", "odata":
		// Reserved paths: no grant opens them yet.
		return false
	}
	return true
}

// DatabaseGrants answers the grants naming a database, plus the "*" grants
// that apply to it, marked inherited.
func (h *ServerAdminHandler) DatabaseGrants(w http.ResponseWriter, r *http.Request) {
	database, ok := h.registeredDatabaseParam(w, r)
	if !ok {
		return
	}
	page, size, ok := pageParams(w, r)
	if !ok {
		return
	}
	m, err := h.loadAccessModel(r)
	if err != nil {
		writeServerAccountError(w, r, err)
		return
	}
	type grantView struct {
		control.Grant
		AccountName string `json:"account_name"`
	}
	out := []grantView{}
	for _, acc := range m.accounts {
		if g := m.named[acc.ID][database]; g != nil {
			out = append(out, grantView{*g, acc.Name})
		} else if g := m.all[acc.ID]; g != nil {
			inherited := *g
			inherited.Inherited = true
			out = append(out, grantView{inherited, acc.Name})
		}
	}
	writeJSON(w, http.StatusOK, pageOf(out, page, size))
}

// DatabaseAccess answers who can reach a database: each account's effective access.
func (h *ServerAdminHandler) DatabaseAccess(w http.ResponseWriter, r *http.Request) {
	database, ok := h.registeredDatabaseParam(w, r)
	if !ok {
		return
	}
	page, size, ok := pageParams(w, r)
	if !ok {
		return
	}
	filter, ok := parseAccessFilter(w, r)
	if !ok {
		return
	}
	m, err := h.loadAccessModel(r)
	if err != nil {
		writeServerAccountError(w, r, err)
		return
	}
	type row struct {
		Account accountRef `json:"account"`
		Access  accessCell `json:"access"`
	}
	out := []row{}
	for _, acc := range m.accounts {
		c := m.cell(acc.ID, database)
		if filter.match(c.Access) {
			out = append(out, row{accountRef{acc.ID, acc.Name, acc.Active}, c})
		}
	}
	writeJSON(w, http.StatusOK, pageOf(out, page, size))
}

// AccountAccess answers what an account can do: its effective access in
// each registered database, and the default that covers databases created later.
func (h *ServerAdminHandler) AccountAccess(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	page, size, ok := pageParams(w, r)
	if !ok {
		return
	}
	filter, ok := parseAccessFilter(w, r)
	if !ok {
		return
	}
	if _, err := h.controlStore.GetServerAccount(r.Context(), id); err != nil {
		writeServerAccountError(w, r, err)
		return
	}
	m, err := h.loadAccessModel(r)
	if err != nil {
		writeServerAccountError(w, r, err)
		return
	}
	projects, err := h.controlStore.ListProjects(r.Context())
	if err != nil {
		writeServerAccountError(w, r, err)
		return
	}
	type row struct {
		Database     string     `json:"database"`
		SolutionName string     `json:"solution_name"`
		Access       accessCell `json:"access"`
	}
	rows := []row{}
	for _, p := range projects {
		c := m.cell(id, p.Database)
		if filter.match(c.Access) {
			rows = append(rows, row{p.Database, p.Name, c})
		}
	}
	resp := pageOf(rows, page, size)
	writeJSON(w, http.StatusOK, struct {
		listResponse
		Default control.Access `json:"default"`
	}{resp, control.Resolve(nil, m.all[id])})
}

// EffectiveAccess answers one cell: an account's access in a database, with
// the grant rows that produced it.
func (h *ServerAdminHandler) EffectiveAccess(w http.ResponseWriter, r *http.Request) {
	accountID, database := r.URL.Query().Get("account"), strings.TrimSpace(r.URL.Query().Get("database"))
	if accountID == "" || database == "" {
		writeInvalidParam(w, r, "account", "account and database are required")
		return
	}
	access, sources, err := h.controlStore.EffectiveAccess(r.Context(), accountID, database)
	if err != nil {
		writeServerAccountError(w, r, err)
		return
	}
	if sources == nil {
		sources = []control.Grant{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"account": accountID, "database": database, "access": access, "sources": sources,
	})
}

// maxMatrixAccounts bounds the columns of one overview page.
const maxMatrixAccounts = 100

// AccessMatrix answers the overview: databases as rows (paginated), accounts
// as columns.
func (h *ServerAdminHandler) AccessMatrix(w http.ResponseWriter, r *http.Request) {
	page, size, ok := pageParams(w, r)
	if !ok {
		return
	}
	filter, ok := parseAccessFilter(w, r)
	if !ok {
		return
	}
	differs, ok := boolFilter(w, r, "filter[differs_from_default]")
	if !ok {
		return
	}
	m, err := h.loadAccessModel(r)
	if err != nil {
		writeServerAccountError(w, r, err)
		return
	}
	columns := m.accounts
	if list := strings.TrimSpace(r.URL.Query().Get("accounts")); list != "" {
		byID := map[string]control.ServerAccount{}
		for _, a := range m.accounts {
			byID[a.ID] = a
		}
		columns = nil
		for _, id := range strings.Split(list, ",") {
			acc, found := byID[strings.TrimSpace(id)]
			if !found {
				writeInvalidParam(w, r, "accounts", fmt.Sprintf("no server account has the id %q", id))
				return
			}
			columns = append(columns, acc)
		}
	}
	if len(columns) > maxMatrixAccounts {
		if r.URL.Query().Get("accounts") != "" {
			writeInvalidParam(w, r, "accounts", fmt.Sprintf("at most %d accounts", maxMatrixAccounts))
			return
		}
		columns = columns[:maxMatrixAccounts]
	}
	projects, err := h.controlStore.ListProjects(r.Context())
	if err != nil {
		writeServerAccountError(w, r, err)
		return
	}
	q := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("q")))
	type row struct {
		Database     string                `json:"database"`
		SolutionName string                `json:"solution_name"`
		Cells        map[string]accessCell `json:"cells"`
	}
	filtered := filter.minRank > 0 || filter.path != ""
	rows := []row{}
	for _, p := range projects {
		if q != "" && !strings.Contains(strings.ToLower(p.Database), q) && !strings.Contains(strings.ToLower(p.Name), q) {
			continue
		}
		cells := make(map[string]accessCell, len(columns))
		matches, differing := !filtered, false
		for _, acc := range columns {
			c := m.cell(acc.ID, p.Database)
			cells[acc.ID] = c
			matches = matches || filter.match(c.Access)
			differing = differing || c.DiffersFromDefault
		}
		if !matches || (differs != nil && *differs != differing) {
			continue
		}
		rows = append(rows, row{p.Database, p.Name, cells})
	}
	refs := make([]accountRef, 0, len(columns))
	defaults := make(map[string]control.Access, len(columns))
	for _, acc := range columns {
		refs = append(refs, accountRef{acc.ID, acc.Name, acc.Active})
		defaults[acc.ID] = control.Resolve(nil, m.all[acc.ID])
	}
	writeJSON(w, http.StatusOK, struct {
		listResponse
		Accounts []accountRef              `json:"accounts"`
		Defaults map[string]control.Access `json:"defaults"`
	}{pageOf(rows, page, size), refs, defaults})
}

// GetAccessModel answers the levels, paths and roles, and which fields the
// server enforces now and which are reserved, so clients do not hard-code
// phase A.
func (h *ServerAdminHandler) GetAccessModel(w http.ResponseWriter, r *http.Request) {
	type role struct {
		Name   string `json:"name"`
		Status string `json:"status"`
	}
	roles := []role{}
	for _, name := range control.ServerRoles() {
		status := "reserved"
		if control.ServerRoleEnforced(name) {
			status = "enforced"
		}
		roles = append(roles, role{name, status})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"levels": control.Levels(),
		"paths": map[string]any{
			"client":   map[string]any{"values": []bool{false, true}, "status": "enforced"},
			"data_api": map[string]any{"values": []string{control.PathOff, control.PathRO, control.PathRW}, "status": "reserved"},
			"odata":    map[string]any{"values": []string{control.PathOff, control.PathRO}, "status": "reserved"},
		},
		"roles": roles,
		"fields": map[string]string{
			"level": "enforced", "paths.client": "enforced", "export": "enforced", "import": "enforced",
			"design": "enforced", "database.*": "enforced",
			"paths.data_api": "reserved", "paths.odata": "reserved", "run_scripts": "reserved",
			"tables": "reserved", "layouts": "reserved", "principal.group": "reserved",
			"auth_method": "reserved", "mfa": "reserved",
		},
		"principal_types": map[string]string{control.PrincipalAccount: "enforced", control.PrincipalGroup: "reserved"},
		"auth_methods":    map[string]string{control.AuthMethodPassword: "enforced", "directory": "reserved", "oauth": "reserved"},
	})
}

// --- helpers ----------------------------------------------------------------

// writeGrants answers an account and its grants after a grant write, with a
// name_collision warning for each database it reaches where a database
// account has its name.
func (h *ServerAdminHandler) writeGrants(w http.ResponseWriter, r *http.Request, id string) {
	acc, err := h.controlStore.GetServerAccount(r.Context(), id)
	if err != nil {
		writeServerAccountError(w, r, err)
		return
	}
	grants, err := h.controlStore.ListAccountGrants(r.Context(), id)
	if err != nil {
		writeServerAccountError(w, r, err)
		return
	}
	if grants == nil {
		grants = []control.Grant{}
	}
	w.Header().Set("ETag", revisionETag(acc.Revision))
	writeJSON(w, http.StatusOK, grantsResponse{acc, grants, serverAccountCollisions(r.Context(), h.dbMgr, h.controlStore, acc)})
}

func writeAccount(w http.ResponseWriter, status int, acc accountWithWarnings) {
	w.Header().Set("ETag", revisionETag(acc.Revision))
	writeJSON(w, status, acc)
}

func revisionETag(rev int64) string { return `"` + strconv.FormatInt(rev, 10) + `"` }

// ifMatchRevision reads If-Match: "<revision>". No header, or *, skips the
// check; anything else that is not a revision answers 412.
func ifMatchRevision(w http.ResponseWriter, r *http.Request) (int64, bool) {
	v := strings.TrimSpace(r.Header.Get("If-Match"))
	if v == "" || v == "*" {
		return control.AnyRevision, true
	}
	rev, err := strconv.ParseInt(strings.TrimPrefix(strings.Trim(v, `"`), "W/"), 10, 64)
	if err != nil || rev < 0 {
		writeCodedProblem(w, r, http.StatusPreconditionFailed, "Precondition Failed",
			`If-Match must be the account revision, as "<revision>"`, "revision_mismatch")
		return 0, false
	}
	return rev, true
}

// databaseParam reads {database}: a name or *, sent percent-encoded.
func databaseParam(w http.ResponseWriter, r *http.Request) (string, bool) {
	raw := chi.URLParam(r, "database")
	name, err := url.PathUnescape(raw)
	if err != nil || strings.TrimSpace(name) == "" {
		writeInvalidParam(w, r, "database", "a database name or *")
		return "", false
	}
	return strings.TrimSpace(name), true
}

// registeredDatabaseParam reads {database} and answers 404 unless it is a
// registered database.
func (h *ServerAdminHandler) registeredDatabaseParam(w http.ResponseWriter, r *http.Request) (string, bool) {
	name, ok := databaseParam(w, r)
	if !ok {
		return "", false
	}
	_, err := h.controlStore.GetProject(r.Context(), name)
	if errors.Is(err, control.ErrProjectNotFound) {
		telemetry.WriteProblem(w, r, http.StatusNotFound, "Database Not Found", fmt.Sprintf("no database is named %q", name))
		return "", false
	}
	if err != nil {
		writeServerAccountError(w, r, err)
		return "", false
	}
	return name, true
}

const defaultPageSize, maxPageSize = 50, 100

func pageParams(w http.ResponseWriter, r *http.Request) (int, int, bool) {
	page, size := 1, defaultPageSize
	qs := r.URL.Query()
	if v := qs.Get("page"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			writeInvalidParam(w, r, "page", "a page number from 1")
			return 0, 0, false
		}
		page = n
	}
	if v := qs.Get("page_size"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > maxPageSize {
			writeInvalidParam(w, r, "page_size", fmt.Sprintf("from 1 to %d", maxPageSize))
			return 0, 0, false
		}
		size = n
	}
	return page, size, true
}

func paginate(page, size, total int) pagination {
	return pagination{Page: page, PageSize: size, TotalCount: total, TotalPages: (total + size - 1) / size}
}

// pageOf pages a list held in memory.
func pageOf[T any](items []T, page, size int) listResponse {
	start := (page - 1) * size
	if start > len(items) {
		start = len(items)
	}
	end := start + size
	if end > len(items) {
		end = len(items)
	}
	return listResponse{Data: items[start:end], Pagination: paginate(page, size, len(items))}
}

func boolFilter(w http.ResponseWriter, r *http.Request, name string) (*bool, bool) {
	v := r.URL.Query().Get(name)
	if v == "" {
		return nil, true
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		writeInvalidParam(w, r, name, "true or false")
		return nil, false
	}
	return &b, true
}

func accountSort(v string) (string, bool) {
	switch v {
	case "", "name", "name:asc":
		return "name", true
	case "-name", "name:desc":
		return "-name", true
	case "updated_at", "updated_at:asc":
		return "updated_at", true
	case "-updated_at", "updated_at:desc":
		return "-updated_at", true
	}
	return "", false
}

func knownServerRole(role string) bool {
	for _, r := range control.ServerRoles() {
		if r == role {
			return true
		}
	}
	return false
}

// checkReservedAccountFields answers 501 for an account field set to a value
// the server does not enforce yet, and 422 for an unknown value.
func checkReservedAccountFields(w http.ResponseWriter, r *http.Request, authMethod string, mfa json.RawMessage) bool {
	var reserved []string
	switch strings.TrimSpace(authMethod) {
	case "", control.AuthMethodPassword:
	case "directory", "oauth":
		reserved = append(reserved, "auth_method")
	default:
		writeInvalidParam(w, r, "auth_method", "password (directory and oauth are reserved)")
		return false
	}
	switch m := string(bytes.TrimSpace(mfa)); m {
	case "", "null", "false", `{"enabled":false}`:
	default:
		var off struct {
			Enabled bool `json:"enabled"`
		}
		if json.Unmarshal(mfa, &off) != nil || off.Enabled {
			reserved = append(reserved, "mfa")
		}
	}
	if len(reserved) > 0 {
		writeReserved(w, r, reserved)
		return false
	}
	return true
}

// decodeStrict decodes a JSON body and answers 422 for invalid JSON or a
// field the endpoint does not know: an old or misspelt field is never
// silently ignored.
func decodeStrict(w http.ResponseWriter, r *http.Request, limit int64, dst any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		telemetry.WriteValidationProblem(w, r, "the request body is not valid: "+err.Error(), nil)
		return false
	}
	return true
}

func writeInvalidParam(w http.ResponseWriter, r *http.Request, name, reason string) {
	telemetry.WriteValidationProblem(w, r, name+": "+reason, []telemetry.InvalidParam{{Name: name, Reason: reason}})
}

// reservedProblem is the 501 answer for a reserved field (spec 4).
type reservedProblem struct {
	telemetry.ProblemDetails
	Code           string   `json:"code"`
	ReservedFields []string `json:"reserved_fields"`
}

func writeReserved(w http.ResponseWriter, r *http.Request, fields []string) {
	w.Header().Set("Content-Type", "application/problem+json; charset=utf-8")
	w.WriteHeader(http.StatusNotImplemented)
	_ = json.NewEncoder(w).Encode(reservedProblem{
		ProblemDetails: telemetry.ProblemDetails{
			Type: "https://file4base.org/errors/reserved", Title: "Not Implemented", Status: http.StatusNotImplemented,
			Detail:   "reserved, no effect yet: " + strings.Join(fields, ", ") + "; nothing in the request was stored",
			Instance: r.URL.Path, TraceID: telemetry.TraceIDFromContext(r.Context()),
		},
		Code: "reserved", ReservedFields: fields,
	})
}

// prefixGrantError names the failing item of a list in the field of its error.
func prefixGrantError(err error, list string) error {
	var ce *control.GrantChangeError
	if !errors.As(err, &ce) {
		return err
	}
	prefix := fmt.Sprintf("%s[%d].", list, ce.Index)
	var ig *control.InvalidGrantError
	if errors.As(ce.Err, &ig) {
		return &control.InvalidGrantError{Field: prefix + ig.Field, Reason: ig.Reason}
	}
	var re *control.ReservedError
	if errors.As(ce.Err, &re) {
		fields := make([]string, len(re.Fields))
		for i, f := range re.Fields {
			fields[i] = prefix + f
		}
		return &control.ReservedError{Fields: fields}
	}
	return ce.Err
}

// writeServerAccountError maps a control-store error to its problem response.
// A failed read or write of the store answers 503: access is never decided
// without it.
func writeServerAccountError(w http.ResponseWriter, r *http.Request, err error) {
	var reserved *control.ReservedError
	var invalid *control.InvalidGrantError
	switch {
	case errors.As(err, &reserved):
		writeReserved(w, r, reserved.Fields)
	case errors.As(err, &invalid):
		writeInvalidParam(w, r, invalid.Field, invalid.Reason)
	case errors.Is(err, control.ErrServerAccountNotFound):
		telemetry.WriteProblem(w, r, http.StatusNotFound, "Server account not found",
			"no server account has that id")
	case errors.Is(err, control.ErrGrantNotFound):
		telemetry.WriteProblem(w, r, http.StatusNotFound, "Grant not found",
			"the account has no grant for that database")
	case errors.Is(err, control.ErrServerAccountExists):
		writeCodedProblem(w, r, http.StatusConflict, "Name already in use",
			"a server account already has that name, ignoring case", "name_taken")
	case errors.Is(err, control.ErrLastAdministrator):
		writeCodedProblem(w, r, http.StatusConflict, "Last administrator",
			control.ErrLastAdministrator.Error(), "last_administrator")
	case errors.Is(err, control.ErrRevisionMismatch):
		writeCodedProblem(w, r, http.StatusPreconditionFailed, "Precondition Failed",
			control.ErrRevisionMismatch.Error(), "revision_mismatch")
	case errors.Is(err, control.ErrInvalidServerAccountName):
		telemetry.WriteValidationProblem(w, r, err.Error(),
			[]telemetry.InvalidParam{{Name: "name", Reason: "no @, no whitespace, not empty, at most 64 bytes"}})
	case errors.Is(err, control.ErrInvalidServerAccount):
		telemetry.WriteValidationProblem(w, r, err.Error(), nil)
	default:
		if dbal.IsTooManyConnections(err) {
			w.Header().Set("Retry-After", telemetry.DatabaseBusyRetryAfter)
		}
		telemetry.WriteProblem(w, r, http.StatusServiceUnavailable, "Accounts Unavailable",
			"the server accounts could not be read or written; try again later")
	}
}

// --- audit ----------------------------------------------------------------

// accessSnapshot is the allow-list of fields an access audit records:
// never a password, hash or second-factor secret.
type accessSnapshot struct {
	Name   string          `json:"name"`
	Active bool            `json:"active"`
	Roles  []string        `json:"roles"`
	Grants []control.Grant `json:"grants"`
}

// snapshot reads the audited fields of an account, or nil if it cannot.
func (h *ServerAdminHandler) snapshot(r *http.Request, id string) *accessSnapshot {
	acc, err := h.controlStore.GetServerAccount(r.Context(), id)
	if err != nil {
		return nil
	}
	grants, err := h.controlStore.ListAccountGrants(r.Context(), id)
	if err != nil {
		return nil
	}
	return &accessSnapshot{Name: acc.Name, Active: acc.Active, Roles: acc.Roles, Grants: grants}
}

func (h *ServerAdminHandler) snapshotIf(r *http.Request, id string, err error) any {
	if err != nil {
		return nil
	}
	return h.snapshot(r, id)
}

func (h *ServerAdminHandler) targetName(before *accessSnapshot, id string) string {
	if before != nil {
		return before.Name
	}
	return id
}

// auditAccess records a server_access event: actor, target, outcome, and the
// before/after values of the allow-listed fields.
func (h *ServerAdminHandler) auditAccess(r *http.Request, action, target string, err error, before, after any) {
	sess := currentSession(r)
	outcome := "success"
	if err != nil {
		outcome = "refused"
	}
	details := map[string]any{}
	add := func(key string, v any) {
		if snap, ok := v.(*accessSnapshot); v == nil || (ok && snap == nil) {
			return
		}
		details[key] = v
	}
	add("before", before)
	add("after", after)
	if err != nil {
		details["error"] = auditReason(err)
	}
	text, _ := json.Marshal(details)
	h.recordAudit("server_access", action, sess.Username, sess.Database, target, outcome, string(text))
}

// auditReason is the class of a refusal, never the request's values.
func auditReason(err error) string {
	var reserved *control.ReservedError
	var invalid *control.InvalidGrantError
	switch {
	case errors.As(err, &reserved):
		return "reserved"
	case errors.As(err, &invalid), errors.Is(err, control.ErrInvalidServerAccount), errors.Is(err, control.ErrInvalidServerAccountName):
		return "invalid"
	case errors.Is(err, control.ErrServerAccountNotFound), errors.Is(err, control.ErrGrantNotFound):
		return "not_found"
	case errors.Is(err, control.ErrLastAdministrator):
		return "last_administrator"
	case errors.Is(err, control.ErrRevisionMismatch):
		return "revision_mismatch"
	case errors.Is(err, control.ErrServerAccountExists):
		return "name_taken"
	}
	return "unavailable"
}
