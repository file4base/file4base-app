package migration

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/file4base/file4base-app/server/internal/schema"
	"github.com/google/uuid"
)

type privilegeMigrationContext struct {
	root                *xmlNode
	bundle              *schema.SolutionBundle
	tableIDBySourceID   map[string]string
	tableSQLBySourceID  map[string]string
	tableIDByName       map[string]string
	canonicalTableName  map[string]string
	colIDByTableCol     map[string]string
	fieldNamesByTable   map[string]*fieldNameMap
	layoutIDBySource    map[string]string
	layoutIDByName      map[string]string
	valueListIDBySource map[string]string
	valueListIDByName   map[string]string
	scripts             *scriptIndex
}

type extPrivilegeMembership struct {
	listed bool
	byID   map[string]map[string]bool
	byName map[string]map[string]bool
}

func (m extPrivilegeMembership) has(capName, sourceID, setName string) bool {
	if sourceID != "" && m.byID[capName][sourceID] {
		return true
	}
	return m.byName[capName][strings.ToLower(strings.TrimSpace(setName))]
}

func readExtendedPrivilegeMembership(root *xmlNode) extPrivilegeMembership {
	extended := catalogDefinitions(root, []string{"ExtendedPrivilegesCatalog"}, "ExtendedPrivilege")
	out := extPrivilegeMembership{
		listed: len(extended) > 0,
		byID:   map[string]map[string]bool{},
		byName: map[string]map[string]bool{},
	}
	for _, ep := range extended {
		capName := strings.ToLower(strings.TrimSpace(firstAttr(ep, "name", "Name")))
		if capName == "" {
			continue
		}
		if out.byID[capName] == nil {
			out.byID[capName] = map[string]bool{}
			out.byName[capName] = map[string]bool{}
		}
		visitNodes(ep, func(n *xmlNode) {
			if nodeNamed(n, "PrivilegeSetReference") {
				if id := strings.TrimSpace(firstAttr(n, "id", "ID")); id != "" {
					out.byID[capName][id] = true
				}
				if name := strings.ToLower(strings.TrimSpace(firstAttr(n, "name", "Name"))); name != "" {
					out.byName[capName][name] = true
				}
			}
		})
	}
	return out
}

