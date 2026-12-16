package fmdapi

import (
	"testing"
	"time"

	"github.com/file4base/file4base-app/server/internal/dbal"
	"github.com/file4base/file4base-app/server/internal/schema"
	"github.com/shopspring/decimal"
)

func testField(name string, ftype dbal.AgnosticFieldType, validationRules string) schema.LayoutField {
	col := schema.ColumnMetadata{
		Name:      name,
		FieldType: ftype,
	}
	if validationRules != "" {
		col.ValidationRules = &validationRules
	}
	return schema.LayoutField{
		TableName: "Customers",
		Column:    col,
	}
}

func TestCompileFindCriterionDateAndTime(t *testing.T) {
	refNow := time.Date(2026, time.November, 26, 15, 0, 0, 0, time.UTC)
	dateField := testField("SignupDate", dbal.FieldTypeDate, "")
	timeField := testField("Duration", dbal.FieldTypeTimestamp, "")
	timeField.Column.SourceType = schema.SourceTypeTime
	tsField := testField("LastContact", dbal.FieldTypeTimestamp, "")

	t.Run("date criteria", func(t *testing.T) {
		opToday, err := compileFindCriterion(dateField, "//", refNow)
		if err != nil {
			t.Fatalf("unexpected error for //: %v", err)
		}
		if !evalCellOp(opToday, "date", "2026-11-26", "") || evalCellOp(opToday, "date", "2026-11-27", "") {
			t.Fatal("// did not match refNow date exclusively")
		}

		opMonth, err := compileFindCriterion(dateField, "2/2020", refNow)
		if err != nil {
			t.Fatalf("unexpected error for M/YYYY: %v", err)
		}
		if !evalCellOp(opMonth, "date", "2020-02-29", "") || evalCellOp(opMonth, "date", "2020-03-01", "") {
			t.Fatal("M/YYYY failed leap-month match")
		}

		opYear, err := compileFindCriterion(dateField, "2038", refNow)
		if err != nil {
			t.Fatalf("unexpected error for YYYY: %v", err)
		}
		if !evalCellOp(opYear, "date", "2038-01-19", "") || evalCellOp(opYear, "date", "2037-12-31", "") {
			t.Fatal("YYYY failed year range")
		}

		if _, err := compileFindCriterion(dateField, "1999-12-31", refNow); err == nil || err.Code != "500" {
			t.Fatalf("expected error 500 for ISO date criteria, got %v", err)
		}
	})

	t.Run("time criteria", func(t *testing.T) {
		opRange, err := compileFindCriterion(timeField, "8:00...10:00", refNow)
		if err != nil {
			t.Fatalf("unexpected error for time range: %v", err)
		}
		if !evalCellOp(opRange, "time", "08:30:00", "") || evalCellOp(opRange, "time", "10:05:00", "") {
			t.Fatal("time range mismatch")
		}
		opNeg, err := compileFindCriterion(timeField, "<0", refNow)
		if err != nil {
			t.Fatalf("unexpected error for <0: %v", err)
		}
		if !evalCellOp(opNeg, "time", decimal.NewFromInt(-5400), "") || evalCellOp(opNeg, "time", decimal.Zero, "") {
			t.Fatal("negative duration mismatch")
		}
		if _, err := compileFindCriterion(timeField, "not-a-time", refNow); err == nil || err.Code != "508" {
			t.Fatalf("expected error 508 for invalid time, got %v", err)
		}
	})

	t.Run("timestamp criteria", func(t *testing.T) {
		opDateOnly, err := compileFindCriterion(tsField, "12/31/2024", refNow)
		if err != nil {
			t.Fatalf("unexpected error for timestamp date-only: %v", err)
		}
		if !evalCellOp(opDateOnly, "timeStamp", "2024-12-31T12:34:56Z", "") || evalCellOp(opDateOnly, "timeStamp", "2025-01-01T00:00:00Z", "") {
			t.Fatal("timestamp date-only span mismatch")
		}
		if _, err := compileFindCriterion(tsField, "2024-12-31", refNow); err == nil || err.Code != "500" {
			t.Fatalf("expected error 500 for ISO timestamp criteria, got %v", err)
		}
	})
}

