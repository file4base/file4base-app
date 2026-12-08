package schema

import (
	"github.com/file4base/file4base-app/server/internal/dbal"
	"github.com/file4base/file4base-app/server/internal/repetition"
	"github.com/file4base/file4base-app/server/internal/sourcetext"
)

// exportExactSQLiteNumbers writes, in a record exported from SQLite, each
// number SQLite holds as a rounded double by the exact text kept for it
// (sourcetext.KeepSQLiteNumbers), and drops that text: the bundle then gives
// the number itself, which an engine with exact numbers, such as
// PostgreSQL, stores as it is. A text that is not such a number, as a
// migration keeps "12-A", stays the record's text.
func exportExactSQLiteNumbers(row map[string]interface{}, columns []ColumnMetadata) {
	texts, ok := row[sourcetext.Key].(map[string]string)
	if !ok || len(texts) == 0 {
		return
	}
	stored := make(map[string]dbal.AgnosticFieldType, len(columns))
	for _, c := range columns {
		stored[c.Name] = StorageType(c.FieldType, c.CalculationFormula)
	}
	for key, text := range texts {
		field := key
		if base, rep, ok := repetition.Split(key); ok && rep >= 1 {
			field = base
		}
		if stored[field] != dbal.FieldTypeNumber {
			continue
		}
		if exact, lost := dbal.SQLiteExactText(text); !lost || exact != text {
			continue
		}
		if _, held := row[key]; !held {
			continue
		}
		row[key] = text
		delete(texts, key)
	}
	if len(texts) == 0 {
		delete(row, sourcetext.Key)
	}
}
