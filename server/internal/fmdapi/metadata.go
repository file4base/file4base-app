package fmdapi

import (
	"context"
	"errors"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"github.com/file4base/file4base-app/server/internal/auth"
	"github.com/file4base/file4base-app/server/internal/data"
	"github.com/file4base/file4base-app/server/internal/dbal"
	"github.com/file4base/file4base-app/server/internal/schema"
)

// The metadata endpoints: the layout and script menus, and a layout's
// fields and portals as the layout contract gives them (schema).

// metadataSession runs a metadata call through the checks every call with a
// session makes, in their order, and opens its database's catalog.
func (h *Handler) metadataSession(req *request) (auth.Session, dbal.DatabaseDriver, *Error) {
	sess, err := h.bearer(req, true)
	if err != nil {
		return auth.Session{}, nil, err
	}
	driver, derr := h.deps.Databases.DriverFor(req.Context(), sess.Database)
	if derr != nil {
		return auth.Session{}, nil, engineError("-1")
	}
	return sess, driver, nil
}

// layouts lists the layout menu: GET {version}/databases/{database}/layouts.
// A layout the account has no access to is left out; a folder is listed
// whatever its contents, as FileMaker Server lists it.
func (h *Handler) layouts(w http.ResponseWriter, req *request) {
	sess, driver, err := h.metadataSession(req)
	if err != nil {
		writeError(w, err)
		return
	}
	ctx, svc := req.Context(), schema.NewService(driver)
	menu, merr := svc.Menu(ctx, schema.CatalogLayouts)
	if merr != nil {
		writeError(w, engineError("-1"))
		return
	}
	hidden, herr := hiddenLayouts(ctx, svc, sess, menu)
	if herr != nil {
		writeError(w, engineError("-1"))
		return
	}
	occurrences, oerr := svc.ListTableOccurrences(ctx)
	if oerr != nil {
		writeError(w, engineError("-1"))
		return
	}
	occName := map[string]string{}
	for _, o := range occurrences {
		occName[o.ID] = o.Name
	}
	var list func([]*schema.CatalogNode) []Object
	list = func(nodes []*schema.CatalogNode) []Object {
		out := []Object{}
		for _, n := range nodes {
			switch n.Kind {
			case schema.MenuFolder:
				out = append(out, Object{{"name", n.Name}, {"isFolder", true}, {"folderLayoutNames", list(n.Items)}})
			case schema.MenuSeparator:
				out = append(out, Object{{"name", "-"}, {"table", occName[n.TableOccurrenceID]}})
			case schema.MenuLayout:
				if !hidden[n.ID] {
					out = append(out, Object{{"name", n.Name}, {"table", occName[n.TableOccurrenceID]}})
				}
			}
		}
		return out
	}
	writeOK(w, Object{{"layouts", list(menu)}}, true)
}

// hiddenLayouts are the layouts an account has no access to. An owner or an
// administrator reaches them all.
func hiddenLayouts(ctx context.Context, svc *schema.Service, sess auth.Session, nodes []*schema.CatalogNode) (map[string]bool, error) {
	hidden := map[string]bool{}
	if sess.IsAdmin() {
		return hidden, nil
	}
	var walk func([]*schema.CatalogNode) error
	walk = func(list []*schema.CatalogNode) error {
		for _, n := range list {
			switch n.Kind {
			case schema.MenuFolder:
				if err := walk(n.Items); err != nil {
					return err
				}
			case schema.MenuLayout:
				level, err := svc.LayoutAccess(ctx, sess.UserID, n.ID)
				if err != nil {
					return err
				}
				if level == schema.AccessNone {
					hidden[n.ID] = true
				}
			}
		}
		return nil
	}
	if err := walk(nodes); err != nil {
		return nil, err
	}
	return hidden, nil
}

// scripts lists the script menu: GET {version}/databases/{database}/scripts.
func (h *Handler) scripts(w http.ResponseWriter, req *request) {
	_, driver, err := h.metadataSession(req)
	if err != nil {
		writeError(w, err)
		return
	}
	menu, merr := schema.NewService(driver).Menu(req.Context(), schema.CatalogScripts)
	if merr != nil {
		writeError(w, engineError("-1"))
		return
	}
	var list func([]*schema.CatalogNode) []Object
	list = func(nodes []*schema.CatalogNode) []Object {
		out := []Object{}
		for _, n := range nodes {
			switch n.Kind {
			case schema.MenuFolder:
				out = append(out, Object{{"name", n.Name}, {"folderScriptNames", list(n.Items)}, {"isFolder", true}})
			case schema.MenuSeparator:
				out = append(out, Object{{"name", "-"}, {"isFolder", false}})
			case schema.MenuScript:
				out = append(out, Object{{"name", n.Name}, {"isFolder", false}})
			}
		}
		return out
	}
	writeOK(w, Object{{"scripts", list(menu)}}, true)
}

