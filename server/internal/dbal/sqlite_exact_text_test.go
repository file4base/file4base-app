package dbal

import (
	"database/sql"
	"strings"
	"testing"

	"github.com/shopspring/decimal"
	_ "modernc.org/sqlite"
)

func TestSQLiteExactText(t *testing.T) {
	cases := []struct {
		text, want string
		lost       bool
	}{
		{"12.5", "", false},
		{"9007199254740993", "", false}, // an integer SQLite keeps
		{"9007199254740993.0", "9007199254740993.0", true},
		{"9.007199254740993e15", "9007199254740993", true},
		{"123456789012345678901234567890", "123456789012345678901234567890", true},
		{"+100000000000000000001", "100000000000000000001", true},
		{"00012345678901234567.50", "12345678901234567.50", true},
		{"0.1", "", false},
		{"1000000000000000100.0", "1000000000000000100.0", true}, // a whole double: kept as 1000000000000000128
		{"1000000000000000128.0", "", false},
		{"3.0e5", "", false},
		{"N/A", "", false},
		{"1e399", "1" + strings.Repeat("0", 399), true}, // no double, within the bound
		{"1e400", "", false},                            // past the bound
		{"1e1000000000", "", false},                     // never written out
		{"0." + strings.Repeat("1", 500), "", false},    // past the bound
	}
	for _, c := range cases {
		got, lost := SQLiteExactText(c.text)
		if got != c.want || lost != c.lost {
			t.Errorf("SQLiteExactText(%q) = %q, %v; want %q, %v", c.text, got, lost, c.want, c.lost)
		}
	}
}

// SQLiteExactText answers what SQLite does: a number is lost exactly when
// what a NUMERIC column gives back for it is another number.
func TestSQLiteExactTextAsSQLiteStores(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(`CREATE TABLE n (v NUMERIC)`); err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{
		"12.5", "0.1", "-0.0", "7", "007", "+42", "3.0e5", "1e2", "2.5e-3",
		"9007199254740992", "9007199254740993", "9007199254740993.0", "9.007199254740993e15",
		"9223372036854775807", "9223372036854775808", "-9223372036854775808", "-9223372036854775809",
		"9223372036854775807.0", "9223372036854774784.0", "-9223372036854775808.0",
		"1000000000000000100.0", "1000000000000000128.0", "1000000000000000100",
		"123456789012345678901234567890", "123456789012345678901234567890.5",
		"0.30000000000000004", "0.1000000000000000055511151231257827",
		"12345678901234567.50", "1e300", "1.7976931348623157e308", "1e399", "-1e399", "9007199254740993.0001", "1.00000000000000033307", "4.9e-324", "1e-400",
	} {
		var held any
		if err := db.QueryRow(`SELECT v FROM (SELECT CAST(? AS NUMERIC) AS v)`, text).Scan(&held); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`DELETE FROM n`); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`INSERT INTO n (v) VALUES (?)`, text); err != nil {
			t.Fatal(err)
		}
		if err := db.QueryRow(`SELECT v FROM n`).Scan(&held); err != nil {
			t.Fatal(err)
		}
		back, ok := SQLiteNumberString(held)
		if !ok {
			t.Fatalf("%q was stored as %T", text, held)
		}
		written, _ := decimal.NewFromString(text)
		stored, _ := decimal.NewFromString(back)
		_, lost := SQLiteExactText(text)
		if lost != !stored.Equal(written) {
			t.Errorf("SQLiteExactText(%q) lost = %v; SQLite gives back %s (%T)", text, lost, back, held)
		}
		if lost && !RoundingOf(EngineSQLite, mustExact(t, text), []byte(back)) {
			t.Errorf("RoundingOf(%q, %s) = false; it is SQLite's rounding", text, back)
		}
	}
}

func mustExact(t *testing.T, text string) string {
	t.Helper()
	exact, lost := SQLiteExactText(text)
	if !lost {
		t.Fatalf("%q is held exactly", text)
	}
	return exact
}

// Only a rounding by the column stands for the value: other texts keep
// their meaning as text in a calculation.
func TestRoundingOf(t *testing.T) {
	cases := []struct {
		text string
		held any
		want bool
	}{
		{"123456789012345678901234567890", "123456789012345680000000000000", true}, // SQLite's double
		{"123456789012345678901234567890", []byte("123456789012345680000000000000"), true},
		{"9007199254740993", int64(9007199254740992), true},
		{"9007199254740993", []byte("9007199254740992"), true}, // written 9.007199254740993e15
		{"1000000000000000100.0", []byte("1000000000000000128"), true},
		{"9007199254740993.0001", []byte("9007199254740992"), true},    // as SQLite reads it
		{"9007199254740993.0001", []byte("9007199254740994"), true},    // the nearest double
		{"1.00000000000000033307", []byte("1.0000000000000002"), true}, // as SQLite reads it
		{"-1" + strings.Repeat("0", 399), []byte("-Inf"), true},
		{"0.123456789012345", "0.1234567890", false}, // not a double's rounding
		{"1.20000000001", "1.2", false},              // a display text
		{"1" + strings.Repeat("0", 399), []byte("+Inf"), true},
		{"-1" + strings.Repeat("0", 399), []byte("+Inf"), false},
		{"7.125", []byte("7125"), false},                // a text in another locale
		{"001.200", "1200", false},                      // another number: grouping kept as text
		{"12.50", "12.5", false},                        // the same number
		{"9007199254740993", "9007199254740998", false}, // past the doubles next to it
		{"N/A", nil, false},
		{"1e30", "1000000000000000000000000000000", false}, // not a plain decimal
		{"5", "6", false},
	}
	for _, c := range cases {
		if got := RoundingOf(EngineSQLite, c.text, c.held); got != c.want {
			t.Errorf("RoundingOf(%q, %v) = %v, want %v", c.text, c.held, got, c.want)
		}
	}
	// MariaDB's DECIMAL(65,10) keeps 10 decimals; PostgreSQL's column is
	// exact.
	for _, c := range []struct {
		engine     EngineType
		text, held string
		want       bool
	}{
		{EngineMariaDB, "0.123456789012345", "0.1234567890", true},
		{EngineMariaDB, "123456789012345678901234567890", "123456789012345680000000000000", false},
		{EnginePostgres, "1.20000000001", "1.2000000000", false},
		{EnginePostgres, "123456789012345678901234567890", "123456789012345680000000000000", false},
	} {
		if got := RoundingOf(c.engine, c.text, c.held); got != c.want {
			t.Errorf("RoundingOf(%s, %q, %v) = %v, want %v", c.engine, c.text, c.held, got, c.want)
		}
	}
}
