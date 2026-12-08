package dbal

import (
	"database/sql/driver"
	"errors"
	"math"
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

// sqliteExactDigits bounds the numbers whose text is kept: past it a number
// is no double at all (the largest is about 1.8e308), and its text written
// out in full would take memory in proportion to its exponent.
const sqliteExactDigits = 400

// integerText is a number SQLite reads as an integer: digits alone.
func integerText(text string) bool {
	text = strings.TrimPrefix(strings.TrimPrefix(text, "+"), "-")
	if text == "" {
		return false
	}
	for _, r := range text {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// parseBoundedDecimal parses a decimal whose plain text stays within
// sqliteExactDigits.
func parseBoundedDecimal(text string) (decimal.Decimal, bool) {
	d, err := decimal.NewFromString(text)
	if err != nil {
		return decimal.Decimal{}, false
	}
	exp := int(d.Exponent())
	if exp < 0 {
		exp = -exp
	}
	if exp > sqliteExactDigits || len(d.Coefficient().String()) > sqliteExactDigits {
		return decimal.Decimal{}, false
	}
	return d, true
}

// SQLiteKeepsNumber reports whether a number written as text into a SQLite
// NUMERIC column reads back as the same number. SQLite keeps an integer
// written as digits that fits 64 bits exactly, and any other number as an
// IEEE double, 15 to 17 significant digits: 123456789012345678901234567890
// reads back as 123456789012345680000000000000, and 9007199254740993.0 as
// 9007199254740992 (docs/specs/sqlite_engine.md, "Numbers"). Text that is no
// number, or a number past sqliteExactDigits, is not a number whose text is
// kept.
func SQLiteKeepsNumber(text string) bool {
	_, keep := SQLiteExactText(text)
	return !keep
}

// SQLiteExactText returns the text to keep for a number SQLite cannot hold
// exactly, as PostgreSQL's NUMERIC gives it back: no sign "+", no leading
// zeros, no exponent, the decimals written kept ("12.50"). It answers false
// when SQLite holds the number as written, or when it is no number within
// sqliteExactDigits.
func SQLiteExactText(text string) (string, bool) {
	text = strings.TrimSpace(text)
	d, ok := parseBoundedDecimal(text)
	if !ok {
		return "", false
	}
	if integerText(text) {
		if _, err := strconv.ParseInt(strings.TrimPrefix(text, "+"), 10, 64); err == nil {
			return "", false
		}
	}
	plain := d.StringFixed(max(0, -d.Exponent()))
	f, err := strconv.ParseFloat(plain, 64)
	if err == nil && !math.IsInf(f, 0) {
		if back, err := decimal.NewFromString(strconv.FormatFloat(f, 'f', -1, 64)); err == nil && back.Equal(d) {
			return "", false
		}
	}
	return plain, true
}

// decimalSum is f4b_decimal_sum, an exact SUM: each number is added as the
// decimal SQLite gives back for it (SQLiteNumberString), so the total is the
// total of the values a record shows, with no binary rounding of its own.
// NULL when no value was stepped, as SUM.
type decimalSum struct {
	sum decimal.Decimal
	any bool
	// special is the sum of the infinite values stepped: SQLite keeps 1e309
	// as an infinite REAL, which has no decimal.
	special float64
}

func (a *decimalSum) Step(_ *sqlite.FunctionContext, args []driver.Value) error {
	var d decimal.Decimal
	switch v := args[0].(type) {
	case int64:
		d = decimal.NewFromInt(v)
	case float64:
		if math.IsInf(v, 0) || math.IsNaN(v) {
			a.special += v
			a.any = true
			return nil
		}
		text, _ := SQLiteNumberString(v)
		parsed, err := decimal.NewFromString(text)
		if err != nil {
			return nil
		}
		d = parsed
	case string:
		parsed, ok := parseBoundedDecimal(strings.TrimSpace(v))
		if !ok {
			return nil
		}
		d = parsed
	case []byte:
		parsed, ok := parseBoundedDecimal(strings.TrimSpace(string(v)))
		if !ok {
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
	if a.special != 0 || math.IsNaN(a.special) {
		return a.special, nil
	}
	return a.sum.String(), nil
}

func (a *decimalSum) Final(*sqlite.FunctionContext) {}