// layoutContract finds the layout a call names, if the account may see it,
// and reads its contract.
func (h *Handler) layoutContract(req *request) (*schema.ResolvedLayout, auth.Session, dbal.DatabaseDriver, *Error) {
	sess, driver, err := h.metadataSession(req)
	if err != nil {
		return nil, sess, nil, err
	}
	ctx, svc := req.Context(), schema.NewService(driver)
	item, lerr := svc.LayoutByName(ctx, req.params["layout"])
	if errors.Is(lerr, schema.ErrLayoutNotFound) {
		return nil, sess, nil, engineError("105")
	}
	if lerr != nil {
		return nil, sess, nil, engineError("-1")
	}
	if !sess.IsAdmin() {
		level, aerr := svc.LayoutAccess(ctx, sess.UserID, item.ID)
		if aerr != nil {
			return nil, sess, nil, engineError("-1")
		}
		if level == schema.AccessNone {
			return nil, sess, nil, engineError("105")
		}
	}
	layout, rerr := svc.ResolveLayout(ctx, item.ID)
	if rerr != nil {
		return nil, sess, nil, engineError("-1")
	}
	return layout, sess, driver, nil
}

// layout describes a layout: GET {version}/databases/{database}/layouts/
// {layout}, its fields (fieldMetaData) and its portals' (portalMetaData),
// keyed by portal name. A recordId must name one of the layout's records.
func (h *Handler) layout(w http.ResponseWriter, req *request) {
	layout, sess, driver, err := h.layoutContract(req)
	if err != nil {
		writeError(w, err)
		return
	}
	var anchorRecord *schema.ValueListRecord
	if v, ok := parseQuery(req.URL.RawQuery).Get("recordId"); ok {
		rowID, err := checkLayoutRecord(req.Context(), driver, sess, layout, v)
		if err != nil {
			writeError(w, err)
			return
		}
		anchorRecord = &schema.ValueListRecord{Table: layout.Table, ID: rowID}
	}
	access, aerr := newLayoutFieldAccess(req.Context(), driver, sess)
	if aerr != nil {
		writeError(w, engineError("-1"))
		return
	}
	type vlRef struct{ id, name string }
	var vlRefs []vlRef
	seenVL := map[string]bool{}
	collectVL := func(f schema.LayoutField) {
		if f.ValueListID == "" || f.ValueList == "" || seenVL[f.ValueList] {
			return
		}
		seenVL[f.ValueList] = true
		vlRefs = append(vlRefs, vlRef{id: f.ValueListID, name: f.ValueList})
	}
	fields := make([]Object, 0, len(layout.Fields))
	for _, f := range layout.Fields {
		hidden, ferr := access.hides(req.Context(), f)
		if ferr != nil {
			writeError(w, engineError("-1"))
			return
		}
		if hidden {
			fields = append(fields, noAccessFieldMetaData())
			continue
		}
		collectVL(f)
		fields = append(fields, fieldMetaData(f))
	}
	portals := map[string][]Object{}
	for _, p := range layout.Portals {
		key := p.DataAPIName()
		if _, seen := portals[key]; seen {
			continue
		}
		rows := make([]Object, 0, len(p.Fields))
		for _, f := range p.Fields {
			hidden, ferr := access.hides(req.Context(), f)
			if ferr != nil {
				writeError(w, engineError("-1"))
				return
			}
			if hidden {
				rows = append(rows, noAccessFieldMetaData())
				continue
			}
			collectVL(f)
			rows = append(rows, fieldMetaData(f))
		}
		portals[key] = rows
	}
	keys := make([]string, 0, len(portals))
	for k := range portals {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	portalMeta := Object{}
	for _, k := range keys {
		portalMeta = append(portalMeta, Field{k, portals[k]})
	}
	resp := Object{{"fieldMetaData", fields}, {"portalMetaData", portalMeta}}
	if len(vlRefs) > 0 {
		svc := schema.NewService(driver)
		reader := layoutDataReader(driver, svc, sess)
		vls := make([]Object, 0, len(vlRefs))
		for _, ref := range vlRefs {
			vlObj, verr := resolveLayoutValueList(req.Context(), svc, reader, ref.id, ref.name, anchorRecord)
			if verr != nil {
				writeError(w, engineError("-1"))
				return
			}
			vls = append(vls, vlObj)
		}
		resp = append(resp, Field{"valueLists", vls})
	}
	writeOK(w, resp, true)
}

func layoutDataReader(driver dbal.DatabaseDriver, svc *schema.Service, sess auth.Session) *data.Service {
	reader := data.NewService(driver).WithDatabase(sess.Database).WithAccount(sess.Username)
	if !sess.IsAdmin() {
		reader.WithReadAccess(func(ctx context.Context, table string) (bool, error) {
			level, err := svc.TableAccess(ctx, sess.UserID, table)
			return level != schema.AccessNone, err
		})
		reader.WithHiddenFields(func(ctx context.Context, table string) (map[string]bool, error) {
			rules, err := svc.RestrictedFields(ctx, sess.UserID, table)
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
	}
	return reader
}

func resolveLayoutValueList(
	ctx context.Context,
	svc *schema.Service,
	reader *data.Service,
	id, name string,
	anchor *schema.ValueListRecord,
) (Object, error) {
	list, err := svc.GetValueList(ctx, id)
	if err != nil {
		return nil, err
	}
	if list.Kind == schema.ValueListCustom {
		items, _, err := svc.ValueListItems(ctx, list.ID, anchor, reader)
		if err != nil {
			return nil, err
		}
		vals := make([]Object, 0, len(items))
		for _, item := range items {
			vals = append(vals, Object{{"displayValue", item.Value}, {"value", item.Value}})
		}
		return Object{{"name", name}, {"type", "customList"}, {"values", vals}}, nil
	}
	if list.RelatedOccurrenceID != nil && anchor == nil {
		return Object{{"name", name}, {"type", ""}, {"values", []Object{}}}, nil
	}
	items, _, err := svc.ValueListItems(ctx, list.ID, anchor, reader)
	if err != nil {
		return nil, err
	}
	vals := make([]Object, 0, len(items))
	for _, item := range items {
		display := item.Value
		if item.Second != nil {
			if list.ShowSecondOnly {
				display = *item.Second
			} else if *item.Second != "" {
				display = item.Value + " " + *item.Second
			}
		}
		vals = append(vals, Object{{"displayValue", display}, {"value", item.Value}})
	}
	return Object{{"name", name}, {"type", "byField"}, {"values", vals}}, nil
}

// checkLayoutRecord checks that the recordId of a layout description names
// a record of the layout's table. A table whose records the account may not
// read has none it can name, so that the answer says nothing of them.
func checkLayoutRecord(ctx context.Context, driver dbal.DatabaseDriver, sess auth.Session, layout *schema.ResolvedLayout, v Value) (string, *Error) {
	id, ok := readInteger(v)
	if !ok || !(id > 0) || id >= 1<<63 || layout.Table == "" {
		return "", engineError("101")
	}
	if !sess.IsAdmin() {
		level, err := schema.NewService(driver).TableAccess(ctx, sess.UserID, layout.Table)
		if err != nil {
			return "", engineError("-1")
		}
		if level == schema.AccessNone {
			return "", engineError("101")
		}
	}
	rowID, err := data.NewService(driver).FindByRecordID(ctx, layout.Table, int64(id))
	if err != nil {
		if errors.Is(err, data.ErrRecordNotFound) {
			return "", engineError("101")
		}
		return "", engineError("-1")
	}
	return rowID, nil
}

// fieldMetaData describes a field object of a layout.
func fieldMetaData(f schema.LayoutField) Object {
	kind, result := f.Column.FieldKind()
	o := f.Column.Options()
	out := Object{
		{"name", f.DataAPIName()},
		{"type", kind},
		{"displayType", displayType(f)},
		{"result", result},
		{"global", o.Global},
		{"autoEnter", o.AutoEnter},
		{"fourDigitYear", o.FourDigitYear},
		{"maxRepeat", o.MaxRepeat},
		{"maxCharacters", o.MaxCharacters},
		{"notEmpty", o.NotEmpty},
		{"numeric", o.Numeric},
		{"timeOfDay", o.TimeOfDay},
	}
	if f.ValueList != "" {
		out = append(out, Field{"valueList", f.ValueList})
	}
	return append(out,
		Field{"repetitionStart", f.RepetitionStart},
		Field{"repetitionEnd", f.RepetitionStart + f.RepetitionsShown - 1})
}

// displayTypes are the Data API's names of File4Base's controls.
var displayTypes = map[string]string{
	"edit_box":           "editText",
	"drop_down_list":     "popupList",
	"pop_up_menu":        "popupMenu",
	"checkbox_set":       "checkBox",
	"radio_button_set":   "radioButtons",
	"drop_down_calendar": "calendar",
}

func displayType(f schema.LayoutField) string {
	if f.Concealed && (f.ControlStyle == "" || f.ControlStyle == "edit_box") {
		// Unverified: no recording has a concealed edit box.
		return "secureText"
	}
	if t, ok := displayTypes[f.ControlStyle]; ok {
		return t
	}
	return "editText"
}

func noAccessFieldMetaData() Object {
	return Object{
		{"name", "<No Access>"},
		{"type", "normal"},
		{"displayType", "editText"},
		{"result", "text"},
		{"global", false},
		{"autoEnter", false},
		{"fourDigitYear", false},
		{"maxRepeat", 1},
		{"maxCharacters", 0},
		{"notEmpty", false},
		{"numeric", false},
		{"timeOfDay", false},
		{"repetitionStart", 1},
		{"repetitionEnd", 1},
	}
}

type layoutFieldAccess struct {
	svc        *schema.Service
	userID     string
	admin      bool
	readable   map[string]bool
	restricted map[string]map[string]bool
}

func newLayoutFieldAccess(_ context.Context, driver dbal.DatabaseDriver, sess auth.Session) (*layoutFieldAccess, error) {
	return &layoutFieldAccess{
		svc:        schema.NewService(driver),
		userID:     sess.UserID,
		admin:      sess.IsAdmin(),
		readable:   map[string]bool{},
		restricted: map[string]map[string]bool{},
	}, nil
}

func (a *layoutFieldAccess) hides(ctx context.Context, f schema.LayoutField) (bool, error) {
	if a.admin || f.TableName == "" {
		return false, nil
	}
	canRead, ok := a.readable[f.TableName]
	if !ok {
		level, err := a.svc.TableAccess(ctx, a.userID, f.TableName)
		if err != nil {
			return false, err
		}
		canRead = level != schema.AccessNone
		a.readable[f.TableName] = canRead
	}
	if !canRead {
		return true, nil
	}
	hidden, ok := a.restricted[f.TableName]
	if !ok {
		rules, err := a.svc.RestrictedFields(ctx, a.userID, f.TableName)
		if err != nil {
			return false, err
		}
		hidden = make(map[string]bool, len(rules))
		for name, acc := range rules {
			if acc == schema.FieldNoAccess {
				hidden[strings.ToLower(name)] = true
			}
		}
		a.restricted[f.TableName] = hidden
	}
	return hidden[strings.ToLower(f.Column.Name)], nil
}

// metadata describes a layout's fields as the Data API's first version
// did: GET {version}/databases/{database}/layouts/{layout}/metadata. A
// repeating field is listed once per repetition shown; portals' fields are
// not listed.
func (h *Handler) metadata(w http.ResponseWriter, req *request) {
	layout, sess, driver, err := h.layoutContract(req)
	if err != nil {
		writeError(w, err)
		return
	}
	access, aerr := newLayoutFieldAccess(req.Context(), driver, sess)
	if aerr != nil {
		writeError(w, engineError("-1"))
		return
	}
	out := []Object{}
	for _, f := range layout.Fields {
		hidden, ferr := access.hides(req.Context(), f)
		if ferr != nil {
			writeError(w, engineError("-1"))
			return
		}
		if hidden {
			continue
		}
		kind, result := f.Column.FieldKind()
		o := f.Column.Options()
		global := "false"
		if o.Global {
			global = "true"
		}
		id := f.Column.SourceFieldID
		if id == "" {
			id = strconv.Itoa(f.Ordinal)
		}
		entry := func(name, id string, repetitions int) Object {
			e := Object{{"name", name}, {"type", kind}, {"result", result}, {"global", global}}
			if f.ValueList != "" {
				e = append(e, Field{"valueList", f.ValueList})
			}
			return append(e, Field{"repetitions", repetitions}, Field{"id", id})
		}
		if o.MaxRepeat <= 1 {
			out = append(out, entry(f.DataAPIName(), id, 1))
			continue
		}
		for r := f.RepetitionStart; r < f.RepetitionStart+f.RepetitionsShown; r++ {
			n := strconv.Itoa(r)
			out = append(out, entry(f.DataAPIName()+"("+n+")", id+"_"+n, f.RepetitionsShown))
		}
	}
	writeOK(w, Object{{"metaData", out}}, true)
}
