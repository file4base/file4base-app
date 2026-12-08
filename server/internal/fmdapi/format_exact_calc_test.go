package fmdapi

import (
	"testing"

	"github.com/file4base/file4base-app/server/internal/dbal"
	"github.com/file4base/file4base-app/server/internal/schema"
	"github.com/file4base/file4base-app/server/internal/sourcetext"
)

// A Number calculation SQLite holds as a double, with its exact number kept
// beside it, is written as the one PostgreSQL holds exactly.
func TestFormatExactCalculationAsOnPostgres(t *testing.T) {
	formula := `{"expression":"x","result_type":"Number"}`
	var f schema.LayoutField
	f.Column = schema.ColumnMetadata{Name: "total", FieldType: dbal.FieldTypeCalculation, CalculationFormula: &formula}
	const exact = "1234567890123456789000"
	format := func(row map[string]interface{}) any {
		return formatFieldValue(nil, nil, "db", "1", f, 1, row, 0, nil, nil)
	}
	onPostgres := format(map[string]interface{}{"total": exact})
	onSQLite := format(map[string]interface{}{
		"total":        []byte("1234567890123456800000"),
		sourcetext.Key: map[string]string{"total": exact},
	})
	if onPostgres != onSQLite {
		t.Fatalf("SQLite gives %#v, PostgreSQL %#v", onSQLite, onPostgres)
	}
}