// migratePrivilegeSetsAndAccounts converts FileMaker PrivilegeSetsCatalog,
// ExtendedPrivilegesCatalog, and AccountCatalog/AccountsCatalog into bundle
// privilege sets and linked accounts (docs/specs/privilege_sets.md 4.1-4.3).
func migratePrivilegeSetsAndAccounts(ctx privilegeMigrationContext, report *ConversionReport) {
	ext := readExtendedPrivilegeMembership(ctx.root)
	setNodes := catalogDefinitions(ctx.root, []string{"PrivilegeSetsCatalog", "PrivilegesCatalog"}, "PrivilegeSet")

	setBySourceID := map[string]*schema.BundlePrivilegeSet{}
	setByName := map[string]*schema.BundlePrivilegeSet{}
	limitedReports := map[string][]string{}
	scriptFullAccessReports := map[string][]string{}
	fullAccess := privilegeSetsFullAccess(ctx.root)

	for _, sn := range setNodes {
		rawName := strings.TrimSpace(firstAttr(sn, "name", "Name"))
		if rawName == "" {
			continue
		}
		sourceID := strings.TrimSpace(firstAttr(sn, "id", "ID"))
		ps, limited, scriptFull, otherItems := convertPrivilegeSetNode(ctx, sn, sourceID, rawName, ext)
		for _, it := range otherItems {
			addReportItem(report, it)
		}
		ctx.bundle.PrivilegeSets = append(ctx.bundle.PrivilegeSets, ps)
		stored := &ctx.bundle.PrivilegeSets[len(ctx.bundle.PrivilegeSets)-1]
		if sourceID != "" {
			setBySourceID[sourceID] = stored
		}
		setByName[strings.ToLower(rawName)] = stored
		if len(limited) > 0 {
			limitedReports[strings.ToLower(rawName)] = limited
		}
		if len(scriptFull) > 0 {
			scriptFullAccessReports[strings.ToLower(rawName)] = scriptFull
		}
	}

	accNodes := catalogDefinitions(ctx.root, []string{"AccountCatalog", "AccountsCatalog", "accounts"}, "Account", "account")
	setOfAccount := map[string]string{}
	accountsBySet := map[string][]string{}
	undefinedSets := map[string]string{}
	var undefinedOrder []string

	for _, an := range accNodes {
		acc, items := convertAccountNode(an, fullAccess)
		for _, it := range items {
			addReportItem(report, it)
		}
		if acc == nil {
			continue
		}
		refID, refName := accountPrivilegeSetRef(an)
		var matched *schema.BundlePrivilegeSet
		if refID != "" {
			matched = setBySourceID[refID]
		}
		if matched == nil && refName != "" {
			matched = setByName[strings.ToLower(refName)]
		}
		if matched == nil && refName != "" {
			key := strings.ToLower(refName)
			ps := failSafePrivilegeSet(refName, refID, ext)
			if strings.EqualFold(refName, "[Full Access]") {
				ps = fullAccessBundlePrivilegeSet(refName)
			}
			ctx.bundle.PrivilegeSets = append(ctx.bundle.PrivilegeSets, ps)
			matched = &ctx.bundle.PrivilegeSets[len(ctx.bundle.PrivilegeSets)-1]
			if refID != "" {
				setBySourceID[refID] = matched
			}
			setByName[key] = matched
			if !strings.EqualFold(refName, "[Full Access]") {
				undefinedSets[key] = refName
				undefinedOrder = append(undefinedOrder, refName)
			}
		}

		if matched != nil {
			acc.PrivilegeSetID = matched.ID
			switch {
			case matched.FullAccess:
				acc.Role = "owner"
			case matched.Design:
				acc.Role = "admin"
			default:
				acc.Role = "user"
			}
			accountsBySet[strings.ToLower(matched.Name)] = append(accountsBySet[strings.ToLower(matched.Name)], acc.Username)
		}

		ctx.bundle.Users = append(ctx.bundle.Users, *acc)
		setOfAccount[acc.ID] = refName
	}
	report.Counts.Accounts = len(ctx.bundle.Users)

	for _, it := range applyLayoutAccess(ctx.bundle.Users, setOfAccount, privilegeLayoutAccess(ctx.root, ctx.layoutIDBySource)) {
		addReportItem(report, it)
	}

	if !ext.listed {
		var nonFull []string
		for i := range ctx.bundle.PrivilegeSets {
			ps := &ctx.bundle.PrivilegeSets[i]
			if !ps.FullAccess && len(accountsBySet[strings.ToLower(ps.Name)]) > 0 {
				nonFull = append(nonFull, ps.Name)
			}
		}
		if len(nonFull) > 0 {
			addReportItem(report, ReportItem{
				Category:   CategoryManualActionRequired,
				Domain:     "privilege",
				SourceName: strings.Join(nonFull, ", "),
				Detail: fmt.Sprintf("The document does not list which privilege sets carry the fmrest extended privilege (Access via FileMaker Data API), "+
					"so privilege set(s) %s were imported without fmrest; enable it in Manage Security if accounts in those sets use the Data API", quoteList(nonFull)),
			})
		}
	}

	sort.Strings(undefinedOrder)
	for _, setName := range undefinedOrder {
		addReportItem(report, ReportItem{
			Category:   CategoryManualActionRequired,
			Domain:     "privilege",
			SourceName: setName,
			TargetName: strings.Join(accountsBySet[strings.ToLower(setName)], ", "),
			Detail: fmt.Sprintf("The document does not define the privileges of privilege set %q, so its access was imported as none (#213): "+
				"review in FileMaker which records and layouts it grants and configure the set in Manage Security", setName),
		})
	}

	limitedKeys := make([]string, 0, len(limitedReports))
	for k := range limitedReports {
		limitedKeys = append(limitedKeys, k)
	}
	sort.Strings(limitedKeys)
	for _, k := range limitedKeys {
		set := setByName[k]
		addReportItem(report, ReportItem{
			Category:   CategoryManualActionRequired,
			Domain:     "privilege",
			SourceName: set.Name,
			TargetName: strings.Join(accountsBySet[k], ", "),
			Detail: fmt.Sprintf("Privilege set %q uses limited calculation-based record access (%s); its formulas were kept "+
				"and the affected operations were imported fail-safe as no access until calculation-based record security is enforced",
				set.Name, strings.Join(limitedReports[k], "; ")),
		})
	}

	scriptKeys := make([]string, 0, len(scriptFullAccessReports))
	for k := range scriptFullAccessReports {
		scriptKeys = append(scriptKeys, k)
	}
	sort.Strings(scriptKeys)
	for _, k := range scriptKeys {
		set := setByName[k]
		addReportItem(report, ReportItem{
			Category:   CategoryManualActionRequired,
			Domain:     "privilege",
			SourceName: set.Name,
			Detail: fmt.Sprintf("Privilege set %q runs scripts with full access privileges (%s), which is not enforced yet and was imported disabled",
				set.Name, strings.Join(scriptFullAccessReports[k], ", ")),
		})
	}
}

