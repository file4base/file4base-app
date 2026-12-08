package dbal

import (
	"strings"
	"testing"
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
		{"N/A", "", false},
		{"1e400", "1" + strings.Repeat("0", 400), true}, // no double, within the bound
		{"1e401", "", false},                            // past the bound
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
