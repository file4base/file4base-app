package designreport

import (
	"fmt"
	"sort"
	"strings"
)

// Action identifies how a design element changes between current and desired reports.
type Action string

const (
	ActionCreate Action = "create"
	ActionUpdate Action = "update"
	ActionDelete Action = "delete"
)

// Change describes one planned schema/design mutation.
type Change struct {
	Kind        string `json:"kind"`
	Action      Action `json:"action"`
	Target      string `json:"target"`
	Detail      string `json:"detail,omitempty"`
	Destructive bool   `json:"destructive,omitempty"`
}

// PlanSummary totals changes in a Plan.
type PlanSummary struct {
	Creates     int `json:"creates"`
	Updates     int `json:"updates"`
	Deletes     int `json:"deletes"`
	Destructive int `json:"destructive"`
}

// Plan lists the ordered changes needed to converge a solution from its current
// design to a desired design report.
type Plan struct {
	Changes []Change    `json:"changes"`
	Summary PlanSummary `json:"summary"`
}

// Diff computes a deterministic, ordered design change plan from current to desired.
func Diff(current, desired *Report) Plan {
	var cur, des Report
	if current != nil {
		cur = *current
	}
	if desired != nil {
		des = *desired
	}

	var changes []Change
	add := func(c Change) {
		changes = append(changes, c)
	}

	// 1. Tables and fields
	curTables := map[string]Table{}
	for _, t := range cur.Tables {
		curTables[strings.ToLower(t.Name)] = t
	}
	desTables := map[string]Table{}
	for _, t := range des.Tables {
		desTables[strings.ToLower(t.Name)] = t
	}

	for k, dt := range desTables {
		ct, exists := curTables[k]
		if !exists {
			add(Change{Kind: "table", Action: ActionCreate, Target: dt.Name, Detail: dt.DisplayName})
			for _, df := range dt.Fields {
				if df.PrimaryKey || strings.EqualFold(df.Name, "id") {
					continue
				}
				add(Change{Kind: "field", Action: ActionCreate, Target: dt.Name + "." + df.Name, Detail: df.Type})
			}
			continue
		}
		curFields := map[string]Field{}
		for _, f := range ct.Fields {
			curFields[strings.ToLower(f.Name)] = f
		}
		desFields := map[string]Field{}
		for _, f := range dt.Fields {
			desFields[strings.ToLower(f.Name)] = f
		}
		for fk, df := range desFields {
			if df.PrimaryKey || strings.EqualFold(df.Name, "id") {
				continue
			}
			cf, fExists := curFields[fk]
			if !fExists {
				add(Change{Kind: "field", Action: ActionCreate, Target: dt.Name + "." + df.Name, Detail: df.Type})
				continue
			}
			if fieldChanged(cf, df) {
				add(Change{Kind: "field", Action: ActionUpdate, Target: dt.Name + "." + df.Name, Detail: "metadata/options"})
			}
		}
		for fk, cf := range curFields {
			if cf.PrimaryKey || strings.EqualFold(cf.Name, "id") {
				continue
			}
			if _, keep := desFields[fk]; !keep {
				add(Change{Kind: "field", Action: ActionDelete, Target: ct.Name + "." + cf.Name, Destructive: true})
			}
		}
	}
	for k, ct := range curTables {
		if _, keep := desTables[k]; !keep {
			add(Change{Kind: "table", Action: ActionDelete, Target: ct.Name, Destructive: true})
		}
	}

	// 2. Table occurrences
	curOccs := map[string]Occurrence{}
	for _, o := range cur.Occurrences {
		curOccs[strings.ToLower(o.Name)] = o
	}
	desOccs := map[string]Occurrence{}
	for _, o := range des.Occurrences {
		desOccs[strings.ToLower(o.Name)] = o
	}
	for k, do := range desOccs {
		co, exists := curOccs[k]
		if !exists {
			add(Change{Kind: "occurrence", Action: ActionCreate, Target: do.Name, Detail: do.BaseTable})
		} else if !strings.EqualFold(co.BaseTable, do.BaseTable) {
			add(Change{Kind: "occurrence", Action: ActionUpdate, Target: do.Name, Detail: do.BaseTable})
		}
	}
	for k, co := range curOccs {
		if _, keep := desOccs[k]; !keep {
			add(Change{Kind: "occurrence", Action: ActionDelete, Target: co.Name, Destructive: true})
		}
	}

	// 3. Relationships
	curRels := map[string]Relationship{}
	for _, r := range cur.Relationships {
		curRels[relKey(r)] = r
	}
	desRels := map[string]Relationship{}
	for _, r := range des.Relationships {
		desRels[relKey(r)] = r
	}
	for k, dr := range desRels {
		cr, exists := curRels[k]
		if !exists {
			add(Change{Kind: "relationship", Action: ActionCreate, Target: relTarget(dr)})
		} else if relChanged(cr, dr) {
			add(Change{Kind: "relationship", Action: ActionUpdate, Target: relTarget(dr)})
		}
	}
	for k, cr := range curRels {
		if _, keep := desRels[k]; !keep {
			add(Change{Kind: "relationship", Action: ActionDelete, Target: relTarget(cr), Destructive: true})
		}
	}

	// 4. Value lists
	curVLs := map[string]ValueList{}
	for _, v := range cur.ValueLists {
		curVLs[strings.ToLower(v.Name)] = v
	}
	desVLs := map[string]ValueList{}
	for _, v := range des.ValueLists {
		desVLs[strings.ToLower(v.Name)] = v
	}
	for k, dv := range desVLs {
		cv, exists := curVLs[k]
		if !exists {
			add(Change{Kind: "value_list", Action: ActionCreate, Target: dv.Name})
		} else if valueListChanged(cv, dv) {
			add(Change{Kind: "value_list", Action: ActionUpdate, Target: dv.Name})
		}
	}
	for k, cv := range curVLs {
		if _, keep := desVLs[k]; !keep {
			add(Change{Kind: "value_list", Action: ActionDelete, Target: cv.Name, Destructive: true})
		}
	}

	// 5. Layouts
	curLayouts := map[string]Layout{}
	for _, l := range cur.Layouts {
		curLayouts[strings.ToLower(l.Name)] = l
	}
	desLayouts := map[string]Layout{}
	for _, l := range des.Layouts {
		desLayouts[strings.ToLower(l.Name)] = l
	}
	for k, dl := range desLayouts {
		cl, exists := curLayouts[k]
		if !exists {
			add(Change{Kind: "layout", Action: ActionCreate, Target: dl.Name, Detail: dl.Occurrence})
		} else if layoutChanged(cl, dl) {
			add(Change{Kind: "layout", Action: ActionUpdate, Target: dl.Name})
		}
	}
	for k, cl := range curLayouts {
		if _, keep := desLayouts[k]; !keep {
			add(Change{Kind: "layout", Action: ActionDelete, Target: cl.Name, Destructive: true})
		}
	}

	// 6. Scripts
	curScripts := map[string]Script{}
	for _, s := range cur.Scripts {
		curScripts[strings.ToLower(s.Name)] = s
	}
	desScripts := map[string]Script{}
	for _, s := range des.Scripts {
		desScripts[strings.ToLower(s.Name)] = s
	}
	for k, ds := range desScripts {
		cs, exists := curScripts[k]
		if !exists {
			add(Change{Kind: "script", Action: ActionCreate, Target: ds.Name, Detail: fmt.Sprintf("%d step(s)", len(ds.Steps))})
		} else if scriptChanged(cs, ds) {
			add(Change{Kind: "script", Action: ActionUpdate, Target: ds.Name, Detail: fmt.Sprintf("%d step(s)", len(ds.Steps))})
		}
	}
	for k, cs := range curScripts {
		if _, keep := desScripts[k]; !keep {
			add(Change{Kind: "script", Action: ActionDelete, Target: cs.Name, Destructive: true})
		}
	}

	sort.Slice(changes, func(i, j int) bool {
		if changes[i].Kind != changes[j].Kind {
			return kindOrder(changes[i].Kind) < kindOrder(changes[j].Kind)
		}
		if changes[i].Action != changes[j].Action {
			return changes[i].Action < changes[j].Action
		}
		return changes[i].Target < changes[j].Target
	})

	var summary PlanSummary
	for _, c := range changes {
		switch c.Action {
		case ActionCreate:
			summary.Creates++
		case ActionUpdate:
			summary.Updates++
		case ActionDelete:
			summary.Deletes++
		}
		if c.Destructive {
			summary.Destructive++
		}
	}
	return Plan{Changes: changes, Summary: summary}
}

