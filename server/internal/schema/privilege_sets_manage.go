package schema

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
)

// Privilege set management (privilege_sets.md 5.2 and 6): the reads and writes
// behind API 5.2. Every change is checked against the actor's own set (6). The
// rows still decide access until phase C3, so a set written here answers
// nothing yet; the shadow of phase B reports when the two differ.

// Errors of the privilege set API. The API maps each to a status.
var (
	ErrPrivilegeSetNotFound     = errors.New("privilege set not found")
	ErrPrivilegeSetInvalid      = errors.New("invalid privilege set")
	ErrPrivilegeSetForbidden    = errors.New("not allowed to change this privilege set")
	ErrPrivilegeSetBuiltIn      = errors.New("a built-in privilege set cannot be changed or deleted")
	ErrPrivilegeSetInUse        = errors.New("privilege set is used by accounts")
	ErrPrivilegeSetNameTaken    = errors.New("a privilege set has this name")
	ErrPrivilegeSetReserved     = errors.New("this setting is reserved and not enforced yet")
	ErrPrivilegeSetLastOwner    = errors.New("the last active account of [Full Access] cannot be moved to another set")
	ErrPrivilegeAccountNotFound = errors.New("account not found")
)

// PrivilegeSetInUseError is returned when a set is deleted while accounts use
// it. It lists the accounts, which the API shows (5.2: 409).
type PrivilegeSetInUseError struct {
	Accounts []string
}

func (e *PrivilegeSetInUseError) Error() string {
	return "the privilege set is used by " + strings.Join(e.Accounts, ", ")
}

// Is makes the error match ErrPrivilegeSetInUse.
func (e *PrivilegeSetInUseError) Is(target error) bool { return target == ErrPrivilegeSetInUse }

// PrivilegeSetActor is who reads or changes privilege sets. Full is true for an
// owner, or a session with a full grant: it may change any set. Any other
// account acts through its own set (6).
type PrivilegeSetActor struct {
	UserID string
	Full   bool
}

// PrivilegeSet is a set as the API shows it (2.1).
type PrivilegeSet struct {
	ID                      string `json:"id"`
	Name                    string `json:"name"`
	Description             string `json:"description"`
	Builtin                 string `json:"builtin"`
	FullAccess              bool   `json:"full_access"`
	Design                  bool   `json:"design"`
	ManageAccounts          string `json:"manage_accounts"`
	RecordsDefault          string `json:"records_default"`
	LayoutsDefault          string `json:"layouts_default"`
	LayoutRecordsDefault    string `json:"layout_records_default"`
	ValueListsDefault       string `json:"value_lists_default"`
	ScriptsDefault          string `json:"scripts_default"`
	BulkExport              bool   `json:"bulk_export"`
	BulkImport              bool   `json:"bulk_import"`
	FMRest                  bool   `json:"fmrest"`
	AllowPrint              bool   `json:"allow_print"`
	AllowOverrideValidation bool   `json:"allow_override_validation"`
	ChangeOwnPassword       bool   `json:"change_own_password"`
	IdleDisconnect          bool   `json:"idle_disconnect"`
	MinPasswordLength       int    `json:"min_password_length"`
	Revision                int    `json:"revision"`
}

// PrivilegeSetSummary is a set in the list, with the number of accounts using it.
type PrivilegeSetSummary struct {
	PrivilegeSet
	Accounts int `json:"accounts"`
}

// PrivilegeSetTableRule is a table override (2.2). View, Edit and Delete are
// yes or no; limited is reserved and answers ErrPrivilegeSetReserved.
type PrivilegeSetTableRule struct {
	TableID       string `json:"table_id" msgpack:"table_id"`
	View          string `json:"view" msgpack:"view"`
	Edit          string `json:"edit" msgpack:"edit"`
	Delete        string `json:"delete" msgpack:"delete"`
	Create        bool   `json:"create" msgpack:"create"`
	FieldsDefault string `json:"fields_default" msgpack:"fields_default"`
	ViewCalc      string `json:"view_calc,omitempty" msgpack:"view_calc,omitempty"`
	EditCalc      string `json:"edit_calc,omitempty" msgpack:"edit_calc,omitempty"`
	DeleteCalc    string `json:"delete_calc,omitempty" msgpack:"delete_calc,omitempty"`
}

// PrivilegeSetFieldRule is a field override (2.2).
type PrivilegeSetFieldRule struct {
	FieldID string `json:"field_id" msgpack:"field_id"`
	Access  string `json:"access" msgpack:"access"`
}

// PrivilegeSetLayoutRule is a layout override (2.2).
type PrivilegeSetLayoutRule struct {
	LayoutID string `json:"layout_id" msgpack:"layout_id"`
	Layout   string `json:"layout" msgpack:"layout"`
	Records  string `json:"records" msgpack:"records"`
}

// PrivilegeSetValueListRule is a value list override (2.2).
type PrivilegeSetValueListRule struct {
	ValueListID string `json:"value_list_id" msgpack:"value_list_id"`
	Access      string `json:"access" msgpack:"access"`
}

// PrivilegeSetScriptRule is a script override (2.2). FullAccess is reserved.
type PrivilegeSetScriptRule struct {
	ScriptID   string `json:"script_id" msgpack:"script_id"`
	Access     string `json:"access" msgpack:"access"`
	FullAccess bool   `json:"full_access" msgpack:"full_access"`
}

// PrivilegeSetRules are the overrides of one set.
type PrivilegeSetRules struct {
	Tables     []PrivilegeSetTableRule     `json:"tables"`
	Fields     []PrivilegeSetFieldRule     `json:"fields"`
	Layouts    []PrivilegeSetLayoutRule    `json:"layouts"`
	ValueLists []PrivilegeSetValueListRule `json:"value_lists"`
	Scripts    []PrivilegeSetScriptRule    `json:"scripts"`
}

// PrivilegeSetChanges are the settings a request sets. A setting left out keeps
// its value; on create, the most restrictive value.
type PrivilegeSetChanges struct {
	Name                    *string `json:"name,omitempty"`
	Description             *string `json:"description,omitempty"`
	Design                  *bool   `json:"design,omitempty"`
	ManageAccounts          *string `json:"manage_accounts,omitempty"`
	RecordsDefault          *string `json:"records_default,omitempty"`
	LayoutsDefault          *string `json:"layouts_default,omitempty"`
	LayoutRecordsDefault    *string `json:"layout_records_default,omitempty"`
	ValueListsDefault       *string `json:"value_lists_default,omitempty"`
	ScriptsDefault          *string `json:"scripts_default,omitempty"`
	BulkExport              *bool   `json:"bulk_export,omitempty"`
	BulkImport              *bool   `json:"bulk_import,omitempty"`
	FMRest                  *bool   `json:"fmrest,omitempty"`
	AllowPrint              *bool   `json:"allow_print,omitempty"`
	AllowOverrideValidation *bool   `json:"allow_override_validation,omitempty"`
	ChangeOwnPassword       *bool   `json:"change_own_password,omitempty"`
	IdleDisconnect          *bool   `json:"idle_disconnect,omitempty"`
	MinPasswordLength       *int    `json:"min_password_length,omitempty"`
}

const privilegeSetColumns = `id, name, description, builtin, full_access, design, manage_accounts,
	records_default, layouts_default, layout_records_default, value_lists_default, scripts_default,
	bulk_export, bulk_import, fmrest, allow_print, allow_override_validation, change_own_password,
	idle_disconnect, min_password_length, revision`

