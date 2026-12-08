package data

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/file4base/file4base-app/server/internal/calc"
	"github.com/file4base/file4base-app/server/internal/containermeta"
	"github.com/file4base/file4base-app/server/internal/dbal"
	"github.com/file4base/file4base-app/server/internal/repetition"
	"github.com/file4base/file4base-app/server/internal/sourcetext"
)

// A calculation field and the formula that fills it.
type calculation struct {
	field  string
	expr   *calc.Expr
	result calc.ResultType
	// types is how the table's fields are stored, so that a value read back
	// from SQL is seen by the formula as what it is (see calc.Typed).
	types fieldSet
	// unstored calculations are computed whenever a record is read, never
	// written: FileMaker's "Do not store calculation results".
	unstored bool
	// occurrence is the table occurrence the formula is evaluated from, which
	// decides the records its Occurrence::Field references reach.
	occurrence  string
	skipIfEmpty bool
	// reps is the number of repetitions of a repeating calculation: the
	// formula is computed once for each.
	reps int
	// table is the table the calculation belongs to, where the containers
	// its record holds are; describe loads what is known of a container the
	// formula reads the name or type of.
	table    string
	describe func(*calc.Container)
	// identify is the identity of the record the formula is computed for,
	// read when the formula asks for it (Get ( RecordID )).
	identify func(record map[string]interface{}) (*Identity, error)
}

// typedRecord is the record as the formula sees it.
func (c calculation) typedRecord(record map[string]interface{}) calc.Record {
	typed := make(calc.Record, len(record))
	for name := range record {
		typed[name] = typedValue(c.table, c.types, record, name, c.describe)
	}
	return typed
}

// recordContext is what the formula reads a record through: its values, and
// which of its fields repeat.
func (c calculation) recordContext(record map[string]interface{}) calc.RecordContext {
	return calc.RecordContext{Record: c.typedRecord(record), Repeats: c.types.repeating()}
}

// evaluate computes the calculation over a record: the answer of each of its
// repetitions, under the record key it is stored at (repetition.Key), an
// empty one as nil. It reads no related record: that is for an unstored
// calculation, computed on read.
func (c calculation) evaluate(record map[string]interface{}) (map[string]interface{}, error) {
	env := c.recordContext(record)
	if c.identify == nil {
		return c.evaluateIn(&env)
	}
	return c.evaluateIn(&storedContext{RecordContext: &env, identity: func() (*Identity, error) { return c.identify(record) }})
}

// evaluateIn computes every repetition of the calculation in a context.
func (c calculation) evaluateIn(env calc.Context) (map[string]interface{}, error) {
	answers := make(map[string]interface{}, max(c.reps, 1))
	for rep := 1; rep <= max(c.reps, 1); rep++ {
		if c.skipIfEmpty && calc.AllReferencedEmpty(c.expr, env, rep) {
			answers[repetition.Key(c.field, rep)] = nil
			continue
		}
		answer, err := calc.EvaluateRepetition(c.expr, env, c.result, rep)
		if err != nil {
			return nil, err
		}
		if box, ok := answer.(calc.Container); ok {
			answer = encodeContainerRef(box) // a reference, not a copy of the file
		}
		answers[repetition.Key(c.field, rep)] = answer
	}
	return answers, nil
}

// clear empties every repetition of the calculation in a record, for one
// whose result is not stored.
func (c calculation) clear(record map[string]interface{}) {
	record[c.field] = nil
	for rep := 2; rep <= c.reps; rep++ {
		delete(record, repetition.Key(c.field, rep))
	}
}

// resultTypeOf is the formula's view of a storage type.
func resultTypeOf(t dbal.AgnosticFieldType) calc.ResultType {
	switch t {
	case dbal.FieldTypeNumber:
		return calc.ResultNumber
	case dbal.FieldTypeDate:
		return calc.ResultDate
	case dbal.FieldTypeTimestamp:
		return calc.ResultTimestamp
	case dbal.FieldTypeBoolean:
		return calc.ResultBoolean
	}
	return calc.ResultText
}