func kindOrder(k string) int {
	switch k {
	case "table":
		return 1
	case "field":
		return 2
	case "occurrence":
		return 3
	case "relationship":
		return 4
	case "value_list":
		return 5
	case "layout":
		return 6
	case "script":
		return 7
	default:
		return 99
	}
}

func jsonText(j JSONValue, fallback string) string {
	if j.Value != nil {
		return j.Text()
	}
	return strings.TrimSpace(fallback)
}

func fieldChanged(a, b Field) bool {
	return a.DisplayName != b.DisplayName ||
		jsonText(a.OptionsJSON, a.Options) != jsonText(b.OptionsJSON, b.Options) ||
		jsonText(a.CalculationJSON, a.Calculation) != jsonText(b.CalculationJSON, b.Calculation) ||
		jsonText(a.ValidationJSON, a.Validation) != jsonText(b.ValidationJSON, b.Validation)
}

func relKey(r Relationship) string {
	if strings.TrimSpace(r.Name) != "" {
		return "name:" + strings.ToLower(strings.TrimSpace(r.Name))
	}
	return strings.ToLower(fmt.Sprintf("%s.%s=%s.%s", r.Left, r.LeftField, r.Right, r.RightField))
}

func relTarget(r Relationship) string {
	if strings.TrimSpace(r.Name) != "" {
		return r.Name
	}
	return fmt.Sprintf("%s::%s->%s::%s", r.Left, r.LeftField, r.Right, r.RightField)
}

