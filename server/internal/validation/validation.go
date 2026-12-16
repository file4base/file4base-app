// Package validation enforces the field validation rules configured in the
// Fields dialog (sys_columns.validation_rules) on every record write: the
// data API and data import.
//
// Rules and their meaning:
//
//	not_empty           the field must have a value (not null, not blank text)
//	unique              no other record has the same value (empty values are
//	                    not compared); backed by a unique index on PostgreSQL
//	existing_value      another record already has the same value
//	strict_type         the value is "Numeric Only", a "Date" (YYYY-MM-DD),
//	                    a "4-Digit Year" date, a "Time of Day" (HH:MM[:SS]) or
//	                    "Text Only" (not a number)
//	range_min/range_max the value is within the bounds (numbers compared as
//	                    numbers, other values as text, e.g. ISO dates)
//	max_length          at most that many characters
//	custom_message      replaces the default error message
//	calculation         a formula (calculation_enabled) that must come to
//	                    true, as FileMaker's "Validated by calculation": it
//	                    reads the record as it is about to be saved, Self
//	                    being the field's value; it is applied when the
//	                    field is modified (an empty value too, so the formula
//	                    decides about it; a new record's empty field is not
//	                    modified), or on every save with calculation_always
//	allow_override      during data entry, the person may save the value
//	                    anyway once told it breaks a rule (FileMaker's
//	                    "Allow user to override during data entry"); the
//	                    write is then sent again with the override header
//
// not_empty_timing is the timing of the whole rule set: "always" applies the
// rules to every write, including imports; "entry" applies them to data
// entry (the data API) only. Empty values are only rejected by not_empty.
package validation

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/file4base/file4base-app/server/internal/dbal"
)

// ErrValidation is wrapped by every *Error.
var ErrValidation = errors.New("validation failed")

// ErrInvalidRules is returned for validation_rules that are not a JSON object
// of rules.
var ErrInvalidRules = errors.New("invalid validation rules")

// Error reports the field and the rule a value broke.
type Error struct {
	Table   string `json:"table"`
	Field   string `json:"field"`
	Rule    string `json:"rule"`
	Message string `json:"message"`
	// Overridable is set when the person entering the value may save it
	// anyway (the field's allow_override).
	Overridable bool `json:"overridable,omitempty"`
}

func (e *Error) Error() string { return e.Message }
func (e *Error) Unwrap() error { return ErrValidation }

// Rules is the validation_rules JSON written by the Fields dialog.
type Rules struct {
	NotEmpty             bool   `json:"not_empty"`
	Timing               string `json:"not_empty_timing"`
	Unique               bool   `json:"unique"`
	ExistingValue        bool   `json:"existing_value"`
	StrictTypeEnabled    bool   `json:"strict_type_enabled"`
	StrictType           string `json:"strict_type"`
	RangeEnabled         bool   `json:"range_enabled"`
	RangeMin             string `json:"range_min"`
	RangeMax             string `json:"range_max"`
	MaxLengthEnabled     bool   `json:"max_length_enabled"`
	MaxLength            *int   `json:"max_length"`
	CustomMessageEnabled bool   `json:"custom_message_enabled"`
	CustomMessage        string `json:"custom_message"`
	ValueListEnabled     bool   `json:"value_list_enabled,omitempty"`
	ValueListName        string `json:"value_list_name,omitempty"`
	CalculationEnabled   bool   `json:"calculation_enabled,omitempty"`
	Calculation          string `json:"calculation,omitempty"`
	// CalculationContext is the table occurrence the formula reads related
	// fields from, empty for the table's own.
	CalculationContext string `json:"calculation_context,omitempty"`
	// CalculationAlways validates the formula whenever the record is saved,
	// not only when the field was modified (FileMaker's "Validate only if
	// field has been modified" switched off).
	CalculationAlways bool `json:"calculation_always,omitempty"`
	AllowOverride     bool `json:"allow_override,omitempty"`
}