// StoredCalculation is how a formula is kept in sys_columns.calculation_formula.
// It is the shape the Field Options dialog writes.
type StoredCalculation struct {
	Formula    string `json:"formula"`
	ResultType string `json:"result_type"`
	// Stored false computes the field whenever it is read instead of storing
	// its result, as FileMaker does for a calculation that reads related
	// records. Absent means stored.
	Stored *bool `json:"stored,omitempty"`
	// Context is the table occurrence the formula is evaluated from. Empty
	// means the occurrence named like the table, or its first one.
	Context string `json:"context,omitempty"`
	// SkipIfEmpty matches FileMaker's "Do not evaluate if all referenced fields
	// are empty" (<AutoEnter alwaysEvaluate="False">).
	SkipIfEmpty bool `json:"skip_if_empty,omitempty"`
}

// IsStored reports whether the result is stored with the record.
func (c StoredCalculation) IsStored() bool { return c.Stored == nil || *c.Stored }

// ReadStoredCalculation reads what a CALCULATION column was saved with. Older
// columns hold the formula as plain text rather than as this object, so
// anything that is not the object is taken as the formula itself with a text
// result.
func ReadStoredCalculation(raw string) StoredCalculation {
	var stored StoredCalculation
	if err := json.Unmarshal([]byte(raw), &stored); err == nil && stored.Formula != "" {
		return stored
	}
	return StoredCalculation{Formula: raw, ResultType: string(calc.ResultText)}
}

// ParseStoredCalculation reads the formula and result type a CALCULATION
// column was saved with.
func ParseStoredCalculation(raw string) (formula string, result calc.ResultType) {
	stored := ReadStoredCalculation(raw)
	return stored.Formula, calc.ParseResultType(stored.ResultType)
}