func TestTextCriteriaMatching(t *testing.T) {
	textField := testField("Name", dbal.FieldTypeText, "")
	cases := []struct {
		name string
		crit string
		val  string
		want bool
	}{
		{"word-start prefix", "Alpha", "Alpha Industries", true},
		{"inside-word rejects", "lpha", "Alpha Industries", false},
		{"accent fold", "Cafe", "Café Crème SARL", true},
		{"whole word =", "=Alpha", "Alpha Industries", true},
		{"whole word excludes prefix", "=Alp", "Alpha Industries", false},
		{"whole word wildcard", "=*lph*", "Alpha Industries", true},
		{"exact == whole field", "==Alpha Industries", "Alpha Industries", true},
		{"exact == excludes partial", "==Alpha", "Alpha Industries", false},
		{"at single rune", "==@", "A", true},
		{"hash digit", "C00#", "C009", true},
		{"hash excludes two digits", "C00#", "C010", false},
		{"escaped star", `\*`, "Percent %", false},
		{"quoted phrase", `"and trailing"`, "  Leading and trailing spaces  ", true},
		{"relaxed kana", "~テスト", "株式会社テスト", true},
		{"range excludes S.A.", "A...B", "Ñandú Español S.A.", false},
		{"range includes A.Ş.", "A...B", "Çağrı Türk A.Ş.", true},
		{"range includes <b>", "A...B", "<b>Markup</b> & Co", true},
		{"greater than Z emoji", ">Z", "Emoji 😀 Shop", true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			op, err := compileFindCriterion(textField, tc.crit, time.Now())
			if err != nil {
				t.Fatalf("compile failed: %v", err)
			}
			if got := evalCellOp(op, "text", tc.val, ""); got != tc.want {
				t.Fatalf("crit %q on %q: got %v, want %v", tc.crit, tc.val, got, tc.want)
			}
		})
	}
}

func TestNumberCriteriaStrictVsLooseAndInvalid(t *testing.T) {
	strictNum := testField("Rating", dbal.FieldTypeNumber, `{"strict_type_enabled":true,"strict_type":"Numeric Only"}`)
	looseNum := testField("LooseNumber", dbal.FieldTypeNumber, "")

	for _, bad := range []string{"*", "abc", "≠3"} {
		if _, err := compileFindCriterion(strictNum, bad, time.Now()); err == nil || err.Code != "502" {
			t.Fatalf("expected error 502 on strict numeric field for %q, got %v", bad, err)
		}
	}

	opLooseText, err := compileFindCriterion(looseNum, "abc", time.Now())
	if err != nil {
		t.Fatalf("unexpected error on loose number text search: %v", err)
	}
	if !evalCellOp(opLooseText, "number", nil, "abc") || evalCellOp(opLooseText, "number", nil, "12abc") {
		t.Fatal("loose number text word-start match failed")
	}

	opQuestion, err := compileFindCriterion(looseNum, "?", time.Now())
	if err != nil {
		t.Fatalf("unexpected error for ?: %v", err)
	}
	if !evalCellOp(opQuestion, "number", nil, "∞") || evalCellOp(opQuestion, "number", nil, "12abc") {
		t.Fatal("? on number should match only non-empty values without ASCII digits")
	}
}

func TestSplitFindFieldKey(t *testing.T) {
	cases := []struct {
		in   string
		base string
		rep  int
		ok   bool
	}{
		{"Tags", "Tags", 0, true},
		{"Tags(2)", "Tags", 2, true},
		{"Tags(0)", "Tags", 0, false},
		{"Tags(abc)", "Tags", 0, false},
	}
	for _, tc := range cases {
		b, r, ok := splitFindFieldKey(tc.in)
		if b != tc.base || r != tc.rep || ok != tc.ok {
			t.Fatalf("splitFindFieldKey(%q) = (%q, %d, %v), want (%q, %d, %v)", tc.in, b, r, ok, tc.base, tc.rep, tc.ok)
		}
	}
}