// Parse reads validation_rules. Nil, blank or "null" mean no rules.
func Parse(raw *string) (*Rules, error) {
	if raw == nil || strings.TrimSpace(*raw) == "" || strings.TrimSpace(*raw) == "null" {
		return nil, nil
	}
	var r Rules
	if err := json.Unmarshal([]byte(*raw), &r); err != nil {
		return nil, fmt.Errorf("%w: validation_rules must be a JSON object of rules", ErrInvalidRules)
	}
	if r.MaxLengthEnabled && (r.MaxLength == nil || *r.MaxLength < 0) {
		return nil, fmt.Errorf("%w: max_length must be a non-negative number when max_length_enabled is set", ErrInvalidRules)
	}
	if r.CalculationEnabled && strings.TrimSpace(r.Calculation) == "" {
		return nil, fmt.Errorf("%w: a validation by calculation needs a formula", ErrInvalidRules)
	}
	if r.StrictTypeEnabled && !knownStrictType(r.StrictType) {
		return nil, fmt.Errorf("%w: unknown strict_type %q", ErrInvalidRules, r.StrictType)
	}
	return &r, nil
}

func knownStrictType(t string) bool {
	switch t {
	case "Numeric Only", "Date", "4-Digit Year", "Time of Day", "Text Only":
		return true
	}
	return false
}

// AppliesTo reports whether the rules apply to a write: data entry (the data
// API) always; imports only when the timing is "always".
func (r *Rules) AppliesTo(dataEntry bool) bool {
	return dataEntry || r.Timing == "" || r.Timing == "always"
}

// Field is a field of a table with its rules (nil when it has none).
type Field struct {
	Name  string
	Type  dbal.AgnosticFieldType
	Rules *Rules
}

// Querier runs the lookups of the unique and existing-value rules, on the
// database or inside a transaction.
type Querier interface {
	QueryRowContext(ctx context.Context, query string, args ...interface{}) *sql.Row
}

// Calculator evaluates the validation formula of a field against the record
// as it is about to be saved (values, which may hold only the fields a write
// changes; recordID is empty for a new record), and reports whether it came
// to true.
type Calculator func(ctx context.Context, recordID string, values map[string]interface{}, field Field) (bool, error)

// ValueListResolver resolves the valid values of a named value list.
type ValueListResolver func(ctx context.Context, listName string) ([]string, bool, error)

// Checker validates records of one table.
type Checker struct {
	Dialect dbal.Dialect
	DB      Querier
	Table   string
	Fields  map[string]Field
	// Calculate evaluates the validations by calculation; without it they
	// are not checked.
	Calculate Calculator
	// ValueListValues resolves value lists for "member of value list" validation.
	ValueListValues ValueListResolver
	// Override is a data entry write the person chose to save although it
	// breaks rules: the rules of the fields that allow it are skipped.
	Override bool
	// Restore is a solution restored from its file: the values were saved
	// already, and those breaking a rule that allows override may have been
	// kept by the person who entered them, so those rules are not checked
	// again.
	Restore bool
}

// HasRules reports whether any field of the table has rules.
func (c *Checker) HasRules() bool {
	for _, f := range c.Fields {
		if f.Rules != nil {
			return true
		}
	}
	return false
}