func scanPrivilegeSet(row rowScanner) (PrivilegeSet, error) {
	var p PrivilegeSet
	err := row.Scan(&p.ID, &p.Name, &p.Description, &p.Builtin, &p.FullAccess, &p.Design, &p.ManageAccounts,
		&p.RecordsDefault, &p.LayoutsDefault, &p.LayoutRecordsDefault, &p.ValueListsDefault, &p.ScriptsDefault,
		&p.BulkExport, &p.BulkImport, &p.FMRest, &p.AllowPrint, &p.AllowOverrideValidation, &p.ChangeOwnPassword,
		&p.IdleDisconnect, &p.MinPasswordLength, &p.Revision)
	return p, err
}

func privilegeSetForbidden(reason string) error {
	return fmt.Errorf("%w: %s", ErrPrivilegeSetForbidden, reason)
}

func privilegeSetInvalid(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrPrivilegeSetInvalid, fmt.Sprintf(format, args...))
}

func oneOf(v string, allowed ...string) bool {
	for _, a := range allowed {
		if v == a {
			return true
		}
	}
	return false
}

// Ranks order the defaults from least to most permissive. A set may only give
// what its actor's own set gives (6).
var (
	manageRank        = map[string]int{"none": 0, "limited": 1, "full": 2}
	recordsRank       = map[string]int{"none": 0, "read_only": 1, "read_write": 2}
	layoutsRank       = map[string]int{"none": 0, "view_only": 1, "modifiable": 2}
	layoutRecordsRank = map[string]int{"view_only": 0, "modifiable": 1}
	valueListsRank    = map[string]int{"none": 0, "view_only": 1, "modifiable": 2}
	scriptsRank       = map[string]int{"none": 0, "executable": 1, "modifiable": 2}
)

func rankOf(ranks map[string]int, v string) int {
	if r, ok := ranks[v]; ok {
		return r
	}
	return -1
}

func (s *Service) privilegeSetStore() privilegeSetStore {
	return privilegeSetStore{db: s.driver.DB(), engine: s.driver.Dialect().Engine()}
}

// inPrivilegeSetTx runs fn in one transaction, which commits only when fn
// returns nil.
func (s *Service) inPrivilegeSetTx(ctx context.Context, fn func(st privilegeSetStore) error) error {
	tx, err := s.driver.DB().BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("failed starting privilege set change: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := fn(privilegeSetStore{db: tx, engine: s.driver.Dialect().Engine()}); err != nil {
		return err
	}
	return tx.Commit()
}

// eachRow calls scan for every row of a query.
func (st privilegeSetStore) eachRow(ctx context.Context, q string, scan func(rows *sql.Rows) error, args ...any) error {
	rows, err := st.query(ctx, q, args...)
	if err != nil {
		return fmt.Errorf("failed reading privilege sets: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		if err := scan(rows); err != nil {
			return err
		}
	}
	return rows.Err()
}

