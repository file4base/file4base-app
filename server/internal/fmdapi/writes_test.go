package fmdapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/file4base/file4base-app/server/internal/data"
	"github.com/file4base/file4base-app/server/internal/dbal"
	"github.com/file4base/file4base-app/server/internal/schema"
	"github.com/file4base/file4base-app/server/internal/validation"
)

func TestWriteBodyValidators(t *testing.T) {
	parse := func(raw string) *Value {
		v, msg := parseBody(decodeUTF8([]byte(raw)))
		if msg != nil {
			t.Fatalf("bad JSON %s: %s", raw, wtf8(msg))
		}
		return &v
	}

	if err := checkCreateBody(parse(`{}`)); err == nil || err.Code != "10" {
		t.Fatalf("expected 10 for missing fieldData, got %v", err)
	}
	if err := checkCreateBody(parse(`{"fieldData":"x"}`)); err == nil || err.Code != "960" {
		t.Fatalf("expected 960 for non-object fieldData, got %v", err)
	}
	if err := checkCreateBody(parse(`{"fieldData":{"A":"1"},"options":{"entrymode":"robot"}}`)); err == nil || err.Code != "960" {
		t.Fatalf("expected 960 for invalid options enum, got %v", err)
	}
	if err := checkCreateBody(parse(`{"fieldData":{"A":"1"},"options":{"entrymode":"script","prohibitmode":"script"}}`)); err != nil {
		t.Fatalf("expected valid create body, got %v", err)
	}

	if err := checkEditBody(parse(`{}`)); err == nil || err.Code != "10" || err.Status != http.StatusBadRequest {
		t.Fatalf("expected 400/10 for empty edit body, got %v", err)
	}
	if err := checkEditBody(parse(`{"fieldData":{"A":"1"},"modId":2}`)); err == nil || err.Code != "960" {
		t.Fatalf("expected 960 for integer modId, got %v", err)
	}
	if err := checkEditBody(parse(`{"fieldData":{"A":"1"},"modId":"abc"}`)); err == nil || err.Code != "960" {
		t.Fatalf("expected 960 for non-integer modId, got %v", err)
	}
	if err := checkEditBody(parse(`{"portalData":{"P":[]},"modId":"0"}`)); err != nil {
		t.Fatalf("expected portal-only edit body to pass, got %v", err)
	}

	if err := checkDuplicateBody(parse(`{"fieldData":{}}`)); err == nil || err.Code != "960" {
		t.Fatalf("expected 960 for fieldData on duplicate, got %v", err)
	}
	if err := checkDuplicateBody(parse(`{"script":"API_ReturnContext","script.param":"x"}`)); err != nil {
		t.Fatalf("expected valid duplicate body, got %v", err)
	}
}

func TestWriteDateAndTimestampParsing(t *testing.T) {
	if y, m, d, ok := parseWriteDate("02/29/2024", 0); !ok || y != 2024 || m != 2 || d != 29 {
		t.Fatalf("expected US leap date 2024-02-29, got %d-%d-%d ok=%v", y, m, d, ok)
	}
	if _, _, _, ok := parseWriteDate("1/1/24", 0); ok {
		t.Fatal("expected two-digit year to be rejected")
	}
	if _, _, _, ok := parseWriteDate("2024-02-29", 0); ok {
		t.Fatal("expected ISO date to be rejected under dateformats 0")
	}
	if y, m, d, ok := parseWriteDate("2024-02-29", 2); !ok || y != 2024 || m != 2 || d != 29 {
		t.Fatalf("expected ISO date under dateformats 2, got %d-%d-%d ok=%v", y, m, d, ok)
	}

	if tm, ok := parseWriteTimestamp("2025-12-31 23:59:59", 2); !ok || tm.Year() != 2025 || tm.Hour() != 23 {
		t.Fatalf("expected space-separated ISO timestamp under dateformats 2, got %v ok=%v", tm, ok)
	}
	if _, ok := parseWriteTimestamp("2025-12-31T23:59:59", 2); ok {
		t.Fatal("expected T-separated timestamp to be rejected under dateformats 2")
	}
}

