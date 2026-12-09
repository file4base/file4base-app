package sourcetext

import (
	"testing"

	"github.com/file4base/file4base-app/server/internal/dbal"
	"github.com/file4base/file4base-app/server/internal/repetition"
)

// Only the number column, which holds a double, keeps an exact text:
// repetitions 2 and up are text already.
func TestKeepSQLiteNumbers(t *testing.T) {
	const exact = "1234567890123456789000"
	second := repetition.Key("total", 2)
	texts := KeepSQLiteNumbers(map[string]interface{}{"total": exact, second: exact, "label": exact},
		map[string]dbal.AgnosticFieldType{"total": dbal.FieldTypeNumber, "label": dbal.FieldTypeText}, nil)
	if texts["total"] != exact {
		t.Fatalf("total kept %q, want %q", texts["total"], exact)
	}
	if _, kept := texts[second]; kept {
		t.Fatalf("repetition 2 kept a text: %#v", texts)
	}
	if _, kept := texts["label"]; kept {
		t.Fatalf("a Text field kept a text: %#v", texts)
	}
}