func (st privilegeSetStore) getSet(ctx context.Context, id string) (PrivilegeSet, error) {
	p, err := scanPrivilegeSet(st.queryRow(ctx, `SELECT `+privilegeSetColumns+` FROM sys_privilege_sets WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return PrivilegeSet{}, ErrPrivilegeSetNotFound
	}
	if err != nil {
		return PrivilegeSet{}, fmt.Errorf("failed reading privilege set: %w", err)
	}
	return p, nil
}

// setIDOf is the set an account holds, empty when it holds none.
func (st privilegeSetStore) setIDOf(ctx context.Context, userID string) (string, error) {
	var id sql.NullString
	err := st.queryRow(ctx, `SELECT privilege_set_id FROM sys_users WHERE id = ?`, userID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrPrivilegeAccountNotFound
	}
	if err != nil {
		return "", fmt.Errorf("failed reading account: %w", err)
	}
	return id.String, nil
}

// callerSet is the set of the actor and its overrides. An actor with no set
// has no rights over sets.
func (st privilegeSetStore) callerSet(ctx context.Context, userID string) (PrivilegeSet, PrivilegeSetRules, error) {
	setID, err := st.setIDOf(ctx, userID)
	if errors.Is(err, ErrPrivilegeAccountNotFound) || (err == nil && setID == "") {
		return PrivilegeSet{}, PrivilegeSetRules{}, privilegeSetForbidden("the account has no privilege set")
	}
	if err != nil {
		return PrivilegeSet{}, PrivilegeSetRules{}, err
	}
	set, err := st.getSet(ctx, setID)
	if err != nil {
		return PrivilegeSet{}, PrivilegeSetRules{}, err
	}
	rules, err := st.loadRules(ctx, setID)
	return set, rules, err
}

// authorizeRead lets read the sets an owner, or an account whose set designs
// or manages accounts, may see (5.2: admins read).
func (st privilegeSetStore) authorizeRead(ctx context.Context, actor PrivilegeSetActor) error {
	if actor.Full {
		return nil
	}
	caller, _, err := st.callerSet(ctx, actor.UserID)
	if err != nil {
		return err
	}
	if caller.Design || caller.ManageAccounts != "none" {
		return nil
	}
	return privilegeSetForbidden("the account's set neither designs nor manages accounts")
}

// authorizeChange checks an actor may change target, which holds targetRules
// after the change (6): an owner may change any set; another account may change
// a set within its own, never its own set, and only when its set manages
// accounts.
func (st privilegeSetStore) authorizeChange(ctx context.Context, actor PrivilegeSetActor, target PrivilegeSet, targetRules PrivilegeSetRules) error {
	if actor.Full {
		return nil
	}
	caller, callerRules, err := st.callerSet(ctx, actor.UserID)
	if err != nil {
		return err
	}
	if caller.ID == target.ID {
		return privilegeSetForbidden("an account cannot change its own set")
	}
	if caller.ManageAccounts == "none" {
		return privilegeSetForbidden("the account's set does not manage accounts")
	}
	ok, err := st.withinDelegation(ctx, caller, callerRules, target, targetRules)
	if err != nil {
		return err
	}
	if !ok {
		return privilegeSetForbidden("a set cannot give more than the account's own set")
	}
	return nil
}

func grantsMore(target, caller bool) bool { return target && !caller }

func (r PrivilegeSetRules) hasOther() bool {
	return len(r.Fields)+len(r.Layouts)+len(r.ValueLists)+len(r.Scripts) > 0
}

// withinDelegation reports whether target gives nothing its caller's set does
// not give. The comparison is exact where it is made: a delegating account may
// not hold field, layout, value list or script overrides, nor give them, so
// those are refused rather than compared.
func (st privilegeSetStore) withinDelegation(ctx context.Context, caller PrivilegeSet, callerRules PrivilegeSetRules, target PrivilegeSet, targetRules PrivilegeSetRules) (bool, error) {
	if target.FullAccess {
		return false, nil
	}
	if target.Design && !caller.Design {
		return false, nil
	}
	if rankOf(manageRank, target.ManageAccounts) > rankOf(manageRank, caller.ManageAccounts) ||
		rankOf(recordsRank, target.RecordsDefault) > rankOf(recordsRank, caller.RecordsDefault) ||
		rankOf(layoutsRank, target.LayoutsDefault) > rankOf(layoutsRank, caller.LayoutsDefault) ||
		rankOf(layoutRecordsRank, target.LayoutRecordsDefault) > rankOf(layoutRecordsRank, caller.LayoutRecordsDefault) ||
		rankOf(valueListsRank, target.ValueListsDefault) > rankOf(valueListsRank, caller.ValueListsDefault) ||
		rankOf(scriptsRank, target.ScriptsDefault) > rankOf(scriptsRank, caller.ScriptsDefault) {
		return false, nil
	}
	if grantsMore(target.BulkExport, caller.BulkExport) || grantsMore(target.BulkImport, caller.BulkImport) ||
		grantsMore(target.FMRest, caller.FMRest) || grantsMore(target.AllowPrint, caller.AllowPrint) ||
		grantsMore(target.AllowOverrideValidation, caller.AllowOverrideValidation) ||
		grantsMore(target.ChangeOwnPassword, caller.ChangeOwnPassword) {
		return false, nil
	}
	if caller.MinPasswordLength > target.MinPasswordLength {
		return false, nil
	}
	if targetRules.hasOther() || callerRules.hasOther() {
		return false, nil
	}
	for _, t := range callerRules.Tables {
		if t.FieldsDefault != "modifiable" {
			return false, nil
		}
	}
	tables, err := st.catalogTables(ctx)
	if err != nil {
		return false, err
	}
	for _, t := range tables {
		want := grantOf(target.RecordsDefault, ruleFor(targetRules.Tables, t.id))
		have := grantOf(caller.RecordsDefault, ruleFor(callerRules.Tables, t.id))
		if !want.within(have) {
			return false, nil
		}
	}
	return true, nil
}

// recordGrant is a table's record rights as they compare: 0 no, 1 limited, 2 yes.
type recordGrant struct {
	view, edit, del int
	create          bool
}

// grantOf gives a table's record rights: its override, else what records_default
// gives (3.1).
func grantOf(recordsDefault string, rule *PrivilegeSetTableRule) recordGrant {
	if rule != nil {
		return recordGrant{view: yesRank(rule.View), edit: yesRank(rule.Edit), del: yesRank(rule.Delete), create: rule.Create}
	}
	switch recordsDefault {
	case "read_write":
		return recordGrant{view: 2, edit: 2, del: 2, create: true}
	case "read_only":
		return recordGrant{view: 2}
	}
	return recordGrant{}
}

func yesRank(v string) int {
	switch v {
	case "yes":
		return 2
	case "limited":
		return 1
	}
	return 0
}

// within reports whether every right of g is held by limit.
func (g recordGrant) within(limit recordGrant) bool {
	return g.view <= limit.view && g.edit <= limit.edit && g.del <= limit.del && (!g.create || limit.create)
}

func ruleFor(rules []PrivilegeSetTableRule, tableID string) *PrivilegeSetTableRule {
	for i := range rules {
		if rules[i].TableID == tableID {
			return &rules[i]
		}
	}
	return nil
}

// apply sets the settings of ch on p.
func (ch PrivilegeSetChanges) applyTo(p *PrivilegeSet) {
	setString := func(dst *string, src *string) {
		if src != nil {
			*dst = *src
		}
	}
	setBool := func(dst *bool, src *bool) {
		if src != nil {
			*dst = *src
		}
	}
	setString(&p.Name, ch.Name)
	setString(&p.Description, ch.Description)
	setBool(&p.Design, ch.Design)
	setString(&p.ManageAccounts, ch.ManageAccounts)
	setString(&p.RecordsDefault, ch.RecordsDefault)
	setString(&p.LayoutsDefault, ch.LayoutsDefault)
	setString(&p.LayoutRecordsDefault, ch.LayoutRecordsDefault)
	setString(&p.ValueListsDefault, ch.ValueListsDefault)
	setString(&p.ScriptsDefault, ch.ScriptsDefault)
	setBool(&p.BulkExport, ch.BulkExport)
	setBool(&p.BulkImport, ch.BulkImport)
	setBool(&p.FMRest, ch.FMRest)
	setBool(&p.AllowPrint, ch.AllowPrint)
	setBool(&p.AllowOverrideValidation, ch.AllowOverrideValidation)
	setBool(&p.ChangeOwnPassword, ch.ChangeOwnPassword)
	setBool(&p.IdleDisconnect, ch.IdleDisconnect)
	if ch.MinPasswordLength != nil {
		p.MinPasswordLength = *ch.MinPasswordLength
	}
	p.Name = strings.TrimSpace(p.Name)
}

// validate checks the settings of a set (2.1). A modifiable layout, value list
// or script needs the set to have design.
func (p PrivilegeSet) validate() error {
	if p.Name == "" || len(p.Name) > 128 {
		return privilegeSetInvalid("name must be 1 to 128 characters")
	}
	if !oneOf(p.ManageAccounts, "none", "limited") {
		return privilegeSetInvalid("manage_accounts is none or limited; full needs [Full Access]")
	}
	if !oneOf(p.RecordsDefault, "none", "read_only", "read_write") {
		return privilegeSetInvalid("records_default is none, read_only or read_write")
	}
	if !oneOf(p.LayoutsDefault, "none", "view_only", "modifiable") {
		return privilegeSetInvalid("layouts_default is none, view_only or modifiable")
	}
	if !oneOf(p.LayoutRecordsDefault, "view_only", "modifiable") {
		return privilegeSetInvalid("layout_records_default is view_only or modifiable")
	}
	if !oneOf(p.ValueListsDefault, "none", "view_only", "modifiable") {
		return privilegeSetInvalid("value_lists_default is none, view_only or modifiable")
	}
	if !oneOf(p.ScriptsDefault, "none", "executable", "modifiable") {
		return privilegeSetInvalid("scripts_default is none, executable or modifiable")
	}
	if !p.Design && (p.LayoutsDefault == "modifiable" || p.ValueListsDefault == "modifiable" || p.ScriptsDefault == "modifiable") {
		return privilegeSetInvalid("modifiable layouts, value lists and scripts need design")
	}
	if p.MinPasswordLength < 0 {
		return privilegeSetInvalid("min_password_length cannot be negative")
	}
	return nil
}

// validateIDs refuses an empty id and an id listed twice in one kind.
func validateIDs(kind string, ids []string) error {
	seen := make(map[string]bool, len(ids))
	for _, id := range ids {
		if id == "" {
			return privilegeSetInvalid("%s: an id is required", kind)
		}
		if seen[id] {
			return privilegeSetInvalid("%s: %s is listed twice", kind, id)
		}
		seen[id] = true
	}
	return nil
}

// validate checks the overrides of a set against the set's own settings (2.2).
// A reserved setting answers ErrPrivilegeSetReserved.
func (r PrivilegeSetRules) validate(set PrivilegeSet) error {
	tableIDs := make([]string, 0, len(r.Tables))
	for _, t := range r.Tables {
		tableIDs = append(tableIDs, t.TableID)
		for _, v := range []string{t.View, t.Edit, t.Delete} {
			if v == "limited" {
				return ErrPrivilegeSetReserved
			}
			if !oneOf(v, "yes", "no") {
				return privilegeSetInvalid("table access is yes or no")
			}
		}
		if !oneOf(t.FieldsDefault, "modifiable", "view_only", "no_access") {
			return privilegeSetInvalid("fields_default is modifiable, view_only or no_access")
		}
	}
	if err := validateIDs("tables", tableIDs); err != nil {
		return err
	}

	fieldIDs := make([]string, 0, len(r.Fields))
	for _, f := range r.Fields {
		fieldIDs = append(fieldIDs, f.FieldID)
		if !oneOf(f.Access, "modifiable", "view_only", "no_access") {
			return privilegeSetInvalid("field access is modifiable, view_only or no_access")
		}
	}
	if err := validateIDs("fields", fieldIDs); err != nil {
		return err
	}

	layoutIDs := make([]string, 0, len(r.Layouts))
	for _, l := range r.Layouts {
		layoutIDs = append(layoutIDs, l.LayoutID)
		if !oneOf(l.Layout, "no_access", "view_only", "modifiable") || !oneOf(l.Records, "view_only", "modifiable") {
			return privilegeSetInvalid("layout access is no_access, view_only or modifiable; records are view_only or modifiable")
		}
		if l.Layout == "modifiable" && !set.Design {
			return privilegeSetInvalid("a modifiable layout needs design")
		}
	}
	if err := validateIDs("layouts", layoutIDs); err != nil {
		return err
	}

	valueListIDs := make([]string, 0, len(r.ValueLists))
	for _, v := range r.ValueLists {
		valueListIDs = append(valueListIDs, v.ValueListID)
		if !oneOf(v.Access, "no_access", "view_only", "modifiable") {
			return privilegeSetInvalid("value list access is no_access, view_only or modifiable")
		}
		if v.Access == "modifiable" && !set.Design {
			return privilegeSetInvalid("a modifiable value list needs design")
		}
	}
	if err := validateIDs("value_lists", valueListIDs); err != nil {
		return err
	}

	scriptIDs := make([]string, 0, len(r.Scripts))
	for _, s := range r.Scripts {
		scriptIDs = append(scriptIDs, s.ScriptID)
		if s.FullAccess {
			return ErrPrivilegeSetReserved
		}
		if !oneOf(s.Access, "no_access", "executable", "modifiable") {
			return privilegeSetInvalid("script access is no_access, executable or modifiable")
		}
		if s.Access == "modifiable" && !set.Design {
			return privilegeSetInvalid("a modifiable script needs design")
		}
	}
	return validateIDs("scripts", scriptIDs)
}

// loadRules reads the overrides of a set.
func (st privilegeSetStore) loadRules(ctx context.Context, setID string) (PrivilegeSetRules, error) {
	var out PrivilegeSetRules
	err := st.eachRow(ctx, `SELECT table_id, view_access, edit_access, delete_access, create_access, fields_default,
		view_calc, edit_calc, delete_calc FROM sys_privilege_set_tables WHERE set_id = ? ORDER BY table_id`,
		func(rows *sql.Rows) error {
			var t PrivilegeSetTableRule
			var view, edit, del sql.NullString
			if err := rows.Scan(&t.TableID, &t.View, &t.Edit, &t.Delete, &t.Create, &t.FieldsDefault, &view, &edit, &del); err != nil {
				return fmt.Errorf("failed reading table overrides: %w", err)
			}
			t.ViewCalc, t.EditCalc, t.DeleteCalc = view.String, edit.String, del.String
			out.Tables = append(out.Tables, t)
			return nil
		}, setID)
	if err != nil {
		return PrivilegeSetRules{}, err
	}
	err = st.eachRow(ctx, `SELECT field_id, access FROM sys_privilege_set_fields WHERE set_id = ? ORDER BY field_id`,
		func(rows *sql.Rows) error {
			var f PrivilegeSetFieldRule
			if err := rows.Scan(&f.FieldID, &f.Access); err != nil {
				return fmt.Errorf("failed reading field overrides: %w", err)
			}
			out.Fields = append(out.Fields, f)
			return nil
		}, setID)
	if err != nil {
		return PrivilegeSetRules{}, err
	}
	err = st.eachRow(ctx, `SELECT layout_id, layout_access, records_access FROM sys_privilege_set_layouts WHERE set_id = ? ORDER BY layout_id`,
		func(rows *sql.Rows) error {
			var l PrivilegeSetLayoutRule
			if err := rows.Scan(&l.LayoutID, &l.Layout, &l.Records); err != nil {
				return fmt.Errorf("failed reading layout overrides: %w", err)
			}
			out.Layouts = append(out.Layouts, l)
			return nil
		}, setID)
	if err != nil {
		return PrivilegeSetRules{}, err
	}
	err = st.eachRow(ctx, `SELECT value_list_id, access FROM sys_privilege_set_value_lists WHERE set_id = ? ORDER BY value_list_id`,
		func(rows *sql.Rows) error {
			var v PrivilegeSetValueListRule
			if err := rows.Scan(&v.ValueListID, &v.Access); err != nil {
				return fmt.Errorf("failed reading value list overrides: %w", err)
			}
			out.ValueLists = append(out.ValueLists, v)
			return nil
		}, setID)
	if err != nil {
		return PrivilegeSetRules{}, err
	}
	err = st.eachRow(ctx, `SELECT script_id, access, full_access FROM sys_privilege_set_scripts WHERE set_id = ? ORDER BY script_id`,
		func(rows *sql.Rows) error {
			var sc PrivilegeSetScriptRule
			if err := rows.Scan(&sc.ScriptID, &sc.Access, &sc.FullAccess); err != nil {
				return fmt.Errorf("failed reading script overrides: %w", err)
			}
			out.Scripts = append(out.Scripts, sc)
			return nil
		}, setID)
	return out, err
}

func (st privilegeSetStore) insertSet(ctx context.Context, p PrivilegeSet, now time.Time) error {
	return st.exec(ctx, `INSERT INTO sys_privilege_sets (id, name, name_key, description, builtin, full_access, design,
		manage_accounts, records_default, layouts_default, layout_records_default, value_lists_default, scripts_default,
		bulk_export, bulk_import, fmrest, fmapp, fmwebdirect, fmodata, fmxdbc, allow_print, allow_override_validation,
		change_own_password, idle_disconnect, min_password_length, revision, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, FALSE, FALSE, FALSE, FALSE, ?, ?, ?, ?, ?, ?, ?, ?)`,
		p.ID, p.Name, strings.ToLower(p.Name), p.Description, p.Builtin, p.FullAccess, p.Design,
		p.ManageAccounts, p.RecordsDefault, p.LayoutsDefault, p.LayoutRecordsDefault, p.ValueListsDefault, p.ScriptsDefault,
		p.BulkExport, p.BulkImport, p.FMRest,
		p.AllowPrint, p.AllowOverrideValidation, p.ChangeOwnPassword, p.IdleDisconnect, p.MinPasswordLength, p.Revision, now, now)
}

func (st privilegeSetStore) updateSet(ctx context.Context, p PrivilegeSet, now time.Time) error {
	return st.exec(ctx, `UPDATE sys_privilege_sets SET name = ?, name_key = ?, description = ?, design = ?,
		manage_accounts = ?, records_default = ?, layouts_default = ?, layout_records_default = ?,
		value_lists_default = ?, scripts_default = ?, bulk_export = ?, bulk_import = ?, fmrest = ?,
		allow_print = ?, allow_override_validation = ?, change_own_password = ?, idle_disconnect = ?,
		min_password_length = ?, revision = ?, updated_at = ? WHERE id = ?`,
		p.Name, strings.ToLower(p.Name), p.Description, p.Design,
		p.ManageAccounts, p.RecordsDefault, p.LayoutsDefault, p.LayoutRecordsDefault,
		p.ValueListsDefault, p.ScriptsDefault, p.BulkExport, p.BulkImport, p.FMRest,
		p.AllowPrint, p.AllowOverrideValidation, p.ChangeOwnPassword, p.IdleDisconnect,
		p.MinPasswordLength, p.Revision, now, p.ID)
}

// checkNameFree refuses a name another set holds, ignoring case.
func (st privilegeSetStore) checkNameFree(ctx context.Context, name, exceptID string) error {
	var one int
	err := st.queryRow(ctx, `SELECT 1 FROM sys_privilege_sets WHERE name_key = ? AND id <> ?`,
		strings.ToLower(name), exceptID).Scan(&one)
	if err == nil {
		return ErrPrivilegeSetNameTaken
	}
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	return fmt.Errorf("failed reading privilege set names: %w", err)
}

// accountNamesUsing lists the accounts that hold a set, by name.
func (st privilegeSetStore) accountNamesUsing(ctx context.Context, setID string) ([]string, error) {
	var names []string
	err := st.eachRow(ctx, `SELECT username FROM sys_users WHERE privilege_set_id = ? ORDER BY username`,
		func(rows *sql.Rows) error {
			var n string
			if err := rows.Scan(&n); err != nil {
				return fmt.Errorf("failed reading accounts: %w", err)
			}
			names = append(names, n)
			return nil
		}, setID)
	return names, err
}

// activeOtherFullAccounts counts the active accounts of [Full Access] other than
// userID.
func (st privilegeSetStore) activeOtherFullAccounts(ctx context.Context, userID string) (int, error) {
	var n int
	err := st.queryRow(ctx, `SELECT COUNT(*) FROM sys_users u JOIN sys_privilege_sets p ON p.id = u.privilege_set_id
		WHERE p.full_access = ? AND u.is_active = ? AND u.id <> ?`, true, true, userID).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("failed counting owners: %w", err)
	}
	return n, nil
}

// replaceAllRules writes the overrides of a set as given, every kind.
func (st privilegeSetStore) replaceAllRules(ctx context.Context, setID string, r PrivilegeSetRules) error {
	steps := []func() error{
		func() error {
			if err := st.exec(ctx, `DELETE FROM sys_privilege_set_tables WHERE set_id = ?`, setID); err != nil {
				return err
			}
			for _, t := range r.Tables {
				if err := st.exec(ctx, `INSERT INTO sys_privilege_set_tables (set_id, table_id, view_access, edit_access,
					delete_access, create_access, fields_default, view_calc, edit_calc, delete_calc) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
					setID, t.TableID, t.View, t.Edit, t.Delete, t.Create, t.FieldsDefault, t.ViewCalc, t.EditCalc, t.DeleteCalc); err != nil {
					return err
				}
			}
			return nil
		},
		func() error {
			if err := st.exec(ctx, `DELETE FROM sys_privilege_set_fields WHERE set_id = ?`, setID); err != nil {
				return err
			}
			for _, f := range r.Fields {
				if err := st.exec(ctx, `INSERT INTO sys_privilege_set_fields (set_id, field_id, access) VALUES (?, ?, ?)`,
					setID, f.FieldID, f.Access); err != nil {
					return err
				}
			}
			return nil
		},
		func() error {
			if err := st.exec(ctx, `DELETE FROM sys_privilege_set_layouts WHERE set_id = ?`, setID); err != nil {
				return err
			}
			for _, l := range r.Layouts {
				if err := st.exec(ctx, `INSERT INTO sys_privilege_set_layouts (set_id, layout_id, layout_access, records_access)
					VALUES (?, ?, ?, ?)`, setID, l.LayoutID, l.Layout, l.Records); err != nil {
					return err
				}
			}
			return nil
		},
		func() error {
			if err := st.exec(ctx, `DELETE FROM sys_privilege_set_value_lists WHERE set_id = ?`, setID); err != nil {
				return err
			}
			for _, v := range r.ValueLists {
				if err := st.exec(ctx, `INSERT INTO sys_privilege_set_value_lists (set_id, value_list_id, access) VALUES (?, ?, ?)`,
					setID, v.ValueListID, v.Access); err != nil {
					return err
				}
			}
			return nil
		},
		func() error {
			if err := st.exec(ctx, `DELETE FROM sys_privilege_set_scripts WHERE set_id = ?`, setID); err != nil {
				return err
			}
			for _, sc := range r.Scripts {
				if err := st.exec(ctx, `INSERT INTO sys_privilege_set_scripts (set_id, script_id, access, full_access)
					VALUES (?, ?, ?, ?)`, setID, sc.ScriptID, sc.Access, sc.FullAccess); err != nil {
					return err
				}
			}
			return nil
		},
	}
	for _, step := range steps {
		if err := step(); err != nil {
			return fmt.Errorf("failed writing privilege set overrides: %w", err)
		}
	}
	return nil
}

