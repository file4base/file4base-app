package calc

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEval_BoundedTextGrowth(t *testing.T) {
	cases := []struct {
		name    string
		formula string
		fields  Record
	}{
		{
			name:    "while_string_doubling",
			formula: `While ( [ s = "a" ; i = 0 ] ; i < 30 ; [ s = s & s ; i = i + 1 ] ; s )`,
		},
		{
			name: "substitute_explosion",
			formula: `Substitute ( big ; "a" ; "` +
				func() string {
					b := make([]byte, 2000)
					for i := range b {
						b[i] = 'x'
					}
					return string(b)
				}() + `" )`,
			fields: Record{
				"big": func() string {
					b := make([]byte, 10000)
					for i := range b {
						b[i] = 'a'
					}
					return string(b)
				}(),
			},
		},
		{
			name:    "concat_overflow",
			formula: `Concat ( a ; b )`,
			fields: Record{
				"a": string(make([]byte, (maxTextBytes/2)+1024)),
				"b": string(make([]byte, (maxTextBytes/2)+1024)),
			},
		},
		{
			name:    "replace_overflow",
			formula: `Replace ( a ; 1 ; 0 ; b )`,
			fields: Record{
				"a": string(make([]byte, (maxTextBytes/2)+1024)),
				"b": string(make([]byte, (maxTextBytes/2)+1024)),
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			expr, err := Parse(tc.formula)
			require.NoError(t, err)
			_, err = EvaluateValue(expr, &RecordContext{Record: tc.fields})
			require.Error(t, err)
			assert.Contains(t, err.Error(), "exceeds maximum length")
		})
	}
}

func TestEval_BoundedPowerAndExp(t *testing.T) {
	t.Run("huge_integer_power_rejected", func(t *testing.T) {
		expr, err := Parse(`9999999999 ^ 10000`)
		require.NoError(t, err)
		_, err = EvaluateValue(expr, &RecordContext{})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "too large")
	})

	t.Run("fractional_high_exponent_falls_back_to_precision", func(t *testing.T) {
		expr, err := Parse(`1.0000000000000001 ^ 10000`)
		require.NoError(t, err)
		val, err := EvaluateValue(expr, &RecordContext{})
		require.NoError(t, err)
		assert.Contains(t, val.Text(nil), "1.000000000001")
	})

	t.Run("large_exp_rejected", func(t *testing.T) {
		expr, err := Parse(`Exp ( 100000 )`)
		require.NoError(t, err)
		_, err = EvaluateValue(expr, &RecordContext{})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "Exp has no answer")

		expr2, err := Parse(`Exp ( 2001 )`)
		require.NoError(t, err)
		_, err = EvaluateValue(expr2, &RecordContext{})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "Exp has no answer")
	})

	t.Run("large_negative_exp_underflows_to_zero", func(t *testing.T) {
		expr, err := Parse(`Exp ( -50000 )`)
		require.NoError(t, err)
		val, err := EvaluateValue(expr, &RecordContext{})
		require.NoError(t, err)
		assert.Equal(t, "0", val.Text(nil))
	})
}
