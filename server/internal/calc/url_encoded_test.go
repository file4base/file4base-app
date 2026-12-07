package calc_test

import (
	"testing"

	"github.com/file4base/file4base-app/server/internal/calc"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGetAsURLEncoded(t *testing.T) {
	cases := []struct {
		expr string
		rec  calc.Record
		want string
	}{
		{
			expr: `"https://example.org/sites/" & GetAsURLEncoded ( Site )`,
			rec:  calc.Record{"Site": "Saint-Malo & Co / 2026"},
			want: "https://example.org/sites/Saint%2DMalo%20%26%20Co%20%2F%202026",
		},
		{
			expr: `GetAsURLEncoded ( "café" )`,
			want: "caf%C3%A9",
		},
		{
			expr: `GetAsURLEncoded ( 42 )`,
			want: "42",
		},
		{
			expr: `GetAsURLEncoded ( "" )`,
			want: "",
		},
	}
	for _, tc := range cases {
		expr, err := calc.Parse(tc.expr)
		require.NoError(t, err, tc.expr)
		val, err := calc.EvaluateWith(expr, &calc.RecordContext{Record: tc.rec}, calc.ResultText)
		require.NoError(t, err, tc.expr)
		if tc.want == "" {
			assert.True(t, val == nil || val == "", "expr %s got %#v", tc.expr, val)
		} else {
			assert.Equal(t, tc.want, val, tc.expr)
		}
	}
}