// tableCalculations loads the table's calculation fields, parses their
// formulas and puts them in the order they must be computed in: a formula that
// reads another calculation field is evaluated after it.
//
// A formula that no longer parses is skipped rather than failing the write:
// the field keeps whatever it held, and saving the field again reports the
// error. A write must not become impossible because an unrelated formula is
// broken.
func (s *Service) tableCalculations(ctx context.Context, tableName string) ([]calculation, error) {
	types, err := s.tableFields(ctx, tableName)
	if err != nil {
		return nil, err
	}
	lib, err := LoadLibrary(ctx, s.driver)
	if err != nil {
		return nil, err
	}
	q := `SELECT c.name, c.calculation_formula FROM sys_columns c JOIN sys_tables t ON t.id = c.table_id
	      WHERE t.name = $1 AND c.field_type = $2 AND c.calculation_formula IS NOT NULL`
	if s.driver.Dialect().Engine() != dbal.EnginePostgres {
		q = `SELECT c.name, c.calculation_formula FROM sys_columns c JOIN sys_tables t ON t.id = c.table_id
		     WHERE t.name = ? AND c.field_type = ? AND c.calculation_formula IS NOT NULL`
	}

	rows, err := s.driver.DB().QueryContext(ctx, q, tableName, string(dbal.FieldTypeCalculation))
	if err != nil {
		return nil, fmt.Errorf("failed reading the calculations of %s: %w", tableName, err)
	}
	defer rows.Close()

	parsed := make(map[string]calculation)
	reads := make(map[string][]string)
	for rows.Next() {
		var name, raw string
		if err := rows.Scan(&name, &raw); err != nil {
			return nil, err
		}
		stored := ReadStoredCalculation(raw)
		expr, err := calc.ParseWith(stored.Formula, calc.Options{Library: lib})
		if err != nil {
			continue
		}
		c := calculation{field: name, expr: expr, result: calc.ParseResultType(stored.ResultType),
			types: types, unstored: !stored.IsStored(), occurrence: stored.Context, skipIfEmpty: stored.SkipIfEmpty, reps: types.maxRepetitions(name),
			table: tableName, describe: s.describeContainer(ctx)}
		// Read when asked, so Evaluate can ask too.
		c.identify = func(record map[string]interface{}) (*Identity, error) { return s.identityOf(ctx, tableName, record) }
		parsed[name] = c
		reads[name] = expr.Fields()
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(parsed) == 0 {
		return nil, nil
	}

	order, err := calc.Order(reads)
	if err != nil {
		// A ring of formulas is refused when it is saved; if one is already
		// stored, say so rather than looping.
		return nil, fmt.Errorf("%w: %s", ErrInvalidValue, err.Error())
	}

	ordered := make([]calculation, 0, len(order))
	for _, name := range order {
		ordered = append(ordered, parsed[name])
	}
	return ordered, nil
}

// applyCalculations computes the table's calculation fields over the record
// and writes each answer into it, so the stored row carries the result. They
// are computed in dependency order, so a formula reading another calculation
// field sees the value just computed.
//
// Whatever the caller sent for a calculation field is discarded: the formula
// owns the value.
func (s *Service) applyCalculations(ctx context.Context, tableName string, record map[string]interface{}) error {
	calculations, err := s.tableCalculations(ctx, tableName)
	if err != nil {
		return err
	}
	return applyCalculationsTo(calculations, record)
}

// applyCalculationsTo computes calculations that were read already, which is
// what an import does: the formulas are read once and applied to every row
// rather than fetched again for each (#38).
func applyCalculationsTo(calculations []calculation, record map[string]interface{}) error {
	for _, c := range calculations {
		if c.unstored {
			c.clear(record) // computed when read, never stored
			continue
		}
		answers, err := c.evaluate(record)
		if err != nil {
			return fmt.Errorf("%w: the formula of %q could not be computed: %s", ErrInvalidValue, c.field, err.Error())
		}
		for key, answer := range answers {
			record[key] = answer
		}
	}
	return nil
}

// recalculateForUpdate adds the calculation fields to an update. The formulas
// read the record as it will be once the update is applied, so the answers
// match what the row ends up holding.
func (s *Service) recalculateForUpdate(ctx context.Context, tableName, id string, updates map[string]interface{}) error {
	calculations, err := s.tableCalculations(ctx, tableName)
	if err != nil {
		return err
	}
	if len(calculations) == 0 {
		return nil
	}

	current, err := s.GetRow(ctx, tableName, id)
	if err != nil {
		return err
	}
	if s.driver.Dialect().Engine() == dbal.EngineSQLite {
		// The kept texts of the numbers SQLite holds as doubles, except for
		// the fields this update writes.
		if err := s.AttachSourceText(ctx, tableName, []map[string]interface{}{current}); err != nil {
			return err
		}
		if texts, ok := current[sourcetext.Key].(map[string]string); ok {
			kept := make(map[string]string, len(texts))
			for field, text := range texts {
				if _, written := updates[field]; !written {
					kept[field] = text
				}
			}
			current[sourcetext.Key] = kept
		}
	}
	merged := make(map[string]interface{}, len(current)+len(updates))
	for col, val := range current {
		merged[col] = val
	}
	for col, val := range updates {
		merged[col] = val
	}

	for _, c := range calculations {
		if c.unstored {
			c.clear(updates) // computed when read, never stored
			delete(updates, c.field)
			continue
		}
		answers, err := c.evaluate(merged)
		if err != nil {
			return fmt.Errorf("%w: the formula of %q could not be computed: %s", ErrInvalidValue, c.field, err.Error())
		}
		for key, answer := range answers {
			merged[key] = answer
			updates[key] = answer
		}
	}
	return nil
}

// RecalculateTable recomputes every calculation field of every record. It is
// run after a formula changes, so the records already stored show the new
// answer rather than keeping the old one until each is edited.
//
// It reports how many records it wrote.
func (s *Service) RecalculateTable(ctx context.Context, tableName string) (int, error) {
	// The identities of each page are read at once for the formulas that
	// read them.
	ctx, scope := withIdentityScope(ctx)
	calculations, err := s.tableCalculations(ctx, tableName)
	if err != nil {
		return 0, err
	}
	if !slices.ContainsFunc(calculations, func(c calculation) bool { return !c.unstored }) {
		return 0, nil // nothing is stored, so nothing is out of date
	}

	written := 0
	for offset := 0; ; offset += MaxPageSize {
		page, err := s.ListRows(ctx, tableName, QueryOptions{
			Limit:  MaxPageSize,
			Offset: offset,
			SortBy: "id",
		})
		if err != nil {
			return written, err
		}
		if len(page) == 0 {
			return written, nil
		}
		// What is known of the page's containers, read once rather than
		// once for each formula that names one.
		if err := containermeta.AttachFromDB(ctx, s.driver.DB(), s.driver.Dialect(), tableName, page); err != nil {
			return written, err
		}
		// On SQLite, a number past what a double holds exactly is read from
		// its kept text, so the formulas compute with the number as written.
		if s.driver.Dialect().Engine() == dbal.EngineSQLite {
			if err := s.AttachSourceText(ctx, tableName, page); err != nil {
				return written, err
			}
		}
		scope.forget() // the previous page's
		if slices.ContainsFunc(calculations, func(c calculation) bool { return readsIdentity(c.expr) }) {
			if err := s.prefetchIdentities(ctx, tableName, page); err != nil {
				return written, err
			}
		}
		for _, row := range page {
			id, _ := row["id"].(string)
			if id == "" {
				continue
			}
			if err := s.recalculateRow(ctx, tableName, calculations, id, row); err != nil {
				return written, err
			}
			written++
		}
		if len(page) < MaxPageSize {
			return written, nil
		}
	}
}

// recalculateRow recomputes the stored calculations of a record and writes
// them.
func (s *Service) recalculateRow(
	ctx context.Context, tableName string, calculations []calculation, id string, row map[string]interface{},
) error {
	updates := make(map[string]interface{}, len(calculations))
	for _, c := range calculations {
		if c.unstored {
			continue // computed when read, never written
		}
		answers, err := c.evaluate(row)
		if err != nil {
			return fmt.Errorf("%w: the formula of %q could not be computed for record %s: %s",
				ErrInvalidValue, c.field, id, err.Error())
		}
		for key, answer := range answers {
			row[key] = answer
			updates[key] = answer
		}
	}
	// A recalculation is no modification: it enters no auto-enter value.
	_, err := s.updateRow(ctx, tableName, id, updates, autoMode{off: true})
	return err
}

// RecalculateRenumbered recomputes the stored calculations of records given
// a record ID other than the one their values were computed with, as a
// restore gives one, when a stored calculation of the table reads it
// (Get ( RecordID )). A record that is not there is passed over.
func (s *Service) RecalculateRenumbered(ctx context.Context, tableName string, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	ctx, scope := withIdentityScope(ctx)
	calculations, err := s.tableCalculations(ctx, tableName)
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(calculations, func(c calculation) bool { return !c.unstored && readsIdentity(c.expr) }) {
		return nil
	}
	for _, id := range ids {
		scope.forget()
		row, err := s.GetRow(ctx, tableName, id)
		if errors.Is(err, ErrRecordNotFound) {
			continue
		}
		if err != nil {
			return err
		}
		if err := containermeta.AttachFromDB(ctx, s.driver.DB(), s.driver.Dialect(), tableName,
			[]map[string]interface{}{row}); err != nil {
			return err
		}
		if err := s.recalculateRow(ctx, tableName, calculations, id, row); err != nil {
			return err
		}
	}
	return nil
}

// StorageType is the column type a field is physically stored in: its own
// type, except for a calculation, which is stored as whatever its formula
// produces so that a numeric result is read back, sorted and compared as a
// number on both engines.
func StorageType(fieldType dbal.AgnosticFieldType, calculationFormula *string) dbal.AgnosticFieldType {
	if fieldType != dbal.FieldTypeCalculation || calculationFormula == nil {
		return fieldType
	}
	_, result := ParseStoredCalculation(*calculationFormula)
	switch result {
	case calc.ResultNumber:
		return dbal.FieldTypeNumber
	case calc.ResultDate:
		return dbal.FieldTypeDate
	case calc.ResultTimestamp:
		return dbal.FieldTypeTimestamp
	case calc.ResultBoolean:
		return dbal.FieldTypeBoolean
	case calc.ResultContainer:
		return FieldTypeContainerResult
	default:
		return dbal.FieldTypeText
	}
}