// Check validates the fields named in fields (all ruled fields when nil) of a
// record, using values (the record's values after the write). recordID is
// excluded from the unique and existing-value lookups.
func (c *Checker) Check(ctx context.Context, recordID string, values map[string]interface{}, fields map[string]bool, dataEntry bool) error {
	names := make([]string, 0, len(c.Fields))
	for name := range c.Fields {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		f := c.Fields[name]
		if f.Rules == nil || !f.Rules.AppliesTo(dataEntry) {
			continue
		}
		if f.Rules.AllowOverride && (c.Restore || dataEntry && c.Override) {
			continue
		}
		var err error
		switch {
		case fields == nil || fields[name]:
			err = c.checkField(ctx, recordID, f, values, fields == nil)
		case f.Rules.CalculationAlways:
			// Not changed by this write, but validated whenever the
			// record is saved.
			err = c.checkCalculation(ctx, recordID, f, values)
		default:
			continue
		}
		var broken *Error
		if errors.As(err, &broken) {
			broken.Overridable = dataEntry && f.Rules.AllowOverride
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func (c *Checker) fail(f Field, rule, message string) error {
	if f.Rules.CustomMessageEnabled && strings.TrimSpace(f.Rules.CustomMessage) != "" {
		message = f.Rules.CustomMessage
	}
	return &Error{Table: c.Table, Field: f.Name, Rule: rule, Message: message}
}

// CheckFieldEntered runs a field's entry-time validation rules (strict type,
// max length, range, unique/existing value, and value list membership).
func (c *Checker) CheckFieldEntered(ctx context.Context, recordID string, f Field, values map[string]interface{}) error {
	return c.checkEntered(ctx, recordID, f, values)
}

func (c *Checker) checkField(ctx context.Context, recordID string, f Field, values map[string]interface{}, created bool) error {
	if err := c.checkEntered(ctx, recordID, f, values); err != nil {
		return err
	}
	return c.checkCommitted(ctx, recordID, f, values, created)
}

// checkEntered applies the options FileMaker checks on a field's value as it
// is entered: strict data type, maximum length, range, unique and existing
// value. An empty value meets them all.
func (c *Checker) checkEntered(ctx context.Context, recordID string, f Field, values map[string]interface{}) error {
	r := f.Rules
	value := values[f.Name]
	text, empty := asText(value)
	if empty {
		return nil
	}
	if r.StrictTypeEnabled {
		strictText := text
		if t, ok := value.(time.Time); ok && r.StrictType == "Time of Day" {
			// A migrated time field is kept as a timestamp: its value is
			// the time of day it holds.
			strictText = t.Format("15:04:05.999999999")
		}
		if !matchesStrictType(r.StrictType, strictText) {
			return c.fail(f, "strict_type", fmt.Sprintf("%s must be %s", f.Name, strictTypeDescription(r.StrictType)))
		}
	}
	if r.MaxLengthEnabled && r.MaxLength != nil && utf8.RuneCountInString(text) > *r.MaxLength {
		return c.fail(f, "max_length", fmt.Sprintf("%s accepts at most %d characters", f.Name, *r.MaxLength))
	}
	if r.RangeEnabled {
		if strings.TrimSpace(r.RangeMin) != "" && compare(text, r.RangeMin) < 0 {
			return c.fail(f, "range", fmt.Sprintf("%s must be at least %s", f.Name, r.RangeMin))
		}
		if strings.TrimSpace(r.RangeMax) != "" && compare(text, r.RangeMax) > 0 {
			return c.fail(f, "range", fmt.Sprintf("%s must be at most %s", f.Name, r.RangeMax))
		}
	}
	if r.Unique || r.ExistingValue {
		others, err := c.countOthers(ctx, f.Name, value, recordID)
		if err != nil {
			return err
		}
		if r.Unique && others > 0 {
			return c.fail(f, "unique", fmt.Sprintf("another record already has this %s", f.Name))
		}
		if r.ExistingValue && others == 0 {
			return c.fail(f, "existing_value", fmt.Sprintf("%s must be a value another record already has", f.Name))
		}
	}
	if r.ValueListEnabled && strings.TrimSpace(r.ValueListName) != "" && c.ValueListValues != nil {
		allowed, found, err := c.ValueListValues(ctx, r.ValueListName)
		if err != nil {
			return err
		}
		if found && !inValueList(text, allowed) {
			return c.fail(f, "value_list", fmt.Sprintf("%s must be a member of value list %s", f.Name, r.ValueListName))
		}
	}
	return nil
}

func inValueList(text string, allowed []string) bool {
	if len(allowed) == 0 {
		return false
	}
	for _, entry := range allowed {
		if strings.EqualFold(strings.TrimSpace(entry), strings.TrimSpace(text)) {
			return true
		}
	}
	return false
}

// checkCommitted applies the options FileMaker checks when the record is
// committed: not empty, and the validation by calculation.
func (c *Checker) checkCommitted(ctx context.Context, recordID string, f Field, values map[string]interface{}, created bool) error {
	if _, empty := asText(values[f.Name]); empty {
		if f.Rules.NotEmpty {
			return c.fail(f, "not_empty", fmt.Sprintf("%s requires a value", f.Name))
		}
		if created && !f.Rules.CalculationAlways {
			// A new record's field left empty was not modified.
			return nil
		}
	}
	return c.checkCalculation(ctx, recordID, f, values)
}

// CheckImportedFields applies to the fields an import writes (fields, or all
// ruled fields when nil) the options checked as a value is entered (strict
// data type, maximum length, range, unique, existing value), and answers one
// error for each field whose value breaks one. FileMaker imports the record
// without such a field (see "About validating data during import" in the
// FileMaker Pro help): the caller leaves it out, then calls
// CheckImportedRecord. Only the rules validated "always" apply, and the
// fields are checked in name order, so the report is the same on each run.
func (c *Checker) CheckImportedFields(ctx context.Context, recordID string, values map[string]interface{}, fields map[string]bool) ([]*Error, error) {
	var broken []*Error
	for _, f := range c.importRuled() {
		if fields != nil && !fields[f.Name] {
			continue
		}
		err := c.checkEntered(ctx, recordID, f, values)
		var invalid *Error
		if errors.As(err, &invalid) {
			broken = append(broken, invalid)
			continue
		}
		if err != nil {
			return nil, err
		}
	}
	return broken, nil
}

// CheckImportedRecord applies the options checked when an imported record is
// committed (not empty, and the validation by calculation), whose failure
// FileMaker answers by skipping the whole record. fields are the fields the
// import writes, nil for a new record, whose every ruled field is checked.
func (c *Checker) CheckImportedRecord(ctx context.Context, recordID string, values map[string]interface{}, fields map[string]bool) error {
	for _, f := range c.importRuled() {
		var err error
		switch {
		case fields == nil || fields[f.Name]:
			err = c.checkCommitted(ctx, recordID, f, values, fields == nil)
		case f.Rules.CalculationAlways:
			err = c.checkCalculation(ctx, recordID, f, values)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// importRuled answers the fields whose rules apply to an import, by name.
func (c *Checker) importRuled() []Field {
	ruled := make([]Field, 0, len(c.Fields))
	for _, f := range c.Fields {
		if f.Rules == nil || !f.Rules.AppliesTo(false) || f.Rules.AllowOverride && c.Restore {
			continue
		}
		ruled = append(ruled, f)
	}
	sort.Slice(ruled, func(i, j int) bool { return ruled[i].Name < ruled[j].Name })
	return ruled
}

// checkCalculation applies a field's validation by calculation, last, as
// FileMaker does once the other options pass.
func (c *Checker) checkCalculation(ctx context.Context, recordID string, f Field, values map[string]interface{}) error {
	r := f.Rules
	if !r.CalculationEnabled || strings.TrimSpace(r.Calculation) == "" || c.Calculate == nil {
		return nil
	}
	ok, err := c.Calculate(ctx, recordID, values, f)
	if err != nil {
		return fmt.Errorf("the validation formula of %s cannot be computed: %w", f.Name, err)
	}
	if !ok {
		return c.fail(f, "calculation", fmt.Sprintf("%s does not meet its validation formula", f.Name))
	}
	return nil
}

func (c *Checker) countOthers(ctx context.Context, field string, value interface{}, recordID string) (int, error) {
	q := fmt.Sprintf("SELECT COUNT(*) FROM %s WHERE %s = %s AND %s <> %s",
		c.Dialect.QuoteIdentifier(c.Table), c.Dialect.QuoteIdentifier(field), c.Dialect.Placeholder(1),
		c.Dialect.QuoteIdentifier("id"), c.Dialect.Placeholder(2))
	var n int
	if err := c.DB.QueryRowContext(ctx, q, value, recordID).Scan(&n); err != nil {
		return 0, fmt.Errorf("failed checking %s.%s: %w", c.Table, field, err)
	}
	return n, nil
}

// asText returns the value as text, and whether it is empty (null or blank).
func asText(v interface{}) (string, bool) {
	switch t := v.(type) {
	case nil:
		return "", true
	case string:
		return t, strings.TrimSpace(t) == ""
	case []byte:
		return string(t), len(t) == 0
	case time.Time:
		return t.Format(time.RFC3339), false
	case float64:
		return strconv.FormatFloat(t, 'f', -1, 64), false
	case json.Number:
		return t.String(), false
	}
	return fmt.Sprint(v), false
}

var (
	isoDate   = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}`)
	timeOfDay = regexp.MustCompile(`^([01]\d|2[0-3]):[0-5]\d(:[0-5]\d(\.\d+)?)?$`)
)

func matchesStrictType(kind, text string) bool {
	text = strings.TrimSpace(text)
	switch kind {
	case "Numeric Only":
		_, err := strconv.ParseFloat(text, 64)
		return err == nil
	case "Date", "4-Digit Year":
		if !isoDate.MatchString(text) {
			return false
		}
		_, err := time.Parse("2006-01-02", text[:10])
		return err == nil
	case "Time of Day":
		return timeOfDay.MatchString(text)
	case "Text Only":
		_, err := strconv.ParseFloat(text, 64)
		return err != nil
	}
	return true
}

func strictTypeDescription(kind string) string {
	switch kind {
	case "Numeric Only":
		return "a number"
	case "Date":
		return "a date (YYYY-MM-DD)"
	case "4-Digit Year":
		return "a date with a 4-digit year (YYYY-MM-DD)"
	case "Time of Day":
		return "a time of day (HH:MM or HH:MM:SS)"
	case "Text Only":
		return "text, not a number"
	}
	return kind
}

// compare orders a value and a bound: as numbers when both are numbers,
// otherwise as text (which orders ISO dates and times correctly).
func compare(value, bound string) int {
	a, errA := strconv.ParseFloat(strings.TrimSpace(value), 64)
	b, errB := strconv.ParseFloat(strings.TrimSpace(bound), 64)
	if errA == nil && errB == nil {
		switch {
		case a < b:
			return -1
		case a > b:
			return 1
		}
		return 0
	}
	return strings.Compare(strings.TrimSpace(value), strings.TrimSpace(bound))
}

// LoadFields reads the fields of a user table with their rules.
func LoadFields(ctx context.Context, db interface {
	QueryContext(ctx context.Context, query string, args ...interface{}) (*sql.Rows, error)
}, dialect dbal.Dialect, table string) (map[string]Field, error) {
	q := `SELECT c.name, c.field_type, c.validation_rules FROM sys_columns c JOIN sys_tables t ON t.id = c.table_id WHERE t.name = $1`
	if dialect.Engine() != dbal.EnginePostgres {
		q = `SELECT c.name, c.field_type, c.validation_rules FROM sys_columns c JOIN sys_tables t ON t.id = c.table_id WHERE t.name = ?`
	}
	rows, err := db.QueryContext(ctx, q, table)
	if err != nil {
		return nil, fmt.Errorf("failed reading the fields of %s: %w", table, err)
	}
	defer rows.Close()
	fields := map[string]Field{}
	for rows.Next() {
		var name, fieldType string
		var raw sql.NullString
		if err := rows.Scan(&name, &fieldType, &raw); err != nil {
			return nil, err
		}
		f := Field{Name: name, Type: dbal.AgnosticFieldType(fieldType)}
		if raw.Valid {
			// Rules saved before validation was enforced may be malformed:
			// they enforce nothing rather than blocking every write.
			if r, err := Parse(&raw.String); err == nil {
				f.Rules = r
			}
		}
		fields[name] = f
	}
	return fields, rows.Err()
}

// UniqueIndexName is the name of the index that backs a unique rule.
func UniqueIndexName(table, field string) string {
	sum := sha256.Sum256([]byte(table + "\x00" + field))
	return "uq_f4b_" + hex.EncodeToString(sum[:8])
}

// IsUniqueIndexViolation returns the field of a unique-rule index named in a
// database error, so a concurrent duplicate is reported like any other
// unique violation.
func IsUniqueIndexViolation(err error, table string, fields map[string]Field) (Field, bool) {
	if err == nil {
		return Field{}, false
	}
	msg := err.Error()
	for name, f := range fields {
		if strings.Contains(msg, UniqueIndexName(table, name)) {
			return f, true
		}
		// SQLite names the columns of the index, not the index itself.
		if f.Rules != nil && f.Rules.Unique && sqliteUniqueFailure(msg, table, name) {
			return f, true
		}
	}
	return Field{}, false
}

// sqliteUniqueFailure reports whether msg is SQLite's unique violation of
// the column table.field: "UNIQUE constraint failed: table.field".
func sqliteUniqueFailure(msg, table, field string) bool {
	_, rest, ok := strings.Cut(msg, "UNIQUE constraint failed: ")
	if !ok {
		return false
	}
	if end := strings.Index(rest, " ("); end >= 0 {
		rest = rest[:end]
	}
	for _, column := range strings.Split(rest, ",") {
		if strings.TrimSpace(column) == table+"."+field {
			return true
		}
	}
	return false
}

// UniqueViolation builds the error of a unique rule broken by a concurrent
// write (detected by the index).
func UniqueViolation(table string, f Field) error {
	c := &Checker{Table: table}
	if f.Rules == nil {
		f.Rules = &Rules{}
	}
	return c.fail(f, "unique", fmt.Sprintf("another record already has this %s", f.Name))
}
