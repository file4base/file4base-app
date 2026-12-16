package migration

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/file4base/file4base-app/server/internal/schema"
)

func TestAnalyzeAndConvert_FileBackedDataPathsAndTruncationRejection(t *testing.T) {
	design := `<FMPReport><File name="Synthetic.fmp12"><BaseTableCatalog>` +
		`<BaseTable name="Visits"><FieldCatalog><Field name="Code" dataType="Text"/></FieldCatalog></BaseTable>` +
		`</BaseTableCatalog></File></FMPReport>`
	xmlDoc := `<FMPXMLRESULT xmlns="http://www.filemaker.com/fmpxmlresult"><METADATA>` +
		`<FIELD NAME="Code" TYPE="TEXT"/></METADATA><RESULTSET FOUND="2">` +
		`<ROW MODID="5" RECORDID="101"><COL><DATA>V-101</DATA></COL></ROW>` +
		`<ROW MODID="9" RECORDID="102"><COL><DATA>V-102</DATA></COL></ROW>` +
		`</RESULTSET></FMPXMLRESULT>`

	path := filepath.Join(t.TempDir(), "visits.xml")
	if err := os.WriteFile(path, []byte(xmlDoc), 0o600); err != nil {
		t.Fatal(err)
	}

	req := MigrationRequest{DesignXML: design}
	req.SetDataFilePaths(map[string]string{"Visits": path})
	res, err := AnalyzeAndConvert(req)
	if err != nil {
		t.Fatalf("AnalyzeAndConvert: %v", err)
	}
	if res.Report.Counts.RecordsReady != 2 || res.Report.Counts.RejectedCount != 0 {
		t.Fatalf("unexpected counts: %+v", res.Report.Counts)
	}
	rows := res.TableRows["visits"]
	if len(rows) != 2 {
		t.Fatalf("expected 2 rows, got %d", len(rows))
	}
	id0, ok0 := rows[0][schema.RecordIdentityKey].(map[string]interface{})
	if !ok0 || id0["record_id"] != int64(101) || id0["mod_id"] != int64(5) {
		t.Fatalf("row 0 identity = %v, want record_id=101 mod_id=5", rows[0][schema.RecordIdentityKey])
	}

	// Lower MigrationXMLLimits.MaxRows temporarily to verify truncation is
	// explicitly rejected rather than silently importing partial rows (#282).
	orig := MigrationXMLLimits
	MigrationXMLLimits.MaxRows = 1
	t.Cleanup(func() { MigrationXMLLimits = orig })

	truncatedRes, err := AnalyzeAndConvert(req)
	if err != nil {
		t.Fatalf("AnalyzeAndConvert (truncated): %v", err)
	}
	if truncatedRes.Report.Counts.RecordsReady != 0 || truncatedRes.Report.Counts.RejectedCount == 0 {
		t.Fatalf("expected truncation rejection, got counts=%+v rejected=%+v",
			truncatedRes.Report.Counts, truncatedRes.Report.Rejected)
	}
	if !strings.Contains(truncatedRes.Report.Rejected[0].Detail, "exceeds the migration row limit") {
		t.Fatalf("unexpected rejection detail: %q", truncatedRes.Report.Rejected[0].Detail)
	}
}

func TestAnalyzeAndConvert_PreflightRecordIdentityWarnings(t *testing.T) {
	design := `<FMPReport><File name="Synthetic.fmp12"><BaseTableCatalog>` +
		`<BaseTable id="129" name="Visits"><FieldCatalog><Field id="1" name="Code" dataType="Text"/></FieldCatalog></BaseTable>` +
		`</BaseTableCatalog></File></FMPReport>`

	t.Run("native normal IDs warn about modId 0", func(t *testing.T) {
		payload := appendHBAM7TableCatalog(nil, 129, "Visits", []testHBAM7FieldSpec{
			{id: 1, name: "Code", fieldClass: hbamFieldClassNormal, dataType: hbamDataTypeText},
		})
		payload = appendHBAM7SingleRow(payload, 129, 7, map[byte]string{1: "V-7"})
		res, err := AnalyzeAndConvertNative(MigrationRequest{DesignXML: design}, buildSyntheticHBAM7(payload))
		if err != nil {
			t.Fatal(err)
		}
		if res.Report.Counts.RecordsRenumbered != 0 {
			t.Fatalf("RecordsRenumbered = %d, want 0", res.Report.Counts.RecordsRenumbered)
		}
		if len(res.Report.RecordIdentityWarnings) != 1 {
			t.Fatalf("expected 1 identity warning, got %+v", res.Report.RecordIdentityWarnings)
		}
		w := res.Report.RecordIdentityWarnings[0]
		if w.Table != "visits" || w.Source != "native" || w.TotalRecords != 1 || w.RenumberedRecords != 0 || w.ModIDsPreserved {
			t.Fatalf("unexpected warning: %+v", w)
		}
	})

	t.Run("native unsupported 4-byte token reports renumbered count and warning", func(t *testing.T) {
		payload := appendHBAM7TableCatalog(nil, 129, "Visits", []testHBAM7FieldSpec{
			{id: 1, name: "Code", fieldClass: hbamFieldClassNormal, dataType: hbamDataTypeText},
		})
		// Record token 0xe0 0x00 0x00 0x00 is outside supported 1-3 byte range.
		payload = append(payload, 0x28, 0x80, 1, 0x20, 5, 0x38, 0xe0, 0x00, 0x00, 0x00, 0x06, 1, 3)
		payload = append(payload, nativeEncoded([]byte("V-X"))...)
		payload = append(payload, 0x40, 0x40, 0x40)

		res, err := AnalyzeAndConvertNative(MigrationRequest{DesignXML: design}, buildSyntheticHBAM7(payload))
		if err != nil {
			t.Fatal(err)
		}
		if res.Report.Counts.RecordsRenumbered != 1 {
			t.Fatalf("RecordsRenumbered = %d, want 1", res.Report.Counts.RecordsRenumbered)
		}
		if len(res.Report.RecordIdentityWarnings) != 1 {
			t.Fatalf("expected 1 identity warning, got %+v", res.Report.RecordIdentityWarnings)
		}
		w := res.Report.RecordIdentityWarnings[0]
		if w.Table != "visits" || w.Source != "native" || w.TotalRecords != 1 || w.RenumberedRecords != 1 || w.ModIDsPreserved {
			t.Fatalf("unexpected warning: %+v", w)
		}
		if !strings.Contains(w.Detail, "data:<Table>") {
			t.Fatalf("expected FMPXMLRESULT recommendation in detail, got %q", w.Detail)
		}
	})
}