func accountPrivilegeSetRef(an *xmlNode) (id, name string) {
	if ref := findFirstChild(an, "PrivilegeSetReference"); ref != nil {
		id = strings.TrimSpace(firstAttr(ref, "id", "ID"))
		name = strings.TrimSpace(firstAttr(ref, "name", "Name"))
	}
	if name == "" {
		name = accountPrivilegeSet(an)
	}
	return id, name
}

func fullAccessBundlePrivilegeSet(name string) schema.BundlePrivilegeSet {
	return schema.BundlePrivilegeSet{
		ID:                      uuid.NewString(),
		Name:                    name,
		Description:             "access to everything",
		Builtin:                 "full_access",
		FullAccess:              true,
		Design:                  true,
		ManageAccounts:          "full",
		RecordsDefault:          "read_write",
		LayoutsDefault:          "modifiable",
		LayoutRecordsDefault:    "modifiable",
		ValueListsDefault:       "modifiable",
		ScriptsDefault:          "modifiable",
		BulkExport:              true,
		BulkImport:              true,
		FMRest:                  true,
		AllowPrint:              true,
		AllowOverrideValidation: true,
		ChangeOwnPassword:       true,
	}
}

func failSafePrivilegeSet(name, sourceID string, ext extPrivilegeMembership) schema.BundlePrivilegeSet {
	return schema.BundlePrivilegeSet{
		ID:                   uuid.NewString(),
		Name:                 name,
		ManageAccounts:       "none",
		RecordsDefault:       "none",
		LayoutsDefault:       "view_only",
		LayoutRecordsDefault: "view_only",
		ValueListsDefault:    "view_only",
		ScriptsDefault:       "executable",
		FMRest:               ext.has(schema.CapabilityFMRest, sourceID, name),
		FMApp:                ext.has("fmapp", sourceID, name),
		FMWebDirect:          ext.has("fmwebdirect", sourceID, name),
		FMOData:              ext.has("fmodata", sourceID, name),
		FMXDBC:               ext.has("fmxdbc", sourceID, name),
		AllowPrint:           true,
		ChangeOwnPassword:    true,
	}
}