func (st privilegeSetStore) bumpRevision(ctx context.Context, setID string, now time.Time) error {
	return st.exec(ctx, `UPDATE sys_privilege_sets SET revision = revision + 1, updated_at = ? WHERE id = ?`, now, setID)
}

// ListPrivilegeSets lists every set with the number of accounts that use it.
func (s *Service) ListPrivilegeSets(ctx context.Context, actor PrivilegeSetActor) ([]PrivilegeSetSummary, error) {
	st := s.privilegeSetStore()
	if err := st.authorizeRead(ctx, actor); err != nil {
		return nil, err
	}
	var sets []PrivilegeSet
	err := st.eachRow(ctx, `SELECT `+privilegeSetColumns+` FROM sys_privilege_sets ORDER BY name`, func(rows *sql.Rows) error {
		p, err := scanPrivilegeSet(rows)
		if err != nil {
			return fmt.Errorf("failed reading privilege sets: %w", err)
		}
		sets = append(sets, p)
		return nil
	})
	if err != nil {
		return nil, err
	}
	counts := map[string]int{}
	err = st.eachRow(ctx, `SELECT privilege_set_id, COUNT(*) FROM sys_users WHERE privilege_set_id IS NOT NULL GROUP BY privilege_set_id`,
		func(rows *sql.Rows) error {
			var id string
			var n int
			if err := rows.Scan(&id, &n); err != nil {
				return fmt.Errorf("failed counting accounts: %w", err)
			}
			counts[id] = n
			return nil
		})
	if err != nil {
		return nil, err
	}
	out := make([]PrivilegeSetSummary, 0, len(sets))
	for _, p := range sets {
		out = append(out, PrivilegeSetSummary{PrivilegeSet: p, Accounts: counts[p.ID]})
	}
	return out, nil
}

