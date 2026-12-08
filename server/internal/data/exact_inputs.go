package data

import (
	"context"

	"github.com/file4base/file4base-app/server/internal/dbal"
	"github.com/file4base/file4base-app/server/internal/sourcetext"
)

// A SQLite number column holds a double: a number past 15 significant digits
// keeps its exact text beside it (sourcetext.KeepSQLiteNumbers), and the
// formulas compute with that text (typedValue), as PostgreSQL's exact
// column would give them. These put the texts where the formulas read them.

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
