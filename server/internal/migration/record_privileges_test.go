package migration

import (
	"fmt"
	"strings"
	"testing"

	"github.com/file4base/file4base-app/server/internal/schema"
)

// What a privilege set's record privileges withhold is read table by table
// and field by field; full access, and the entries for tables and fields
// created later, are not restrictions.
func TestPrivilegeRecordRestrictions(t *testing.T) {
	root, err := parseXMLTree([]byte(`<FMSaveAsXML><Structure><AddAction><PrivilegeSetsCatalog><ObjectList>
		<PrivilegeSet id="4" name="Reception"><access><Records Custom="True"><Custom><ObjectList>
			<Table type="existing"><BaseTableReference id="1" name="Staff"></BaseTableReference>
				<View access="ReadWrite"></View><Edit access="ReadWrite"></Edit><Create access="ReadWrite"></Create><Delete access="NoAccess"></Delete>
				<Fields access="Custom">
					<Field type="existing" access="ReadWrite"><FieldReference id="1" name="Name"><BaseTableReference id="1" name="Staff"></BaseTableReference></FieldReference></Field>
					<Field type="existing" access="NoAccess"><FieldReference id="2" name="Salary"><BaseTableReference id="1" name="Staff"></BaseTableReference></FieldReference></Field>
					<Field type="existing" access="ReadOnly"><FieldReference id="3" name="Hired"><BaseTableReference id="1" name="Staff"></BaseTableReference></FieldReference></Field>
					<Field type="New" access="NoAccess"></Field>
				</Fields></Table>
			<Table type="existing"><BaseTableReference id="2" name="Visits"></BaseTableReference>
				<View access="Limited"><Calculation><Text><![CDATA[Owner = Get ( AccountName )]]></Text></Calculation></View>
				<Edit access="ReadWrite"></Edit><Create access="ReadWrite"></Create><Delete access="ReadWrite"></Delete>
				<Fields access="ReadOnly"></Fields></Table>
			<Table type="existing"><BaseTableReference id="3" name="Notes"></BaseTableReference>
				<View access="ReadWrite"></View><Edit access="ReadWrite"></Edit><Create access="ReadWrite"></Create><Delete access="ReadWrite"></Delete>
				<Fields access="ReadWrite"></Fields></Table>
			<Table type="New"><View access="NoAccess"></View><Edit access="NoAccess"></Edit><Create access="NoAccess"></Create><Delete access="NoAccess"></Delete><Fields access="NoAccess"></Fields></Table>
		</ObjectList></Custom></Records></access></PrivilegeSet>
		<PrivilegeSet id="3" name="[Read-Only Access]"><access><Records View="ReadOnly"></Records></access></PrivilegeSet>
		<PrivilegeSet id="5" name="Clerks"><access><Records Create="False" Edit="True" Delete="False"></Records></access></PrivilegeSet>
		<PrivilegeSet id="2" name="[Data Entry Only]"><access><Records Create="True" Edit="True" Delete="True"></Records></access></PrivilegeSet>
		<PrivilegeSet id="6" name="Open"><access><Records Custom="True"><Custom><ObjectList>
			<Table type="existing"><BaseTableReference id="3" name="Notes"></BaseTableReference>
				<View access="ReadWrite"></View><Edit access="ReadWrite"></Edit><Create access="ReadWrite"></Create><Delete access="ReadWrite"></Delete>
				<Fields access="ReadWrite"></Fields></Table>
		</ObjectList></Custom></Records></access></PrivilegeSet>
	</ObjectList></PrivilegeSetsCatalog></AddAction></Structure></FMSaveAsXML>`))
	if err != nil {
		t.Fatal(err)
	}
	got, listed := privilegeRecordRestrictions(root)
	if !listed {
		t.Fatal("listed = false for a file that defines privilege sets")
	}
	want := map[string][]string{
		"reception": {
			"records of Staff (delete no access)",
			"Staff::Salary (no access)",
			"Staff::Hired (read-only)",
			"records of Visits (view limited by a calculation)",
			"every field of Visits (read-only)",
		},
		"[read-only access]": {"the records of every table (read-only)"},
		"clerks":             {"the records of every table (create no access, delete no access)"},
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("restrictions\n got %v\nwant %v", got, want)
	}

	empty, err := parseXMLTree([]byte(`<FMSaveAsXML><Structure><AddAction></AddAction></Structure></FMSaveAsXML>`))
	if err != nil {
		t.Fatal(err)
	}
	if _, listed := privilegeRecordRestrictions(empty); listed {
		t.Error("listed = true for a file that defines no privilege set")
	}
}