// GetPrivilegeSet returns one set's settings.
func (s *Service) GetPrivilegeSet(ctx context.Context, actor PrivilegeSetActor, id string) (PrivilegeSet, error) {
	st := s.privilegeSetStore()
	if err := st.authorizeRead(ctx, actor); err != nil {
		return PrivilegeSet{}, err
	}
	return st.getSet(ctx, id)
}

// GetPrivilegeSetRules returns the overrides of one set.
func (s *Service) GetPrivilegeSetRules(ctx context.Context, actor PrivilegeSetActor, id string) (PrivilegeSetRules, error) {
	st := s.privilegeSetStore()
	if err := st.authorizeRead(ctx, actor); err != nil {
		return PrivilegeSetRules{}, err
	}
	if _, err := st.getSet(ctx, id); err != nil {
		return PrivilegeSetRules{}, err
	}
	return st.loadRules(ctx, id)
}

// CreatePrivilegeSet adds a set with the settings given and no overrides (5.2).
func (s *Service) CreatePrivilegeSet(ctx context.Context, actor PrivilegeSetActor, ch PrivilegeSetChanges) (PrivilegeSet, error) {
	set := PrivilegeSet{
		ID: uuid.NewString(), ManageAccounts: "none", RecordsDefault: "none", LayoutsDefault: "none",
		LayoutRecordsDefault: "view_only", ValueListsDefault: "none", ScriptsDefault: "none", Revision: 1,
	}
	ch.applyTo(&set)
	var out PrivilegeSet
	err := s.inPrivilegeSetTx(ctx, func(st privilegeSetStore) error {
		if err := st.authorizeChange(ctx, actor, set, PrivilegeSetRules{}); err != nil {
			return err
		}
		if err := set.validate(); err != nil {
			return err
		}
		if err := st.checkNameFree(ctx, set.Name, ""); err != nil {
			return err
		}
		if err := st.insertSet(ctx, set, time.Now().UTC()); err != nil {
			return err
		}
		out = set
		return nil
	})
	return out, err
}

// UpdatePrivilegeSet changes the settings of a set (5.2). The built-in sets are
// fixed (2.1, question 9.1 is open for two of them).
func (s *Service) UpdatePrivilegeSet(ctx context.Context, actor PrivilegeSetActor, id string, ch PrivilegeSetChanges) (PrivilegeSet, error) {
	var out PrivilegeSet
	err := s.inPrivilegeSetTx(ctx, func(st privilegeSetStore) error {
		cur, err := st.getSet(ctx, id)
		if err != nil {
			return err
		}
		if cur.Builtin != "" {
			return ErrPrivilegeSetBuiltIn
		}
		rules, err := st.loadRules(ctx, id)
		if err != nil {
			return err
		}
		next := cur
		ch.applyTo(&next)
		if err := st.authorizeChange(ctx, actor, next, rules); err != nil {
			return err
		}
		if err := next.validate(); err != nil {
			return err
		}
		if err := rules.validate(next); err != nil {
			return err
		}
		if err := st.checkNameFree(ctx, next.Name, id); err != nil {
			return err
		}
		next.Revision = cur.Revision + 1
		if err := st.updateSet(ctx, next, time.Now().UTC()); err != nil {
			return err
		}
		out = next
		return nil
	})
	return out, err
}