func relChanged(a, b Relationship) bool {
	return !strings.EqualFold(a.Left, b.Left) ||
		!strings.EqualFold(a.LeftField, b.LeftField) ||
		!strings.EqualFold(a.Operator, b.Operator) ||
		!strings.EqualFold(a.Right, b.Right) ||
		!strings.EqualFold(a.RightField, b.RightField) ||
		a.AllowCreation != b.AllowCreation ||
		a.CascadeDelete != b.CascadeDelete ||
		a.SortRelated != b.SortRelated ||
		a.LeftAllowCreation != b.LeftAllowCreation ||
		a.LeftCascadeDelete != b.LeftCascadeDelete ||
		a.LeftSortRelated != b.LeftSortRelated ||
		len(a.Predicates) != len(b.Predicates)
}

func valueListChanged(a, b ValueList) bool {
	if !strings.EqualFold(a.Kind, b.Kind) ||
		!strings.EqualFold(a.Source, b.Source) ||
		!strings.EqualFold(a.Second, b.Second) ||
		a.ShowSecondOnly != b.ShowSecondOnly ||
		a.SortBy != b.SortBy ||
		!strings.EqualFold(a.RelatedFrom, b.RelatedFrom) {
		return true
	}
	if len(a.Values) != len(b.Values) {
		return true
	}
	for i := range a.Values {
		if a.Values[i] != b.Values[i] {
			return true
		}
	}
	return false
}

func layoutChanged(a, b Layout) bool {
	return !strings.EqualFold(a.Occurrence, b.Occurrence) ||
		jsonText(a.DefinitionJSON, a.Definition) != jsonText(b.DefinitionJSON, b.Definition)
}

func scriptChanged(a, b Script) bool {
	if !strings.EqualFold(a.ContextTable, b.ContextTable) || a.Active != b.Active || len(a.Steps) != len(b.Steps) {
		return true
	}
	for i := range a.Steps {
		as, bs := a.Steps[i], b.Steps[i]
		if as.Sequence != bs.Sequence ||
			!strings.EqualFold(as.Type, bs.Type) ||
			as.Enabled != bs.Enabled ||
			jsonText(as.ParametersJSON, as.Parameters) != jsonText(bs.ParametersJSON, bs.Parameters) {
			return true
		}
	}
	return false
}
