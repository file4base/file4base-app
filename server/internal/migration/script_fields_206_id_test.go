package migration

import (
	"strings"
	"testing"
)

// A script step may name its field by the FileMaker id alone, the source
// having given the field no name a step could carry. The step reaches the
// column the import gave that field, Unit_Price's second column included, and
// a step whose id is not among the imported fields is switched off (#206).
func TestScriptStepsBindFieldsNamedByIdAlone(t *testing.T) {
	steps := `<Step enable="True" id="91" name="Replace Field Contents"><ParameterValues>
                  <Parameter type="FieldReference"><FieldReference id="7" name=""><TableOccurrenceReference id="1" name="Recipes"/></FieldReference></Parameter>
                </ParameterValues></Step>
        <Step enable="True" id="76" name="Set Field"><ParameterValues>
                  <Parameter type="FieldReference"><FieldReference id="6" name=""><TableOccurrenceReference id="1" name="Recipes"/></FieldReference></Parameter>
                  <Parameter type="Calculation"><Calculation><![CDATA[1]]></Calculation></Parameter>
                </ParameterValues></Step>
        <Step enable="True" id="91" name="Replace Field Contents"><ParameterValues>
                  <Parameter type="FieldReference"><FieldReference id="9" name=""><TableOccurrenceReference id="1" name="Recipes"/></FieldReference></Parameter>
                </ParameterValues></Step>`
	design := strings.Replace(layoutObjectsFixture, `<Field id="5" name="Archived" datatype="number" fieldtype="normal"/>`,
		`<Field id="5" name="Archived" datatype="number" fieldtype="normal"/>
        <Field id="6" name="Unit Price" datatype="number" fieldtype="normal"/>
        <Field id="7" name="Unit_Price" datatype="number" fieldtype="normal"/>`, 1)
	design = strings.Replace(design, "<LayoutCatalog>", `<ScriptCatalog><Script name="Prices"><StepList>`+steps+
		`</StepList></Script></ScriptCatalog>
    <LayoutCatalog>`, 1)
	got, err := AnalyzeAndConvert(MigrationRequest{DesignXML: design})
	if err != nil {
		t.Fatal(err)
	}
	var script []map[string]interface{}
	var enabled []bool
	for _, st := range got.Bundle.Scripts {
		if st.Name == "Prices" {
			for _, s := range st.Steps {
				script = append(script, s.Params)
				enabled = append(enabled, s.IsEnabled)
			}
		}
	}
	if len(script) != 3 {
		t.Fatalf("the script must keep its three steps, got %d", len(script))
	}
	if script[0]["field"] != "unit_price_2" || !enabled[0] {
		t.Fatalf("a step naming field 7 by id alone must write its column unit_price_2: %v (enabled %v)", script[0], enabled[0])
	}
	if script[1]["field"] != "unit_price" || !enabled[1] {
		t.Fatalf("a step naming field 6 by id alone must write its column unit_price: %v (enabled %v)", script[1], enabled[1])
	}
	if enabled[2] || script[2]["binding_problem"] == nil {
		t.Fatalf("a step naming an id that is not imported is switched off: %v (enabled %v)", script[2], enabled[2])
	}
}