// DeletePrivilegeSet deletes a set no account uses (5.2: 409 otherwise, with the
// accounts that use it).
func (s *Service) DeletePrivilegeSet(ctx context.Context, actor PrivilegeSetActor, id string) error {
	return s.inPrivilegeSetTx(ctx, func(st privilegeSetStore) error {
		cur, err := st.getSet(ctx, id)
		if err != nil {
			return err
		}
		if cur.Builtin != "" {
			return ErrPrivilegeSetBuiltIn
		}
		rules, err := st.loadRules(ctx, id)
		if err != nil {
			return err
		}
		if err := st.authorizeChange(ctx, actor, cur, rules); err != nil {
			return err
		}
		accounts, err := st.accountNamesUsing(ctx, id)
		if err != nil {
			return err
		}
		if len(accounts) > 0 {
			return &PrivilegeSetInUseError{Accounts: accounts}
		}
		return st.exec(ctx, `DELETE FROM sys_privilege_sets WHERE id = ?`, id)
	})
}

// DuplicatePrivilegeSet copies a set, its settings and overrides, under the next
// free name ("Name 2"), as FileMaker's Duplicate does. A copy of [Full Access] is
// a set with design and limited account management, since the full grant is the
// built-in's alone.
func (s *Service) DuplicatePrivilegeSet(ctx context.Context, actor PrivilegeSetActor, id string) (PrivilegeSet, error) {
	var out PrivilegeSet
	err := s.inPrivilegeSetTx(ctx, func(st privilegeSetStore) error {
		src, err := st.getSet(ctx, id)
		if err != nil {
			return err
		}
		rules, err := st.loadRules(ctx, id)
		if err != nil {
			return err
		}
		name, err := st.nextSetName(ctx, src.Name)
		if err != nil {
			return err
		}
		cp := src
		cp.ID = uuid.NewString()
		cp.Name = name
		cp.Builtin = ""
		cp.Revision = 1
		if src.FullAccess {
			cp.FullAccess = false
			cp.Design = true
			cp.ManageAccounts = "limited"
			rules = PrivilegeSetRules{}
		}
		if err := st.authorizeChange(ctx, actor, cp, rules); err != nil {
			return err
		}
		if err := cp.validate(); err != nil {
			return err
		}
		if err := rules.validate(cp); err != nil {
			return err
		}
		if err := st.insertSet(ctx, cp, time.Now().UTC()); err != nil {
			return err
		}
		if err := st.replaceAllRules(ctx, cp.ID, rules); err != nil {
			return err
		}
		out = cp
		return nil
	})
	return out, err
}

// changePrivilegeSetRules writes the overrides a set holds after edit runs. Only
// an owner may change the field, layout, value list and script overrides (6).
func (s *Service) changePrivilegeSetRules(ctx context.Context, actor PrivilegeSetActor, id string, ownerOnly bool, edit func(*PrivilegeSetRules)) error {
	return s.inPrivilegeSetTx(ctx, func(st privilegeSetStore) error {
		if ownerOnly && !actor.Full {
			return privilegeSetForbidden("only an owner may change this kind of override")
		}
		set, err := st.getSet(ctx, id)
		if err != nil {
			return err
		}
		if set.Builtin != "" {
			return ErrPrivilegeSetBuiltIn
		}
		rules, err := st.loadRules(ctx, id)
		if err != nil {
			return err
		}
		edit(&rules)
		if err := st.authorizeChange(ctx, actor, set, rules); err != nil {
			return err
		}
		if err := rules.validate(set); err != nil {
			return err
		}
		if err := st.replaceAllRules(ctx, id, rules); err != nil {
			return err
		}
		return st.bumpRevision(ctx, id, time.Now().UTC())
	})
}

// ReplacePrivilegeSetTables replaces the table overrides of a set (2.2).
func (s *Service) ReplacePrivilegeSetTables(ctx context.Context, actor PrivilegeSetActor, id string, tables []PrivilegeSetTableRule) error {
	return s.changePrivilegeSetRules(ctx, actor, id, false, func(r *PrivilegeSetRules) { r.Tables = tables })
}

// ReplacePrivilegeSetFields replaces the field overrides of a set (2.2).
func (s *Service) ReplacePrivilegeSetFields(ctx context.Context, actor PrivilegeSetActor, id string, fields []PrivilegeSetFieldRule) error {
	return s.changePrivilegeSetRules(ctx, actor, id, true, func(r *PrivilegeSetRules) { r.Fields = fields })
}

// ReplacePrivilegeSetLayouts replaces the layout overrides of a set (2.2).
func (s *Service) ReplacePrivilegeSetLayouts(ctx context.Context, actor PrivilegeSetActor, id string, layouts []PrivilegeSetLayoutRule) error {
	return s.changePrivilegeSetRules(ctx, actor, id, true, func(r *PrivilegeSetRules) { r.Layouts = layouts })
}

// ReplacePrivilegeSetValueLists replaces the value list overrides of a set (2.2).
func (s *Service) ReplacePrivilegeSetValueLists(ctx context.Context, actor PrivilegeSetActor, id string, lists []PrivilegeSetValueListRule) error {
	return s.changePrivilegeSetRules(ctx, actor, id, true, func(r *PrivilegeSetRules) { r.ValueLists = lists })
}

// ReplacePrivilegeSetScripts replaces the script overrides of a set (2.2).
func (s *Service) ReplacePrivilegeSetScripts(ctx context.Context, actor PrivilegeSetActor, id string, scripts []PrivilegeSetScriptRule) error {
	return s.changePrivilegeSetRules(ctx, actor, id, true, func(r *PrivilegeSetRules) { r.Scripts = scripts })
}

// AssignPrivilegeSet gives an account a set (5.2). An account cannot change its
// own set, and a delegating account can neither give a set more than its own,
// nor move an account whose set is more than its own. The last active account
// of [Full Access] cannot be moved (6).
func (s *Service) AssignPrivilegeSet(ctx context.Context, actor PrivilegeSetActor, userID, setID string) error {
	return s.inPrivilegeSetTx(ctx, func(st privilegeSetStore) error {
		target, err := st.getSet(ctx, setID)
		if err != nil {
			return err
		}
		targetRules, err := st.loadRules(ctx, setID)
		if err != nil {
			return err
		}
		currentID, err := st.setIDOf(ctx, userID)
		if err != nil {
			return err
		}
		if currentID == setID {
			return nil
		}
		var current PrivilegeSet
		if currentID != "" {
			if current, err = st.getSet(ctx, currentID); err != nil {
				return err
			}
		}
		if !actor.Full {
			if actor.UserID == userID {
				return privilegeSetForbidden("an account cannot change its own set")
			}
			if currentID != "" {
				currentRules, err := st.loadRules(ctx, currentID)
				if err != nil {
					return err
				}
				if err := st.authorizeChange(ctx, actor, current, currentRules); err != nil {
					return err
				}
			}
			if err := st.authorizeChange(ctx, actor, target, targetRules); err != nil {
				return err
			}
		}
		if currentID != "" && current.FullAccess && !target.FullAccess {
			others, err := st.activeOtherFullAccounts(ctx, userID)
			if err != nil {
				return err
			}
			if others == 0 {
				return ErrPrivilegeSetLastOwner
			}
		}
		return st.exec(ctx, `UPDATE sys_users SET privilege_set_id = ? WHERE id = ?`, setID, userID)
	})
}

