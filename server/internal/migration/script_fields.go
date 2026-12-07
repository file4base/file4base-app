package migration

import (
	"fmt"
	"strings"

	"github.com/file4base/file4base-app/server/internal/schema"
)

// #206 — a script step names the fields it reads and writes as the source
// wrote them. Two source fields sanitised alike (Unit Price, Unit_Price) are
// imported as two columns (unit_price, unit_price_2), so a step that names
// the second one by its source name would write the first. A button's steps
// are bound to the columns the import gave their fields (bindStepFields); a
// script's are bound the same way, and so are the names a Set Field By Name
// step gives as literal text and the formulas of its steps, which are read
// and rewritten as a table's calculations are (formula_refs.go).
//
// A file in which no two fields are sanitised alike keeps its formulas as
// the source wrote them: the names resolve as they always did. A step whose
// field or formula cannot be placed is switched off and reported, as a
// button's is. A field a step names by its FileMaker id alone, because the
// source gave it no name, is bound by that id to the column the import gave
// it (#206), whether or not two fields are sanitised alike.

// bindScriptSteps binds the steps of every imported script (see above).
func bindScriptSteps(bundle *schema.SolutionBundle, b formulaBinding) []ReportItem {
	var items []ReportItem
	for si := range bundle.Scripts {
		sc := &bundle.Scripts[si]
		for ji := range sc.Steps {
			st := &sc.Steps[ji]
			why := bindScriptStep(sc.ContextTable, st.Params, b)
			if why == "" {
				continue
			}
			st.Params["binding_problem"] = why
			if !st.IsEnabled {
				continue
			}
			st.IsEnabled = false
			items = append(items, ReportItem{
				Category:   CategoryManualActionRequired,
				Domain:     "script",
				SourceName: fmt.Sprintf("%s > %s (step %d)", sc.Name, st.StepType, st.SequenceIdx),
				TargetName: sc.Name,
				Detail: fmt.Sprintf("Step %q is switched off: %s. Correct the step in the script, "+
					"or in FileMaker and migrate again", st.StepType, why),
			})
		}
	}
	return items
}

// bindScriptStep binds one step's fields and formulas, the table of the
// script's context being contextTable. It answers why the step cannot be
// bound, "" when it can.
func bindScriptStep(contextTable string, params map[string]interface{}, b formulaBinding) string {
	if params == nil {
		return ""
	}
	var problems []string
	label, _ := params["field_label"].(string)
	switch {
	case label != "" && !strings.HasPrefix(label, "$"):
		if !bindScriptField(b, contextTable, params, label) {
			problems = append(problems, "a field it names is not among the imported fields")
		}
	case label == "":
		if id, _ := params["filemaker_field_id"].(string); id != "" && !bindScriptFieldByID(b, contextTable, params, id) {
			problems = append(problems, "a field it names by its FileMaker id is not among the imported fields")
		}
	}
	if text, _ := params["target_field"].(string); params["target_field_is_calculation"] == true && text != "" {
		if lit, ok := calcLiteral(text); ok {
			// A name written as text names a field: it takes the column
			// the import gave that field. One that is not a field of this
			// file is left as written, as the runtime resolves it then.
			if name, bound := resolveScriptName(b, contextTable, lit); bound {
				params["target_field"] = `"` + name + `"`
			}
		} else if rewritten, why := bindScriptFormula(b, contextTable, text); why != "" {
			problems = append(problems, why)
		} else {
			params["target_field"] = rewritten
		}
	}
	for _, key := range []string{"value", "condition", "url", "object_name"} {
		text, _ := params[key].(string)
		if text == "" || (key != "condition" && params[key+"_is_calculation"] != true) {
			continue
		}
		if rewritten, why := bindScriptFormula(b, contextTable, text); why != "" {
			problems = append(problems, why)
		} else {
			params[key] = rewritten
		}
	}
	return strings.Join(problems, "; ")
}

// bindScriptField binds a field the step names by label, read through the
// occurrence it names (field_table) or else the table of the script's context.
func bindScriptField(b formulaBinding, contextTable string, params map[string]interface{}, label string) bool {
	if occ, _ := params["field_table"].(string); occ != "" {
		return bindFieldIn(b, params, label, occ)
	}
	names := b.fields[contextTable]
	if names == nil {
		return true
	}
	column, ok := names.resolve(label)
	if !ok {
		return false
	}
	params["field"] = column
	return true
}

// bindScriptFieldByID binds a field the step names by its FileMaker id alone,
// read through the occurrence it names (field_table) or else the table of the
// script's context. A field of another file, or an occurrence the import does
// not know, is left as written. It answers false when the id is not among the
// imported fields of the table.
func bindScriptFieldByID(b formulaBinding, contextTable string, params map[string]interface{}, id string) bool {
	table := contextTable
	if occ, _ := params["field_table"].(string); occ != "" {
		o, found := b.occByName[strings.ToLower(occ)]
		if !found || o.external {
			return true
		}
		table = o.table
	}
	names := b.fields[table]
	if names == nil {
		return true
	}
	column, ok := names.resolveID(id)
	if !ok {
		return false
	}
	params["field"] = column
	return true
}

// resolveScriptName is the text naming the column a field named as text in a
// script step has: name, or Occurrence::name, read in the table of the
// context when it names no occurrence. It answers the text as written when
// the column is the name the source gives by default, which needs no change.
func resolveScriptName(b formulaBinding, contextTable, name string) (string, bool) {
	occ, field := "", name
	if i := strings.Index(name, "::"); i >= 0 {
		occ, field = name[:i], name[i+2:]
	}
	table := contextTable
	if occ != "" {
		o, found := b.occByName[strings.ToLower(occ)]
		if !found || o.external {
			return "", false
		}
		table = o.table
	}
	names := b.fields[table]
	if names == nil {
		return "", false
	}
	column, ok := names.resolve(field)
	if !ok {
		return "", false
	}
	if column == sanitizeIdentifier(field) {
		return name, true
	}
	if occ != "" {
		return occ + "::" + column, true
	}
	return column, true
}

// bindScriptFormula reads a formula of a script step as the source wrote it
// and answers it with the names the import gave, or why it cannot be. It
// leaves the formula as written where no two fields of the file are
// sanitised alike.
func bindScriptFormula(b formulaBinding, contextTable, text string) (string, string) {
	if !b.anySanitisedClash() {
		return text, ""
	}
	fb := b.bind(contextTable, text, "", "a script step")
	if fb.why != "" {
		return "", fb.why
	}
	return fb.rewritten, ""
}

// anySanitisedClash reports whether two source fields of one table are
// sanitised alike, so that the import gave one of them a suffixed column.
func (b formulaBinding) anySanitisedClash() bool {
	for _, names := range b.fields {
		seen := map[string]bool{}
		for _, source := range names.sources {
			key := sanitizeIdentifier(source)
			if seen[key] {
				return true
			}
			seen[key] = true
		}
	}
	return false
}
