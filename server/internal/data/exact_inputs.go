package data

import (
	"context"
	"maps"
	"strings"

	"github.com/file4base/file4base-app/server/internal/dbal"
	"github.com/file4base/file4base-app/server/internal/sourcetext"
)

// A SQLite number column holds a double: a number past 15 significant digits
// keeps its exact text beside it (sourcetext.KeepSQLiteNumbers), and the
// formulas compute with that text (typedValue), as PostgreSQL's exact
// column would give them. These put the texts where the formulas read them.

func (f fieldSet) hasTimestamp() bool {
	for _, ft := range f {
		if ft == dbal.FieldTypeTimestamp {
			return true
		}
	}
	return false
}

// attachExactInputs puts, on SQLite, the kept texts of the records under
// sourcetext.Key, for the records that do not carry theirs already. It
// returns what takes them off again, for a caller that hands the records on
// without them.
func attachExactInputs(
	ctx context.Context, q sourcetext.QueryExecer, dialect dbal.Dialect, table string, rows []map[string]interface{},
) (func(), error) {
	if dialect.Engine() != dbal.EngineSQLite || len(rows) == 0 {
		return func() {}, nil
	}
	return attachSourceTexts(ctx, q, dialect, table, rows)
}

// attachFormulaSourceTexts attaches sys_source_values for formula evaluation:
// on SQLite (for exact numbers and temporal source texts) and on other engines
// when the table has Timestamp fields (which keep out-of-range durations or
// unparsed temporal texts in sys_source_values).
func attachFormulaSourceTexts(
	ctx context.Context, q sourcetext.QueryExecer, dialect dbal.Dialect, table string, fields fieldSet, rows []map[string]interface{},
) (func(), error) {
	if len(rows) == 0 {
		return func() {}, nil
	}
	if dialect.Engine() != dbal.EngineSQLite && !fields.hasTimestamp() {
		return func() {}, nil
	}
	return attachSourceTexts(ctx, q, dialect, table, rows)
}

func attachSourceTexts(
	ctx context.Context, q sourcetext.QueryExecer, dialect dbal.Dialect, table string, rows []map[string]interface{},
) (func(), error) {
	bare := make([]map[string]interface{}, 0, len(rows))
	for _, row := range rows {
		if _, carried := row[sourcetext.Key]; !carried {
			bare = append(bare, row)
		}
	}
	if err := sourcetext.AttachFromDB(ctx, q, dialect, table, bare); err != nil {
		return nil, err
	}
	return func() {
		for _, row := range bare {
			delete(row, sourcetext.Key)
		}
	}, nil
}

// exactValue is the value under a record key, or the exact number kept for
// it when the column holds a rounding of it (dbal.RoundingOf).
func exactValue(record map[string]interface{}, key string) interface{} {
	if texts, ok := record[sourcetext.Key].(map[string]string); ok {
		if text, kept := texts[key]; kept && dbal.RoundingOf(dbal.EngineSQLite, text, record[key]) {
			return strings.TrimSpace(text)
		}
	}
	return record[key]
}

// withEdit is a stored record with the values of an edit over it: the
// texts kept for the values the edit replaces are dropped.
func withEdit(stored, values map[string]interface{}) map[string]interface{} {
	row := make(map[string]interface{}, len(stored)+len(values))
	for k, v := range stored {
		row[k] = v
	}
	if texts, ok := stored[sourcetext.Key].(map[string]string); ok {
		row[sourcetext.Key] = maps.Clone(texts)
	}
	for k, v := range values {
		row[k] = v
		forgetText(row, k)
	}
	return row
}

// formulaKey reports whether a record key is one a formula may read: not
// the kept texts, which hold the original texts of every field, those the
// caller may not read included.
func formulaKey(key string) bool {
	return key != sourcetext.Key
}

// forgetText drops the kept text of a key of a record given a new value: the
// text described the value it replaces.
func forgetText(record map[string]interface{}, key string) {
	if texts, ok := record[sourcetext.Key].(map[string]string); ok {
		delete(texts, key)
	}
}
