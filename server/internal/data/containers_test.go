package data

import (
	"testing"

	"github.com/file4base/file4base-app/server/internal/calc"
	"github.com/stretchr/testify/require"
)

func TestParseSourceTemporal(t *testing.T) {
	numExpr, err := calc.Parse("GetAsNumber(ts)")
	require.NoError(t, err)

	durVal, ok := parseSourceTemporal("25:30:15")
	require.True(t, ok)
	v, ok := durVal.(calc.Value)
	require.True(t, ok)
	require.Equal(t, "25:30:15", v.Text(nil))
	durNum, err := calc.EvaluateValue(numExpr, &calc.RecordContext{Record: calc.Record{"ts": durVal}})
	require.NoError(t, err)
	require.Equal(t, "91815", durNum.Text(nil))

	negDurVal, ok := parseSourceTemporal("-01:02:03.5")
	require.True(t, ok)
	nv, ok := negDurVal.(calc.Value)
	require.True(t, ok)
	require.Equal(t, "-01:02:03.5", nv.Text(nil))
	negNum, err := calc.EvaluateValue(numExpr, &calc.RecordContext{Record: calc.Record{"ts": negDurVal}})
	require.NoError(t, err)
	require.Equal(t, "-3723.5", negNum.Text(nil))

	tsVal, ok := parseSourceTemporal("12/31/1999 11:59:59.5 PM")
	require.True(t, ok)
	n, err := calc.EvaluateValue(numExpr, &calc.RecordContext{Record: calc.Record{"ts": tsVal}})
	require.NoError(t, err)
	require.Equal(t, "63082281599.5", n.Text(nil))

	isoVal, ok := parseSourceTemporal("1999-12-31 23:59:59.5")
	require.True(t, ok)
	nISO, err := calc.EvaluateValue(numExpr, &calc.RecordContext{Record: calc.Record{"ts": isoVal}})
	require.NoError(t, err)
	require.Equal(t, "63082281599.5", nISO.Text(nil))

	_, ok = parseSourceTemporal("not a timestamp")
	require.False(t, ok)
}