func (st privilegeSetStore) listAllSets(ctx context.Context) ([]PrivilegeSet, error) {
	var sets []PrivilegeSet
	err := st.eachRow(ctx, `SELECT `+privilegeSetColumns+` FROM sys_privilege_sets ORDER BY name`, func(rows *sql.Rows) error {
		p, err := scanPrivilegeSet(rows)
		if err != nil {
			return fmt.Errorf("failed reading privilege sets: %w", err)
		}
		sets = append(sets, p)
		return nil
	})
	return sets, err
}

func (st privilegeSetStore) extendedPrivileges(ctx context.Context, setID string) (fmapp, fmwebdirect, fmodata, fmxdbc bool, err error) {
	err = st.queryRow(ctx, `SELECT fmapp, fmwebdirect, fmodata, fmxdbc FROM sys_privilege_sets WHERE id = ?`, setID).
		Scan(&fmapp, &fmwebdirect, &fmodata, &fmxdbc)
	return fmapp, fmwebdirect, fmodata, fmxdbc, err
}

func (st privilegeSetStore) insertImportedSet(ctx context.Context, p BundlePrivilegeSet, now time.Time) error {
	return st.exec(ctx, `INSERT INTO sys_privilege_sets (id, name, name_key, description, builtin, full_access, design,
		manage_accounts, records_default, layouts_default, layout_records_default, value_lists_default, scripts_default,
		bulk_export, bulk_import, fmrest, fmapp, fmwebdirect, fmodata, fmxdbc, allow_print, allow_override_validation,
		change_own_password, idle_disconnect, min_password_length, revision, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 1, ?, ?)`,
		p.ID, p.Name, strings.ToLower(p.Name), p.Description, p.Builtin, p.FullAccess, p.Design,
		p.ManageAccounts, p.RecordsDefault, p.LayoutsDefault, p.LayoutRecordsDefault, p.ValueListsDefault, p.ScriptsDefault,
		p.BulkExport, p.BulkImport, p.FMRest, p.FMApp, p.FMWebDirect, p.FMOData, p.FMXDBC,
		p.AllowPrint, p.AllowOverrideValidation, p.ChangeOwnPassword, p.IdleDisconnect, p.MinPasswordLength, now, now)
}

func (s *Service) exportPrivilegeSets(ctx context.Context) ([]BundlePrivilegeSet, error) {
	st := s.privilegeSetStore()
	sets, err := st.listAllSets(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]BundlePrivilegeSet, 0, len(sets))
	for _, p := range sets {
		fmapp, fmweb, fmodata, fmxdbc, err := st.extendedPrivileges(ctx, p.ID)
		if err != nil {
			return nil, fmt.Errorf("failed reading extended privileges of %q: %w", p.Name, err)
		}
		rules, err := st.loadRules(ctx, p.ID)
		if err != nil {
			return nil, fmt.Errorf("failed reading rules of %q: %w", p.Name, err)
		}
		out = append(out, BundlePrivilegeSet{
			ID:                      p.ID,
			Name:                    p.Name,
			Description:             p.Description,
			Builtin:                 p.Builtin,
			FullAccess:              p.FullAccess,
			Design:                  p.Design,
			ManageAccounts:          p.ManageAccounts,
			RecordsDefault:          p.RecordsDefault,
			LayoutsDefault:          p.LayoutsDefault,
			LayoutRecordsDefault:    p.LayoutRecordsDefault,
			ValueListsDefault:       p.ValueListsDefault,
			ScriptsDefault:          p.ScriptsDefault,
			BulkExport:              p.BulkExport,
			BulkImport:              p.BulkImport,
			FMRest:                  p.FMRest,
			FMApp:                   fmapp,
			FMWebDirect:             fmweb,
			FMOData:                 fmodata,
			FMXDBC:                  fmxdbc,
			AllowPrint:              p.AllowPrint,
			AllowOverrideValidation: p.AllowOverrideValidation,
			ChangeOwnPassword:       p.ChangeOwnPassword,
			IdleDisconnect:          p.IdleDisconnect,
			MinPasswordLength:       p.MinPasswordLength,
			Tables:                  rules.Tables,
			Fields:                  rules.Fields,
			Layouts:                 rules.Layouts,
			ValueLists:              rules.ValueLists,
			Scripts:                 rules.Scripts,
		})
	}
	return out, nil
}

func (s *Service) exportAccountSetIDs(ctx context.Context) (map[string]string, error) {
	st := s.privilegeSetStore()
	out := map[string]string{}
	err := st.eachRow(ctx, `SELECT id, privilege_set_id FROM sys_users WHERE privilege_set_id IS NOT NULL`, func(rows *sql.Rows) error {
		var userID, setID string
		if err := rows.Scan(&userID, &setID); err != nil {
			return err
		}
		out[userID] = setID
		return nil
	})
	return out, err
}

func (s *Service) setAccountPrivilegeSet(ctx context.Context, userID, setID string) error {
	st := s.privilegeSetStore()
	return st.exec(ctx, `UPDATE sys_users SET privilege_set_id = ? WHERE id = ?`, setID, userID)
}

func (s *Service) assignImportedAccountPrivilegeSet(ctx context.Context, userID, setID string) error {
	st := s.privilegeSetStore()
	oldSetID, err := st.setIDOf(ctx, userID)
	if err != nil {
		return err
	}
	if err := st.exec(ctx, `UPDATE sys_users SET privilege_set_id = ? WHERE id = ?`, setID, userID); err != nil {
		return err
	}
	if oldSetID != "" && oldSetID != setID {
		return st.deleteIfUnused(ctx, oldSetID)
	}
	return nil
}

func (s *Service) listPrivilegeSetIDs(ctx context.Context) (map[string]bool, error) {
	st := s.privilegeSetStore()
	sets, err := st.listAllSets(ctx)
	if err != nil {
		return nil, err
	}
	out := make(map[string]bool, len(sets))
	for _, p := range sets {
		out[p.ID] = true
	}
	return out, nil
}

func (s *Service) deletePrivilegeSetByID(ctx context.Context, id string) error {
	st := s.privilegeSetStore()
	return st.exec(ctx, `DELETE FROM sys_privilege_sets WHERE id = ? AND builtin = '' AND NOT EXISTS (SELECT 1 FROM sys_users WHERE privilege_set_id = ?)`, id, id)
}

