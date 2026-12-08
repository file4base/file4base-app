package dbal

import (
	"database/sql/driver"
	"errors"
	"strconv"
	"strings"

	"github.com/shopspring/decimal"
	"modernc.org/sqlite"
)

// SQLiteNumberString is the decimal text SQLite gives back for a number it
// stores: an integer as is, a REAL as the shortest decimal that reads back as
// the same double (normalizeSQLiteValue).
func SQLiteNumberString(v interface{}) (string, bool) {
	switch n := v.(type) {
	case int64:
		return strconv.FormatInt(n, 10), true
	case float64:
		return strconv.FormatFloat(n, 'f', -1, 64), true
	}
	return "", false
}

// SQLiteKeepsNumber reports whether a number written as text into a SQLite
// NUMERIC column reads back as the same number. SQLite keeps an integer that
// fits 64 bits exactly and any other number as an IEEE double, 15 to 17
// significant digits: 123456789012345678901234567890 reads back as
// 123456789012345680000000000000 (docs/specs/sqlite_engine.md, "Numbers").
// Text that is no number is not a number SQLite loses.
func SQLiteKeepsNumber(text string) bool {
	text = strings.TrimSpace(text)
	d, err := decimal.NewFromString(text)
	if err != nil {
		return true
	}
	if d.IsInteger() {
		if _, err := strconv.ParseInt(d.String(), 10, 64); err == nil {
			return true
		}
	}
	f, err := strconv.ParseFloat(d.String(), 64)
	if err != nil {
		return false
	}
	back, err := decimal.NewFromString(strconv.FormatFloat(f, 'f', -1, 64))
	return err == nil && back.Equal(d)
}

// decimalSum is f4b_decimal_sum, an exact SUM: each number is added as the
// decimal SQLite gives back for it (SQLiteNumberString), so the total is the
// total of the values a record shows, with no binary rounding of its own.
// NULL when no value was stepped, as SUM.
type decimalSum struct {
	sum decimal.Decimal
	any bool
}

func (a *decimalSum) Step(_ *sqlite.FunctionContext, args []driver.Value) error {
	var d decimal.Decimal
	switch v := args[0].(type) {
	case int64, float64:
		text, _ := SQLiteNumberString(v)
		d = decimal.RequireFromString(text)
	case string:
		parsed, err := decimal.NewFromString(strings.TrimSpace(v))
		if err != nil {
			return nil
		}
		d = parsed
	case []byte:
		parsed, err := decimal.NewFromString(strings.TrimSpace(string(v)))
		if err != nil {
			return nil
		}
		d = parsed
	default:
		return nil
	}
	a.sum = a.sum.Add(d)
	a.any = true
	return nil
}

func (a *decimalSum) WindowInverse(*sqlite.FunctionContext, []driver.Value) error {
	return errors.New("f4b_decimal_sum is not a window function")
}

func (a *decimalSum) WindowValue(*sqlite.FunctionContext) (driver.Value, error) {
	if !a.any {
		return nil, nil
	}
	return a.sum.String(), nil
}

func (a *decimalSum) Final(*sqlite.FunctionContext) {}
