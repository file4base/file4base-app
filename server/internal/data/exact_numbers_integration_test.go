package data_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/file4base/file4base-app/server/internal/data"
	"github.com/file4base/file4base-app/server/internal/dataio"
	"github.com/file4base/file4base-app/server/internal/dbal"
	"github.com/file4base/file4base-app/server/internal/schema"
	"github.com/file4base/file4base-app/server/internal/sourcetext"
	"github.com/file4base/file4base-app/server/internal/testdb"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

// A number past what a double holds exactly reads back, and is computed with,
// as it was written, on every engine: SQLite keeps its text beside the double
// its number column holds.
func TestNumbersPastADoubleStayExact(t *testing.T) {
	driver, err := dbal.Connect(dbal.DriverConfig{
		EngineType: testdb.Engine(),
		DSN:        testdb.DevDSN(),
	})
	if err != nil {
		testdb.Unavailable(t, "database not available:", err)
		return
	}
	defer driver.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := driver.Ping(ctx); err != nil {
		testdb.Unavailable(t, "database ping failed:", err)
		return
	}

	schemaSvc := schema.NewService(driver)
	require.NoError(t, schemaSvc.EnsureSystemTables(ctx))
	dataSvc := data.NewService(driver)

	name := fmt.Sprintf("exact_numbers_%d", uniqueTestStamp())
	tbl, err := schemaSvc.CreateTable(ctx, "Exact Numbers", name)
	require.NoError(t, err)
	defer func() { _ = schemaSvc.DeleteTable(ctx, tbl.ID) }()

	add := func(field string, kind dbal.AgnosticFieldType, formula *string) {
		_, err := schemaSvc.AddColumn(ctx, tbl.ID, schema.ColumnMetadata{
			Name: field, DisplayName: field, FieldType: kind, IsNullable: true, CalculationFormula: formula,
		})
		require.NoError(t, err)
	}
	add("balance", dbal.FieldTypeNumber, nil)
	add("note", dbal.FieldTypeText, nil)
	add("rounded", dbal.FieldTypeCalculation, calcJSON(`Round ( balance ; 2 )`, "Number"))
	add("plus_one", dbal.FieldTypeCalculation, calcJSON(`rounded + 1`, "Number"))
	add("less", dbal.FieldTypeCalculation, unstoredCalcJSON(`balance - 100000000000000000000`, "Number"))

	// What the record shows: its original text when it has one.
	shown := func(id, field string) string {
		t.Helper()
		row, err := dataSvc.GetRow(ctx, name, id)
		require.NoError(t, err)
		rows := []map[string]interface{}{row}
		require.NoError(t, dataSvc.AttachSourceText(ctx, name, rows))
		if texts, ok := rows[0][sourcetext.Key].(map[string]string); ok {
			if text, kept := texts[field]; kept {
				return text
			}
		}
		return fmt.Sprint(rows[0][field])
	}
	// The number as written: MariaDB's DECIMAL(65,10) keeps the number,
	// not the scale it was written with (9007199254740993.0 reads back
	// 9007199254740993).
	sameNumber := func(want, got, msg string) {
		t.Helper()
		if testdb.Engine() != dbal.EngineMariaDB {
			require.Equal(t, want, got, msg)
			return
		}
		w, err := decimal.NewFromString(want)
		require.NoError(t, err)
		g, err := decimal.NewFromString(got)
		require.NoError(t, err, msg)
		require.True(t, w.Equal(g), "%s: want %s, got %s", msg, want, got)
	}

	const big = "123456789012345678901234567890"
	row, err := dataSvc.InsertRow(ctx, name, map[string]interface{}{"balance": big})
	require.NoError(t, err)
	id := row["id"].(string)
	require.Equal(t, big, shown(id, "balance"), "a created record")
	require.Equal(t, big, shown(id, "rounded"), "a calculation computed on create")
	require.Equal(t, "123456789012345678901234567891", shown(id, "plus_one"), "a calculation of a calculation")
	require.Equal(t, "123456788912345678901234567890", shown(id, "less"), "an unstored calculation")

	const other = "987654321098765432109876543210.5"
	_, err = dataSvc.UpdateRow(ctx, name, id, map[string]interface{}{"balance": other})
	require.NoError(t, err)
	require.Equal(t, other, shown(id, "balance"), "an updated field")
	require.Equal(t, other, shown(id, "rounded"), "a calculation recomputed by the update")

	_, err = dataSvc.UpdateRow(ctx, name, id, map[string]interface{}{"note": "unrelated"})
	require.NoError(t, err)
	require.Equal(t, other, shown(id, "rounded"), "a calculation recomputed from the stored number")

	_, err = dataSvc.RecalculateTable(ctx, name)
	require.NoError(t, err)
	require.Equal(t, other, shown(id, "rounded"), "a calculation recomputed for the whole table")

	_, err = dataSvc.UpdateRow(ctx, name, id, map[string]interface{}{"balance": 12.5})
	require.NoError(t, err)
	require.Equal(t, "12.5", shown(id, "balance"), "a number a double holds keeps no text")
	require.Equal(t, "12.5", shown(id, "rounded"))
	require.Equal(t, "13.5", shown(id, "plus_one"), "computed from the new result, not the text of the old one")

	// Written as PostgreSQL gives it back.
	for written, want := range map[string]string{
		"+100000000000000000001":  "100000000000000000001",
		"9007199254740993.0":      "9007199254740993.0",
		"00012345678901234567.50": "12345678901234567.50",
	} {
		_, err = dataSvc.UpdateRow(ctx, name, id, map[string]interface{}{"balance": written})
		require.NoError(t, err)
		sameNumber(want, shown(id, "balance"), written)
	}

	// Written with an exponent: SQLite keeps 9007199254740992.
	_, err = dataSvc.UpdateRow(ctx, name, id, map[string]interface{}{"balance": "9.007199254740993e15"})
	require.NoError(t, err)
	require.Equal(t, "9007199254740993", shown(id, "balance"))
	require.Equal(t, "9007199254740994", shown(id, "plus_one"), "computed from the exact number")

	// A whole double SQLite keeps as the integer 1000000000000000128.
	_, err = dataSvc.UpdateRow(ctx, name, id, map[string]interface{}{"balance": "1000000000000000100.0"})
	require.NoError(t, err)
	sameNumber("1000000000000000100.0", shown(id, "balance"), "a whole number written with a decimal")
	require.Equal(t, "1000000000000000101", shown(id, "plus_one"))

	// Duplicate Record copies the number, not the double.
	_, err = dataSvc.UpdateRow(ctx, name, id, map[string]interface{}{"balance": big})
	require.NoError(t, err)
	dup, err := dataSvc.DuplicateRow(ctx, name, id)
	require.NoError(t, err)
	dupID := fmt.Sprint(dup["id"])
	require.Equal(t, big, shown(dupID, "balance"), "a duplicated record")
	require.Equal(t, "123456789012345678901234567891", shown(dupID, "plus_one"))

	// A text kept beside a number that is not its rounding, as an import in
	// another locale keeps "7.125" beside 7125, is no input of a formula.
	if testdb.Engine() == dbal.EngineSQLite {
		_, err = dataSvc.UpdateRow(ctx, name, id, map[string]interface{}{"balance": 7125})
		require.NoError(t, err)
		require.NoError(t, sourcetext.Put(ctx, driver.DB(), driver.Dialect(), name, id, map[string]string{"balance": "7.125"}))
		_, err = dataSvc.RecalculateTable(ctx, name)
		require.NoError(t, err)
		require.Equal(t, "7126", shown(id, "plus_one"))
		require.Equal(t, "-99999999999999992875", shown(id, "less"))
	}

	report, err := dataSvc.ImportRecords(ctx, name, &dataio.Table{
		Columns: []string{"Note", "Balance"},
		Rows:    [][]string{{"imported", big}},
	}, data.ImportOptions{
		Action:   data.ImportAdd,
		Mappings: []data.ImportMapping{{Column: 0, Field: "note"}, {Column: 1, Field: "balance"}},
	})
	require.NoError(t, err)
	require.Equal(t, 1, report.Added)
	rows, err := dataSvc.ListRows(ctx, name, data.QueryOptions{})
	require.NoError(t, err)
	imported := ""
	for _, r := range rows {
		if r["note"] == "imported" {
			imported, _ = r["id"].(string)
		}
	}
	require.NotEmpty(t, imported)
	require.Equal(t, big, shown(imported, "balance"), "an imported record")
	require.Equal(t, big, shown(imported, "rounded"), "a calculation computed on import")
}