func TestParseWriteFieldValue(t *testing.T) {
	strictNum := schema.ColumnMetadata{Name: "Rating", FieldType: dbal.FieldTypeNumber}
	strictRules := `{"strict_type_enabled":true,"strict_type":"Numeric Only"}`
	strictNum.ValidationRules = &strictRules

	looseNum := schema.ColumnMetadata{Name: "Balance", FieldType: dbal.FieldTypeNumber}
	timeCol := schema.ColumnMetadata{Name: "Duration", FieldType: dbal.FieldTypeTimestamp, SourceType: schema.SourceTypeTime}
	contCol := schema.ColumnMetadata{Name: "Photo", FieldType: dbal.FieldTypeContainer}

	if _, _, _, _, err := parseWriteFieldValue(strictNum, Value{Kind: KindString, Text: "abc"}, 0); err == nil || err.Code != "502" {
		t.Fatalf("expected 502 for non-numeric on strict numeric field, got %v", err)
	}

	dbVal, srcText, hasSrc, ignore, err := parseWriteFieldValue(looseNum, Value{Kind: KindString, Text: "12.3400"}, 0)
	if err != nil || ignore || !hasSrc || srcText != "12.3400" || dbVal != json.Number("12.3400") {
		t.Fatalf("unexpected trailing-zero parse: dbVal=%v src=%q hasSrc=%v ignore=%v err=%v", dbVal, srcText, hasSrc, ignore, err)
	}

	dbVal, srcText, hasSrc, ignore, err = parseWriteFieldValue(looseNum, Value{Kind: KindString, Text: "abc 12"}, 0)
	if err != nil || ignore || !hasSrc || srcText != "abc 12" || dbVal != nil {
		t.Fatalf("unexpected loose number parse: dbVal=%v src=%q hasSrc=%v ignore=%v err=%v", dbVal, srcText, hasSrc, ignore, err)
	}

	dbVal, srcText, hasSrc, _, err = parseWriteFieldValue(timeCol, Value{Kind: KindString, Text: "-25:30:00"}, 0)
	if err != nil || !hasSrc || srcText != "-25:30:00" || dbVal != nil {
		t.Fatalf("expected sourcetext preservation for negative duration, got dbVal=%v src=%q hasSrc=%v err=%v", dbVal, srcText, hasSrc, err)
	}

	_, _, _, ignore, err = parseWriteFieldValue(contCol, Value{Kind: KindString, Text: "data"}, 0)
	if err != nil || !ignore {
		t.Fatalf("expected container JSON write to be ignored without error, got ignore=%v err=%v", ignore, err)
	}
}

func TestMapWriteError(t *testing.T) {
	cases := []struct {
		name      string
		err       error
		duplicate bool
		wantCode  string
	}{
		{"not_empty", &validation.Error{Rule: "not_empty"}, false, "509"},
		{"unique", &validation.Error{Rule: "unique"}, false, "504"},
		{"range", &validation.Error{Rule: "range"}, false, "503"},
		{"max_length", &validation.Error{Rule: "max_length"}, false, "511"},
		{"calculation", &validation.Error{Rule: "calculation"}, false, "507"},
		{"value_list", &validation.Error{Rule: "value_list"}, false, "506"},
		{"strict_type numeric", &validation.Error{Rule: "strict_type", Message: "Rating must be numeric"}, false, "502"},
		{"duplicate validation", fmt.Errorf("wrap: %w", &validation.Error{Rule: "unique"}), true, "1"},
		{"prohibited", data.ErrProhibitedModification, false, "201"},
		{"modid mismatch", data.ErrModIDMismatch, false, "306"},
		{"missing record", data.ErrRecordNotFound, false, "101"},
		{"permission edit", &data.PermissionError{Action: data.ActionEdit}, false, "201"},
		{"permission create", &data.PermissionError{Action: data.ActionCreate}, false, "200"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := mapWriteError(tc.err, tc.duplicate); got == nil || got.Code != tc.wantCode {
				t.Fatalf("got %v, want code %s", got, tc.wantCode)
			}
		})
	}
}
