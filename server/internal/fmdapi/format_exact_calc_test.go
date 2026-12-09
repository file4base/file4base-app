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
	format := func(rounds bool, row map[string]interface{}) any {
		return formatFieldValue(nil, nil, "db", "1", f, 1, row, 0, rounds, nil, nil)
	}
	onPostgres := format(false, map[string]interface{}{"total": exact})
	onSQLite := format(true, map[string]interface{}{
		"total":        []byte("1234567890123456800000"),
		sourcetext.Key: map[string]string{"total": exact},
	})
	if onPostgres != onSQLite {
		t.Fatalf("SQLite gives %#v, PostgreSQL %#v", onSQLite, onPostgres)
	}
}

// On PostgreSQL a text kept beside a Number calculation is a display text,
// written as it is.
func TestFormatCalculationDisplayTextOnPostgres(t *testing.T) {
	formula := `{"expression":"x","result_type":"Number"}`
	var f schema.LayoutField
	f.Column = schema.ColumnMetadata{Name: "total", FieldType: dbal.FieldTypeCalculation, CalculationFormula: &formula}
	got := formatFieldValue(nil, nil, "db", "1", f, 1, map[string]interface{}{
		"total": "1.2", sourcetext.Key: map[string]string{"total": " 1.20000000001 "},
	}, 0, false, nil, nil)
	if _, isString := got.(string); !isString {
		t.Fatalf("got %#v, want the display text as a string", got)
	}
}

// On SQLite too, a display text that is not the double's number stays a
// display text.
func TestFormatCalculationDisplayTextOnSQLite(t *testing.T) {
	formula := `{"expression":"x","result_type":"Number"}`
	var f schema.LayoutField
	f.Column = schema.ColumnMetadata{Name: "total", FieldType: dbal.FieldTypeCalculation, CalculationFormula: &formula}
	got := formatFieldValue(nil, nil, "db", "1", f, 1, map[string]interface{}{
		"total": 1.2, sourcetext.Key: map[string]string{"total": " 1.20000000001 "},
	}, 0, true, nil, nil)
	if _, isString := got.(string); !isString {
		t.Fatalf("got %#v, want the display text as a string", got)
	}
}
