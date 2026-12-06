package migration

import (
	"strings"
	"testing"
)

// A script's steps write the fields they name, though two of them are
// sanitised alike: Unit Price and Unit_Price are imported as unit_price and
// unit_price_2, and each step must reach the column of the field its
// FileMaker step named (#206).
func TestScriptStepsKeepTheirFields(t *testing.T) {
	steps := `<Step enable="True" id="91" name="Replace Field Contents"><ParameterValues>
                  <Parameter type="FieldReference"><FieldReference id="7" name="Unit_Price"><TableOccurrenceReference id="1" name="Recipes"/></FieldReference></Parameter>
                </ParameterValues></Step>
        <Step enable="True" id="147" name="Set Field By Name"><ParameterValues>
                  <Parameter type="Calculation"><Calculation><![CDATA["Unit_Price"]]></Calculation></Parameter>
                  <Parameter type="Calculation"><Calculation><![CDATA[9]]></Calculation></Parameter>
                </ParameterValues></Step>
        <Step enable="True" id="76" name="Set Field"><ParameterValues>
                  <Parameter type="FieldReference"><FieldReference id="6" name="Unit Price"><TableOccurrenceReference id="1" name="Recipes"/></FieldReference></Parameter>
                  <Parameter type="Calculation"><Calculation><![CDATA[Unit_Price * 2]]></Calculation></Parameter>
                </ParameterValues></Step>
        <Step enable="True" id="91" name="Replace Field Contents"><ParameterValues>
                  <Parameter type="FieldReference"><FieldReference id="9" name="Nowhere"><TableOccurrenceReference id="1" name="Recipes"/></FieldReference></Parameter>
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
	if len(script) != 4 {
		t.Fatalf("the script must keep its four steps, got %d", len(script))
	}
	if script[0]["field"] != "unit_price_2" {
		t.Fatalf("Replace Field Contents must write the second field's column: %v", script[0])
	}
	if script[1]["target_field"] != `"unit_price_2"` {
		t.Fatalf("Set Field By Name must name the second field's column: %v", script[1])
	}
	if script[2]["field"] != "unit_price" || !strings.Contains(script[2]["value"].(string), "unit_price_2 * 2") {
		t.Fatalf("Set Field must write the first field and read the second in its formula: %v", script[2])
	}
	if enabled[3] || script[3]["binding_problem"] == nil {
		t.Fatalf("a step naming a field that was not imported is switched off: %v (enabled %v)", script[3], enabled[3])
	}
	if !enabled[0] || !enabled[1] || !enabled[2] {
		t.Fatalf("the steps that bind must stay on: %v", enabled)
	}
}
