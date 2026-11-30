package migration

import (
	"fmt"
	"strings"
	"testing"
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
// read-only: neither is enforced yet (#233), so the migration says so for
// the accounts that use them, and for no other.
func TestDataAPIReferenceReportsRecordPrivileges(t *testing.T) {
	got := convertDataAPIReference(t)
	items := map[string]ReportItem{}
	for _, it := range got.Report.ManualActionRequired {
		if it.Domain == "privilege" && strings.Contains(it.Detail, "record or field privileges") {
			items[it.SourceName] = it
		}
	}
	if len(items) != 2 {
		t.Fatalf("record privilege items for %d set(s), want 2: %v", len(items), items)
	}
	rw, ro := items["DataAPI_ReadWrite"], items["DataAPI_ReadOnly"]
	if rw.TargetName != "api_rw" || !strings.Contains(rw.Detail, "Customers::SecretNote (no access)") {
		t.Errorf("DataAPI_ReadWrite item = %+v, want account api_rw and Customers::SecretNote", rw)
	}
	if strings.Contains(rw.Detail, "::Name") || strings.Contains(rw.Detail, "records of") {
		t.Errorf("DataAPI_ReadWrite item names what the set grants: %s", rw.Detail)
	}
	if ro.TargetName != "api_ro" || !strings.Contains(ro.Detail, "the records of every table (read-only)") {
		t.Errorf("DataAPI_ReadOnly item = %+v, want account api_ro, read-only", ro)
	}
}

// A file whose privilege sets are not listed does not show what they
// withhold, which the report says for the sets of the accounts that are
// not owners; and a set that withholds a field is reported with each
// account using it, past the first ten restrictions counted.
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
		if it.Domain == "privilege" && strings.Contains(it.Detail, "does not show the record and field privileges") {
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