func convertPrivilegeSetNode(
	ctx privilegeMigrationContext,
	sn *xmlNode,
	sourceID, rawName string,
	ext extPrivilegeMembership,
) (ps schema.BundlePrivilegeSet, limitedNotes, scriptFullNotes []string, extraItems []ReportItem) {
	desc := ""
	if d := findFirstChild(sn, "Description"); d != nil {
		desc = strings.TrimSpace(d.Text)
	}

	ps = schema.BundlePrivilegeSet{
		ID:                      uuid.NewString(),
		Name:                    rawName,
		Description:             desc,
		ManageAccounts:          "none",
		RecordsDefault:          "read_write",
		LayoutsDefault:          "view_only",
		LayoutRecordsDefault:    "modifiable",
		ValueListsDefault:       "view_only",
		ScriptsDefault:          "executable",
		BulkExport:              true,
		BulkImport:              true,
		AllowPrint:              true,
		AllowOverrideValidation: false,
		ChangeOwnPassword:       true,
	}

	switch strings.ToLower(rawName) {
	case "[full access]":
		out := fullAccessBundlePrivilegeSet(rawName)
		if desc != "" {
			out.Description = desc
		}
		return out, nil, nil, nil
	case "[data entry only]":
		ps.Builtin = "data_entry_only"
	case "[read-only access]":
		ps.Builtin = "read_only_access"
	}

	ps.FMRest = ext.has(schema.CapabilityFMRest, sourceID, rawName)
	ps.FMApp = ext.has("fmapp", sourceID, rawName)
	ps.FMWebDirect = ext.has("fmwebdirect", sourceID, rawName)
	ps.FMOData = ext.has("fmodata", sourceID, rawName)
	ps.FMXDBC = ext.has("fmxdbc", sourceID, rawName)
	if ps.FMXDBC {
		extraItems = append(extraItems, ReportItem{
			Category:   CategoryUnsupported,
			Domain:     "privilege",
			SourceName: rawName,
			Detail:     fmt.Sprintf("Privilege set %q enables fmxdbc (ODBC/JDBC), which File4Base does not support", rawName),
		})
	}

	access := findFirstChild(sn, "access")
	if access == nil {
		access = sn
	}

	if other := findFirstChild(access, "Other"); other != nil {
		ps.Design = strings.EqualFold(firstAttr(other, "manageDatabase"), "true")
		if strings.EqualFold(firstAttr(other, "manageAccounts"), "true") {
			ps.ManageAccounts = "limited"
		}
		if exp := firstAttr(other, "Export"); exp != "" {
			ps.BulkExport = strings.EqualFold(exp, "true")
			ps.BulkImport = ps.BulkExport
		}
		if pr := firstAttr(other, "Print"); pr != "" {
			ps.AllowPrint = strings.EqualFold(pr, "true")
		}
		if ov := firstAttr(other, "allowOverride"); ov != "" {
			ps.AllowOverrideValidation = strings.EqualFold(ov, "true")
		}
		if idle := firstAttr(other, "disconnectIdle"); idle != "" {
			ps.IdleDisconnect = strings.EqualFold(idle, "true")
		}
		if cmds := strings.TrimSpace(firstAttr(other, "commands")); cmds != "" &&
			!strings.EqualFold(cmds, "All") && !strings.EqualFold(cmds, "EditingOnly") &&
			!strings.EqualFold(cmds, "Editing only") && !strings.EqualFold(cmds, "Minimum") {
			extraItems = append(extraItems, ReportItem{
				Category:   CategoryUnsupported,
				Domain:     "privilege",
				SourceName: rawName,
				Detail:     fmt.Sprintf("Privilege set %q restricts available menu commands (%q), which File4Base does not enforce", rawName, cmds),
			})
		}
		if pw := findFirstChild(other, "Password"); pw != nil {
			if strings.EqualFold(firstAttr(pw, "prohibitModification"), "true") {
				ps.ChangeOwnPassword = false
			}
			if rawMin := firstAttr(pw, "minimumLength", "minLength"); rawMin != "" {
				if n, err := strconv.Atoi(rawMin); err == nil && n > 0 {
					ps.MinPasswordLength = n
				}
			}
		}
	}

	// Records & Fields
	if records := findFirstChild(access, "Records"); records != nil {
		if !strings.EqualFold(firstAttr(records, "Custom"), "true") {
			view := strings.TrimSpace(firstAttr(records, "View"))
			switch {
			case strings.EqualFold(view, "NoAccess"):
				ps.RecordsDefault = "none"
			case strings.EqualFold(view, "ReadOnly"):
				ps.RecordsDefault = "read_only"
			default:
				hasPartial := false
				canCreate := !strings.EqualFold(firstAttr(records, "Create"), "False")
				canEdit := !strings.EqualFold(firstAttr(records, "Edit"), "False")
				canDel := !strings.EqualFold(firstAttr(records, "Delete"), "False")
				if !canCreate || !canEdit || !canDel {
					hasPartial = true
				}
				if hasPartial {
					ps.RecordsDefault = "read_only"
					for _, tbl := range ctx.bundle.Tables {
						ps.Tables = append(ps.Tables, schema.PrivilegeSetTableRule{
							TableID:       tbl.ID,
							View:          "yes",
							Edit:          boolYesNo(canEdit),
							Delete:        boolYesNo(canDel),
							Create:        canCreate,
							FieldsDefault: "modifiable",
						})
					}
				} else {
					ps.RecordsDefault = "read_write"
				}
			}
		} else {
			ps.RecordsDefault = "none"
			seenTables := map[string]bool{}
			seenFields := map[string]bool{}
			for _, t := range findNodes(records, "Table") {
				if strings.EqualFold(firstAttr(t, "type"), "New") {
					if v := findFirstChild(t, "View"); v != nil && strings.EqualFold(firstAttr(v, "access"), "ReadWrite") {
						ps.RecordsDefault = "read_write"
					} else if v != nil && strings.EqualFold(firstAttr(v, "access"), "ReadOnly") {
						ps.RecordsDefault = "read_only"
					}
					continue
				}
				ref := findFirstChild(t, "BaseTableReference")
				var refID, refName string
				if ref != nil {
					refID = strings.TrimSpace(firstAttr(ref, "id", "ID"))
					refName = strings.TrimSpace(firstAttr(ref, "name", "Name"))
				}
				dstTableID := ctx.resolveTableID(refID, refName)
				sqlTable := ctx.resolveSQLTable(refID, refName)
				if dstTableID == "" || seenTables[dstTableID] {
					continue
				}
				seenTables[dstTableID] = true

				rule := schema.PrivilegeSetTableRule{
					TableID:       dstTableID,
					View:          "yes",
					Edit:          "yes",
					Delete:        "yes",
					Create:        true,
					FieldsDefault: "modifiable",
				}
				mapOp := func(opName string, dst *string, calcDst *string) {
					n := findFirstChild(t, opName)
					if n == nil {
						return
					}
					acc := strings.TrimSpace(firstAttr(n, "access"))
					switch {
					case strings.EqualFold(acc, "NoAccess"):
						*dst = "no"
					case strings.EqualFold(acc, "ReadOnly"):
						*dst = "no"
					case strings.EqualFold(acc, "Limited"), findFirstChild(n, "Calculation") != nil:
						*dst = "no"
						if calcDst != nil {
							if c := findFirstChild(n, "Calculation"); c != nil {
								if txt := findFirstChild(c, "Text"); txt != nil {
									*calcDst = strings.TrimSpace(txt.Text)
								} else {
									*calcDst = strings.TrimSpace(c.Text)
								}
							}
						}
						limitedNotes = append(limitedNotes, fmt.Sprintf("%s %s", refName, strings.ToLower(opName)))
					}
				}
				mapOp("View", &rule.View, &rule.ViewCalc)
				mapOp("Edit", &rule.Edit, &rule.EditCalc)
				mapOp("Delete", &rule.Delete, &rule.DeleteCalc)
				if cn := findFirstChild(t, "Create"); cn != nil {
					acc := strings.TrimSpace(firstAttr(cn, "access"))
					if strings.EqualFold(acc, "NoAccess") || strings.EqualFold(acc, "False") {
						rule.Create = false
					} else if strings.EqualFold(acc, "Limited") || findFirstChild(cn, "Calculation") != nil {
						rule.Create = false
						limitedNotes = append(limitedNotes, fmt.Sprintf("%s create", refName))
					}
				}
				if rule.View == "no" {
					rule.Edit = "no"
					rule.Delete = "no"
					rule.Create = false
				}

				if fieldsNode := findFirstChild(t, "Fields"); fieldsNode != nil {
					facc := strings.TrimSpace(firstAttr(fieldsNode, "access"))
					switch {
					case strings.EqualFold(facc, "NoAccess"):
						rule.FieldsDefault = schema.FieldNoAccess
					case strings.EqualFold(facc, "ReadOnly"):
						rule.FieldsDefault = schema.FieldViewOnly
					case strings.EqualFold(facc, "Custom"):
						rule.FieldsDefault = "modifiable"
						for _, f := range findNodes(fieldsNode, "Field") {
							if strings.EqualFold(firstAttr(f, "type"), "New") {
								continue
							}
							var fID, fName string
							if fref := findFirstChild(f, "FieldReference"); fref != nil {
								fID = strings.TrimSpace(firstAttr(fref, "id", "ID"))
								fName = strings.TrimSpace(firstAttr(fref, "name", "Name"))
							}
							colID := ctx.resolveColumnID(sqlTable, fID, fName)
							if colID == "" || seenFields[colID] {
								continue
							}
							fa := strings.TrimSpace(firstAttr(f, "access"))
							switch {
							case strings.EqualFold(fa, "NoAccess"):
								seenFields[colID] = true
								ps.Fields = append(ps.Fields, schema.PrivilegeSetFieldRule{FieldID: colID, Access: schema.FieldNoAccess})
							case strings.EqualFold(fa, "ReadOnly"):
								seenFields[colID] = true
								ps.Fields = append(ps.Fields, schema.PrivilegeSetFieldRule{FieldID: colID, Access: schema.FieldViewOnly})
							}
						}
					}
				}
				ps.Tables = append(ps.Tables, rule)
			}
		}
	}

	if ps.RecordsDefault == "read_only" || ps.RecordsDefault == "none" {
		ps.LayoutRecordsDefault = "view_only"
	}

	// Layouts
	if layouts := findFirstChild(access, "Layouts"); layouts != nil {
		switch {
		case strings.EqualFold(firstAttr(layouts, "View"), "NoAccess"):
			ps.LayoutsDefault = "none"
			ps.LayoutRecordsDefault = "view_only"
		case strings.EqualFold(firstAttr(layouts, "Create"), "true") &&
			strings.EqualFold(firstAttr(layouts, "Edit"), "true") &&
			strings.EqualFold(firstAttr(layouts, "Delete"), "true"):
			if ps.Design {
				ps.LayoutsDefault = "modifiable"
			}
		case strings.EqualFold(firstAttr(layouts, "Custom"), "true"):
			seenLayouts := map[string]bool{}
			for _, l := range findNodes(layouts, "Layout") {
				if strings.EqualFold(firstAttr(l, "type"), "New") {
					continue
				}
				ref := findFirstChild(l, "LayoutReference")
				if ref == nil {
					continue
				}
				lid := ctx.resolveLayoutID(firstAttr(ref, "id", "ID"), firstAttr(ref, "name", "Name"))
				if lid == "" || seenLayouts[lid] {
					continue
				}
				la := strings.TrimSpace(firstAttr(l, "access"))
				lr := strings.TrimSpace(firstAttr(l, "records"))
				rule := schema.PrivilegeSetLayoutRule{LayoutID: lid, Layout: "view_only", Records: ps.LayoutRecordsDefault}
				switch {
				case strings.EqualFold(la, "NoAccess"), strings.EqualFold(lr, "NoAccess"):
					rule.Layout = "no_access"
					rule.Records = "view_only"
				case strings.EqualFold(lr, "ReadOnly"):
					rule.Layout = "view_only"
					rule.Records = "view_only"
				case strings.EqualFold(la, "ReadWrite"), strings.EqualFold(la, "Modifiable"):
					if ps.Design {
						rule.Layout = "modifiable"
					}
					if strings.EqualFold(lr, "ReadWrite") || strings.EqualFold(lr, "Modifiable") {
						rule.Records = "modifiable"
					}
				case strings.EqualFold(lr, "ReadWrite") || strings.EqualFold(lr, "Modifiable"):
					rule.Records = "modifiable"
				}
				if rule.Layout != ps.LayoutsDefault || rule.Records != ps.LayoutRecordsDefault {
					seenLayouts[lid] = true
					ps.Layouts = append(ps.Layouts, rule)
				}
			}
		}
	}

	// Value lists
	if vls := findFirstChild(access, "ValueLists"); vls != nil {
		switch {
		case strings.EqualFold(firstAttr(vls, "View"), "NoAccess"):
			ps.ValueListsDefault = "none"
		case strings.EqualFold(firstAttr(vls, "Create"), "true") &&
			strings.EqualFold(firstAttr(vls, "Edit"), "true") &&
			strings.EqualFold(firstAttr(vls, "Delete"), "true"):
			if ps.Design {
				ps.ValueListsDefault = "modifiable"
			}
		case strings.EqualFold(firstAttr(vls, "Custom"), "true"):
			seenVLs := map[string]bool{}
			for _, v := range findNodes(vls, "ValueList") {
				if strings.EqualFold(firstAttr(v, "type"), "New") {
					continue
				}
				ref := findFirstChild(v, "ValueListReference")
				if ref == nil {
					continue
				}
				vlID := ctx.resolveValueListID(firstAttr(ref, "id", "ID"), firstAttr(ref, "name", "Name"))
				if vlID == "" || seenVLs[vlID] {
					continue
				}
				va := strings.TrimSpace(firstAttr(v, "access"))
				acc := "view_only"
				switch {
				case strings.EqualFold(va, "NoAccess"):
					acc = "no_access"
				case strings.EqualFold(va, "ReadWrite"), strings.EqualFold(va, "Modifiable"):
					if ps.Design {
						acc = "modifiable"
					}
				}
				if acc != ps.ValueListsDefault {
					seenVLs[vlID] = true
					ps.ValueLists = append(ps.ValueLists, schema.PrivilegeSetValueListRule{ValueListID: vlID, Access: acc})
				}
			}
		}
	}

	// Scripts
	if scriptsNode := findFirstChild(access, "Scripts"); scriptsNode != nil {
		switch {
		case strings.EqualFold(firstAttr(scriptsNode, "Execute"), "NoAccess"),
			strings.EqualFold(firstAttr(scriptsNode, "View"), "NoAccess"):
			ps.ScriptsDefault = "none"
		case strings.EqualFold(firstAttr(scriptsNode, "Create"), "true") &&
			strings.EqualFold(firstAttr(scriptsNode, "Edit"), "true") &&
			strings.EqualFold(firstAttr(scriptsNode, "Delete"), "true"):
			if ps.Design {
				ps.ScriptsDefault = "modifiable"
			}
		case strings.EqualFold(firstAttr(scriptsNode, "Custom"), "true"):
			seenScripts := map[string]bool{}
			for _, sc := range findNodes(scriptsNode, "Script") {
				if strings.EqualFold(firstAttr(sc, "type"), "New") {
					continue
				}
				ref := findFirstChild(sc, "ScriptReference")
				if ref == nil {
					continue
				}
				sName := strings.TrimSpace(firstAttr(ref, "name", "Name"))
				sID := ctx.resolveScriptID(firstAttr(ref, "id", "ID"), sName)
				if sID == "" || seenScripts[sID] {
					continue
				}
				sa := strings.TrimSpace(firstAttr(sc, "access"))
				acc := "executable"
				switch {
				case strings.EqualFold(sa, "NoAccess"):
					acc = "no_access"
				case strings.EqualFold(sa, "Modifiable"), strings.EqualFold(sa, "ReadWrite"):
					if ps.Design {
						acc = "modifiable"
					}
				}
				if strings.EqualFold(firstAttr(sc, "fullAccess"), "true") {
					scriptFullNotes = append(scriptFullNotes, sName)
				}
				if acc != ps.ScriptsDefault {
					seenScripts[sID] = true
					ps.Scripts = append(ps.Scripts, schema.PrivilegeSetScriptRule{ScriptID: sID, Access: acc})
				}
			}
		}
	}

	if ps.Builtin == "read_only_access" {
		ps.RecordsDefault = "read_only"
		ps.LayoutRecordsDefault = "view_only"
	}

	return ps, limitedNotes, scriptFullNotes, extraItems
}

