package fmdapi

import "testing"

// Only a rounding by the column replaces the text: other texts keep their
// meaning as text in a calculation.
func TestExactOfLossyNumber(t *testing.T) {
	cases := []struct {
		text   string
		stored interface{}
		want   bool
	}{
		{"123456789012345678901234567890", "123456789012345680000000000000", true}, // SQLite's double
		{"9007199254740993", int64(9007199254740992), true},
		{"0.123456789012345", "0.1234567890", true}, // MariaDB's 10 decimals
		{"001.200", "1200", false},                  // another number: grouping kept as text
		{"12.50", "12.5", false},                    // the same number
		{"N/A", nil, false},
		{"1e30", "1000000000000000000000000000000", false}, // not a plain decimal
		{"5", "6", false},
	}
	for _, c := range cases {
		if got := exactOfLossyNumber(c.text, c.stored); got != c.want {
			t.Errorf("exactOfLossyNumber(%q, %v) = %v, want %v", c.text, c.stored, got, c.want)
		}
	}
}
