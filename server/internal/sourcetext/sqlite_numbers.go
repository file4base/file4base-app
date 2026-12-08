package sourcetext

import (
	"fmt"
	"strings"

	"github.com/file4base/file4base-app/server/internal/dbal"
	"github.com/file4base/file4base-app/server/internal/repetition"
)

// KeepSQLiteNumbers adds to a record's original texts each number SQLite
// cannot hold exactly (dbal.SQLiteKeepsNumber): a SQLite number column keeps
// a double, so 123456789012345678901234567890 would otherwise read back as
// 123456789012345680000000000000. The record then shows, and its summaries
// and related totals add, the number as it was written, as on PostgreSQL;
// finds and sorts use the double. A value that already has its original
// text keeps it.
func KeepSQLiteNumbers(row map[string]interface{}, cols map[string]dbal.AgnosticFieldType, texts map[string]string) map[string]string {
	for key, value := range row {
		field := key
		if base, rep, ok := repetition.Split(key); ok && rep >= 1 {
			field = base
		}
		if cols[field] != dbal.FieldTypeNumber || value == nil {
			continue
		}
		if _, kept := texts[key]; kept {
			continue
		}
		var text string
		switch v := value.(type) {
		case string:
			text = strings.TrimSpace(v)
		case []byte:
			text = strings.TrimSpace(string(v))
		case fmt.Stringer:
			text = v.String()
		default:
			// A JSON number or a Go number already went through a double
			// or an integer: SQLite keeps it as it is.
			continue
		}
		if text == "" || dbal.SQLiteKeepsNumber(text) {
			continue
		}
		if texts == nil {
			texts = map[string]string{}
		}
		texts[key] = text
	}
	return texts
}
