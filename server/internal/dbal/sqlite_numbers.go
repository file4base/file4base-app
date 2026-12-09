package dbal

import (
	"database/sql/driver"
	"errors"
	"fmt"
	"math"
	"regexp"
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
	if exp := d.Exponent(); exp > sqliteExactDigits || exp < -sqliteExactDigits || len(d.Coefficient().Abs(d.Coefficient()).String()) > sqliteExactDigits {
		return decimal.Decimal{}, false
	}
	return d, true
}

// SQLiteExactText returns the text to keep for a number SQLite cannot hold
// exactly, as PostgreSQL's NUMERIC gives it back: no sign "+", no leading
// zeros, no exponent, the decimals written kept ("12.50"). It answers false
// when SQLite holds the number as written, or when it is no number within
// sqliteExactDigits.
//
// A NUMERIC column keeps an integer written as digits that fits 64 bits
// exactly, and any other number as an IEEE double, 15 to 17 significant
// digits, which it turns into an integer when the double is a whole number
// within 64 bits: 123456789012345678901234567890 reads back as
// 123456789012345680000000000000, 9007199254740993.0 as 9007199254740992 and
// 1000000000000000100.0 as 1000000000000000128 (docs/specs/sqlite_engine.md,
// "Numbers").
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
	if _, ok := parseBoundedDecimal(plain); !ok {
		// 1e400 written out takes 401 digits.
		return "", false
	}
	if held, ok := sqliteDouble(plain); ok {
		if back, err := decimal.NewFromString(held); err == nil && back.Equal(d) {
			return "", false
		}
	}
	return plain, true
}

// sqliteDouble is the text SQLite gives back for a number it keeps as a
// double: the integer the double is, when it is a whole number within 64
// bits, or the shortest decimal that reads back as the double. It answers
// false for a number past the largest double.
func sqliteDouble(plain string) (string, bool) {
	f, err := strconv.ParseFloat(plain, 64)
	if err != nil && !errors.Is(err, strconv.ErrRange) || math.IsInf(f, 0) {
		return "", false
	}
	// -2^63 < f < 2^63, as sqlite3VdbeIntegerAffinity.
	if f == math.Trunc(f) && f > math.MinInt64 && f < math.MaxInt64 {
		return strconv.FormatInt(int64(f), 10), true
	}
	return strconv.FormatFloat(f, 'f', -1, 64), true
}

// plainDecimal is a decimal written with digits only: no "+", no exponent.
var plainDecimal = regexp.MustCompile(`^-?[0-9]+(\.[0-9]+)?$`)

// RoundingOf reports whether held, a value read from a number column of the
// engine, is the column's rounding of the number text, a plain decimal kept
// beside it (sys_source_values): the double SQLite holds for it, or the 10
// decimals of MariaDB's DECIMAL(65,10). PostgreSQL's column is exact.
// The text is then the number the record holds, and stands for the value.
// Any other text, such as "001.200" kept beside 1200, a text in another
// locale ("7.125" beside 7125) or the same number written otherwise
// ("12.50" beside 12.5), is not.
func RoundingOf(engine EngineType, text string, held interface{}) bool {
	text = strings.TrimSpace(text)
	if (engine != EngineSQLite && engine != EngineMariaDB) || held == nil || !plainDecimal.MatchString(text) {
		return false
	}
	exact, ok := parseBoundedDecimal(text)
	if !ok {
		return false
	}
	var heldText string
	switch v := held.(type) {
	case []byte:
		heldText = string(v)
	case string:
		heldText = v
	default:
		heldText = fmt.Sprint(v)
	}
	heldText = strings.TrimSpace(heldText)
	if heldText == "+Inf" || heldText == "-Inf" {
		// SQLite keeps a number past the largest double as infinite.
		f, _ := exact.Float64()
		return math.IsInf(f, 0) && (f > 0) == (heldText == "+Inf")
	}
	stored, err := decimal.NewFromString(heldText)
	if err != nil || stored.Equal(exact) {
		return false
	}
	if engine == EngineMariaDB {
		return exact.Round(10).Equal(stored)
	}
	if double, ok := sqliteDouble(text); ok {
		if d, err := decimal.NewFromString(double); err == nil && d.Equal(stored) {
			return true
		}
	}
	if withinADouble(exact, stored) {
		// SQLite's own reading of a decimal text is not always the
		// nearest double: 9007199254740993.0001 is kept as
		// 9007199254740992, the double below it.
		return true
	}
	return false
}

// withinADouble reports whether exact lies strictly between the doubles
// next to stored, a double: stored is then a rounding of it.
func withinADouble(exact, stored decimal.Decimal) bool {
	// stored is the shortest spelling of a double, which reads back as it.
	f, err := strconv.ParseFloat(stored.String(), 64)
	if err != nil || math.IsInf(f, 0) {
		return false
	}
	below, err1 := decimal.NewFromString(strconv.FormatFloat(math.Nextafter(f, math.Inf(-1)), 'f', -1, 64))
	above, err2 := decimal.NewFromString(strconv.FormatFloat(math.Nextafter(f, math.Inf(1)), 'f', -1, 64))
	return err1 == nil && err2 == nil && exact.GreaterThan(below) && exact.LessThan(above)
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
