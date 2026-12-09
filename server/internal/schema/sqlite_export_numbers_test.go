package schema

import (
	"testing"

	"github.com/file4base/file4base-app/server/internal/dbal"
	"github.com/file4base/file4base-app/server/internal/sourcetext"
)

// An export gives the exact number SQLite rounded, and keeps a display text
// that is not that number as the record's text.
func TestExportExactSQLiteNumbers(t *testing.T) {
	columns := []ColumnMetadata{{Name: "big", FieldType: dbal.FieldTypeNumber}, {Name: "shown", FieldType: dbal.FieldTypeNumber}}
	row := map[string]interface{}{
		"big":   []byte("1234567890123456800000"),
		"shown": 1.2,
		sourcetext.Key: map[string]string{
			"big":   "1234567890123456789000",
			"shown": " 1.20000000001 ",
		},
	}
	exportExactSQLiteNumbers(row, columns)
	if row["big"] != "1234567890123456789000" {
		t.Fatalf("big = %#v, want the exact number", row["big"])
	}
	if row["shown"] != 1.2 {
		t.Fatalf("shown = %#v, want the stored number", row["shown"])
	}
	texts, _ := row[sourcetext.Key].(map[string]string)
	if _, kept := texts["big"]; kept || texts["shown"] != " 1.20000000001 " {
		t.Fatalf("texts = %#v, want only the display text", texts)
	}
}