// The reference file of the Data API conformance suite hides
// Customers::SecretNote from DataAPI_ReadWrite and makes DataAPI_ReadOnly
// read-only, which now migrate directly as BundlePrivilegeSet rules (#213).
func TestDataAPIReferenceReportsRecordPrivileges(t *testing.T) {
	got := convertDataAPIReference(t)
	byName := map[string]schema.BundlePrivilegeSet{}
	for _, ps := range got.Bundle.PrivilegeSets {
		byName[ps.Name] = ps
	}
	rw, ok := byName["DataAPI_ReadWrite"]
	if !ok || !rw.FMRest || len(rw.Fields) != 1 || rw.Fields[0].Access != schema.FieldNoAccess {
		t.Fatalf("DataAPI_ReadWrite = %+v (ok=%v), want fmrest and 1 no_access field rule", rw, ok)
	}
	ro, ok := byName["DataAPI_ReadOnly"]
	if !ok || !ro.FMRest || ro.RecordsDefault != "read_only" {
		t.Fatalf("DataAPI_ReadOnly = %+v (ok=%v), want fmrest and records_default=read_only", ro, ok)
	}
	noapi, ok := byName["NoAPI_DataEntry"]
	if !ok || noapi.FMRest || noapi.RecordsDefault != "read_write" {
		t.Fatalf("NoAPI_DataEntry = %+v (ok=%v), want fmrest=false and records_default=read_write", noapi, ok)
	}
}

// A file whose privilege sets are not listed creates fail-safe none sets and
// reports them for review; and a set with limited record calculations emits a
// manual action item naming the affected operations.
func TestRecordPrivilegeItems(t *testing.T) {
	doc := `<FMSaveAsXML><Structure><AddAction><AccountsCatalog><ObjectList>
  <Account id="1"><Authentication><AccountName>ann</AccountName></Authentication><PrivilegeSetReference id="1" name="[Full Access]"/></Account>
  <Account id="2"><Authentication><AccountName>bob</AccountName></Authentication><PrivilegeSetReference id="4" name="Reception"/></Account>
 </ObjectList></AccountsCatalog></AddAction></Structure></FMSaveAsXML>`
	got, err := AnalyzeAndConvert(MigrationRequest{DesignXML: doc})
	if err != nil {
		t.Fatal(err)
	}
	var unknown []ReportItem
	for _, it := range got.Report.ManualActionRequired {
		if it.Domain == "privilege" && strings.Contains(it.Detail, "does not define the privileges") {
			unknown = append(unknown, it)
		}
	}
	if len(unknown) != 1 || unknown[0].SourceName != "Reception" {
		t.Errorf("unknown record privileges = %+v, want one item for Reception only", unknown)
	}

	var many []string
	for i := 1; i <= 12; i++ {
		many = append(many, fmt.Sprintf("Staff::F%d (no access)", i))
	}
	items := recordPrivilegeItems(got.Bundle.Users, map[string]string{got.Bundle.Users[1].ID: "Reception"},
		map[string][]string{"reception": many})
	if len(items) != 1 || items[0].TargetName != "bob" ||
		!strings.Contains(items[0].Detail, "Staff::F10 (no access) and 2 more") || strings.Contains(items[0].Detail, "F11") {
		t.Errorf("items = %+v, want one for bob naming ten restrictions and counting two more", items)
	}
}