func (s *Service) importBundlePrivilegeSets(
	ctx context.Context,
	sets []BundlePrivilegeSet,
	tableIDs, columnIDs, layoutIDs, valueListIDs, scriptIDs map[string]string,
) (idMap map[string]string, undo []func(context.Context) error, warnings []string, err error) {
	idMap = map[string]string{}
	if len(sets) == 0 {
		return idMap, nil, nil, nil
	}
	st := s.privilegeSetStore()
	existing, err := st.listAllSets(ctx)
	if err != nil {
		return nil, nil, nil, err
	}
	byID := make(map[string]PrivilegeSet, len(existing))
	byKey := make(map[string]PrivilegeSet, len(existing))
	byBuiltin := make(map[string]PrivilegeSet, 4)
	for _, e := range existing {
		byID[e.ID] = e
		byKey[strings.ToLower(e.Name)] = e
		if e.Builtin != "" {
			byBuiltin[e.Builtin] = e
		}
	}

	now := time.Now().UTC()
	for _, ps := range sets {
		builtin := ps.Builtin
		if builtin == "" {
			switch strings.ToLower(strings.TrimSpace(ps.Name)) {
			case strings.ToLower(privilegeSetFullAccess):
				builtin = "full_access"
			case strings.ToLower(privilegeSetDataEntryOnly):
				builtin = "data_entry_only"
			case strings.ToLower(privilegeSetReadOnlyAccess):
				builtin = "read_only_access"
			}
		}
		if builtin != "" {
			if target, ok := byBuiltin[builtin]; ok {
				idMap[ps.ID] = target.ID
				if !target.FullAccess && ps.FMRest && !target.FMRest {
					users, uerr := st.accountNamesUsing(ctx, target.ID)
					if uerr != nil {
						return nil, undo, warnings, uerr
					}
					if len(users) == 0 {
						prevRest := target.FMRest
						if err := st.exec(ctx, `UPDATE sys_privilege_sets SET fmrest = TRUE, revision = revision + 1, updated_at = ? WHERE id = ?`, now, target.ID); err != nil {
							return nil, undo, warnings, err
						}
						tid := target.ID
						undo = append(undo, func(bg context.Context) error {
							return s.privilegeSetStore().exec(bg, `UPDATE sys_privilege_sets SET fmrest = ? WHERE id = ?`, prevRest, tid)
						})
					}
				}
				continue
			}
		}

		if existingSet, ok := byID[ps.ID]; ok && ps.ID != "" {
			idMap[ps.ID] = existingSet.ID
			continue
		}

		name := strings.TrimSpace(ps.Name)
		if name == "" {
			name = "Migrated"
		}
		if _, taken := byKey[strings.ToLower(name)]; taken {
			base := name
			candidate := base + " (migrated)"
			for n := 2; ; n++ {
				if _, used := byKey[strings.ToLower(candidate)]; !used {
					break
				}
				candidate = fmt.Sprintf("%s (migrated %d)", base, n)
			}
			warnings = append(warnings, fmt.Sprintf("Privilege set %q already exists in this database; imported as %q instead", ps.Name, candidate))
			name = candidate
		}

		dst := normalizeImportedPrivilegeSet(ps, uuid.NewString(), name)
		if err := st.insertImportedSet(ctx, dst, now); err != nil {
			return nil, undo, warnings, err
		}
		createdID := dst.ID
		undo = append(undo, func(bg context.Context) error {
			return s.privilegeSetStore().exec(bg, `DELETE FROM sys_privilege_sets WHERE id = ?`, createdID)
		})
		byID[dst.ID] = PrivilegeSet{ID: dst.ID, Name: dst.Name}
		byKey[strings.ToLower(dst.Name)] = byID[dst.ID]
		idMap[ps.ID] = dst.ID

		rules := remapPrivilegeSetRules(ps, tableIDs, columnIDs, layoutIDs, valueListIDs, scriptIDs)
		if err := st.replaceAllRules(ctx, dst.ID, rules); err != nil {
			return nil, undo, warnings, err
		}
	}
	return idMap, undo, warnings, nil
}

func normalizeImportedPrivilegeSet(ps BundlePrivilegeSet, id, name string) BundlePrivilegeSet {
	ps.ID = id
	ps.Name = name
	if len(ps.Name) > 128 {
		ps.Name = ps.Name[:128]
	}
	if !oneOf(ps.ManageAccounts, "none", "limited", "full") {
		ps.ManageAccounts = "none"
	}
	if !ps.FullAccess && ps.ManageAccounts == "full" {
		ps.ManageAccounts = "limited"
	}
	if !oneOf(ps.RecordsDefault, "none", "read_only", "read_write") {
		ps.RecordsDefault = "none"
	}
	if !oneOf(ps.LayoutsDefault, "none", "view_only", "modifiable") {
		ps.LayoutsDefault = "view_only"
	}
	if !ps.Design && ps.LayoutsDefault == "modifiable" {
		ps.LayoutsDefault = "view_only"
	}
	if !oneOf(ps.LayoutRecordsDefault, "view_only", "modifiable") {
		ps.LayoutRecordsDefault = "view_only"
	}
	if !oneOf(ps.ValueListsDefault, "none", "view_only", "modifiable") {
		ps.ValueListsDefault = "view_only"
	}
	if !ps.Design && ps.ValueListsDefault == "modifiable" {
		ps.ValueListsDefault = "view_only"
	}
	if !oneOf(ps.ScriptsDefault, "none", "executable", "modifiable") {
		ps.ScriptsDefault = "executable"
	}
	if !ps.Design && ps.ScriptsDefault == "modifiable" {
		ps.ScriptsDefault = "executable"
	}
	if ps.MinPasswordLength < 0 {
		ps.MinPasswordLength = 0
	}
	return ps
}

func remapPrivilegeSetRules(
	ps BundlePrivilegeSet,
	tableIDs, columnIDs, layoutIDs, valueListIDs, scriptIDs map[string]string,
) PrivilegeSetRules {
	var out PrivilegeSetRules
	seenTables := make(map[string]bool, len(ps.Tables))
	for _, t := range ps.Tables {
		dstID := tableIDs[t.TableID]
		if dstID == "" || seenTables[dstID] {
			continue
		}
		seenTables[dstID] = true
		t.TableID = dstID
		if !oneOf(t.View, "yes", "no") {
			t.View = "no"
		}
		if !oneOf(t.Edit, "yes", "no") {
			t.Edit = "no"
		}
		if !oneOf(t.Delete, "yes", "no") {
			t.Delete = "no"
		}
		if !oneOf(t.FieldsDefault, "modifiable", "view_only", "no_access") {
			t.FieldsDefault = "modifiable"
		}
		out.Tables = append(out.Tables, t)
	}
	seenFields := make(map[string]bool, len(ps.Fields))
	for _, f := range ps.Fields {
		dstID := columnIDs[f.FieldID]
		if dstID == "" || seenFields[dstID] {
			continue
		}
		seenFields[dstID] = true
		f.FieldID = dstID
		if !oneOf(f.Access, "modifiable", "view_only", "no_access") {
			f.Access = "no_access"
		}
		out.Fields = append(out.Fields, f)
	}
	seenLayouts := make(map[string]bool, len(ps.Layouts))
	for _, l := range ps.Layouts {
		dstID := layoutIDs[l.LayoutID]
		if dstID == "" || seenLayouts[dstID] {
			continue
		}
		seenLayouts[dstID] = true
		l.LayoutID = dstID
		if !oneOf(l.Layout, "no_access", "view_only", "modifiable") {
			l.Layout = "view_only"
		}
		if !ps.Design && l.Layout == "modifiable" {
			l.Layout = "view_only"
		}
		if !oneOf(l.Records, "view_only", "modifiable") {
			l.Records = "view_only"
		}
		out.Layouts = append(out.Layouts, l)
	}
	seenVLs := make(map[string]bool, len(ps.ValueLists))
	for _, v := range ps.ValueLists {
		dstID := valueListIDs[v.ValueListID]
		if dstID == "" || seenVLs[dstID] {
			continue
		}
		seenVLs[dstID] = true
		v.ValueListID = dstID
		if !oneOf(v.Access, "no_access", "view_only", "modifiable") {
			v.Access = "view_only"
		}
		if !ps.Design && v.Access == "modifiable" {
			v.Access = "view_only"
		}
		out.ValueLists = append(out.ValueLists, v)
	}
	seenScripts := make(map[string]bool, len(ps.Scripts))
	for _, sc := range ps.Scripts {
		dstID := scriptIDs[sc.ScriptID]
		if dstID == "" || seenScripts[dstID] {
			continue
		}
		seenScripts[dstID] = true
		sc.ScriptID = dstID
		if !oneOf(sc.Access, "no_access", "executable", "modifiable") {
			sc.Access = "executable"
		}
		if !ps.Design && sc.Access == "modifiable" {
			sc.Access = "executable"
		}
		sc.FullAccess = false
		out.Scripts = append(out.Scripts, sc)
	}
	return out
}
