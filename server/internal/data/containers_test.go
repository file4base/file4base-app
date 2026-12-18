package data

import (
	"context"
	"database/sql"
	"testing"

	"github.com/file4base/file4base-app/server/internal/calc"
	"github.com/file4base/file4base-app/server/internal/dbal"
	"github.com/file4base/file4base-app/server/internal/sourcetext"
	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite"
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

func TestAttachFormulaSourceTexts_TimestampOnPostgres(t *testing.T) {
	ctx := context.Background()
	db, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	defer db.Close()

	pgDialect, err := dbal.NewDialect(dbal.EnginePostgres)
	require.NoError(t, err)
	require.NoError(t, sourcetext.Ensure(ctx, db))
	require.NoError(t, sourcetext.Put(ctx, db, pgDialect, "Customers", "1", map[string]string{
		"gTime":      "25:30:15",
		"gTimestamp": "12/31/1999 11:59:59.5 PM",
	}))

	rowWithTS := map[string]interface{}{"id": "1"}
	tsFields := fieldSet{"gTime": dbal.FieldTypeTimestamp, "gTimestamp": dbal.FieldTypeTimestamp}
	detach, err := attachFormulaSourceTexts(ctx, db, pgDialect, "Customers", tsFields, []map[string]interface{}{rowWithTS})
	require.NoError(t, err)
	texts, ok := rowWithTS[sourcetext.Key].(map[string]string)
	require.True(t, ok)
	require.Equal(t, "25:30:15", texts["gTime"])
	require.Equal(t, "12/31/1999 11:59:59.5 PM", texts["gTimestamp"])
	detach()
	_, stillPresent := rowWithTS[sourcetext.Key]
	require.False(t, stillPresent)

	// Without Timestamp fields on PostgreSQL, attachFormulaSourceTexts is a no-op.
	rowNoTS := map[string]interface{}{"id": "1"}
	noTSFields := fieldSet{"name": dbal.FieldTypeText, "amount": dbal.FieldTypeNumber}
	detachNoOp, err := attachFormulaSourceTexts(ctx, db, pgDialect, "Customers", noTSFields, []map[string]interface{}{rowNoTS})
	require.NoError(t, err)
	_, attached := rowNoTS[sourcetext.Key]
	require.False(t, attached)
	detachNoOp()
}