func (ctx privilegeMigrationContext) resolveTableID(id, name string) string {
	if id != "" {
		if t := ctx.tableIDBySourceID[id]; t != "" {
			return t
		}
	}
	if name != "" {
		return ctx.tableIDByName[strings.ToLower(strings.TrimSpace(name))]
	}
	return ""
}

func (ctx privilegeMigrationContext) resolveSQLTable(id, name string) string {
	if id != "" {
		if t := ctx.tableSQLBySourceID[id]; t != "" {
			return t
		}
	}
	if name != "" {
		return ctx.canonicalTableName[strings.ToLower(strings.TrimSpace(name))]
	}
	return ""
}

func (ctx privilegeMigrationContext) resolveColumnID(sqlTable, fieldID, fieldName string) string {
	if sqlTable == "" {
		return ""
	}
	if fieldID != "" {
		if cid := ctx.colIDByTableCol[sqlTable+".#"+fieldID]; cid != "" {
			return cid
		}
	}
	if fieldName == "" {
		return ""
	}
	if fnm := ctx.fieldNamesByTable[sqlTable]; fnm != nil {
		if colName, ok := fnm.resolve(fieldName); ok {
			if cid := ctx.colIDByTableCol[sqlTable+"."+colName]; cid != "" {
				return cid
			}
		}
	}
	return ctx.colIDByTableCol[sqlTable+"."+sanitizeIdentifier(fieldName)]
}

func (ctx privilegeMigrationContext) resolveLayoutID(id, name string) string {
	if id != "" {
		if lid := ctx.layoutIDBySource[strings.TrimSpace(id)]; lid != "" {
			return lid
		}
	}
	if name != "" {
		return ctx.layoutIDByName[strings.ToLower(strings.TrimSpace(name))]
	}
	return ""
}

func (ctx privilegeMigrationContext) resolveValueListID(id, name string) string {
	if id != "" {
		if vid := ctx.valueListIDBySource[strings.TrimSpace(id)]; vid != "" {
			return vid
		}
	}
	if name != "" {
		return ctx.valueListIDByName[strings.ToLower(strings.TrimSpace(name))]
	}
	return ""
}

func (ctx privilegeMigrationContext) resolveScriptID(id, name string) string {
	if ctx.scripts == nil {
		return ""
	}
	if id != "" {
		if sid := ctx.scripts.bySourceID[strings.TrimSpace(id)]; sid != "" {
			return sid
		}
	}
	if name != "" {
		if list := ctx.scripts.byName[strings.ToLower(strings.TrimSpace(name))]; len(list) == 1 {
			return list[0]
		}
	}
	return ""
}

func boolYesNo(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}
