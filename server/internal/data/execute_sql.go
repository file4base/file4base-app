package data

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/file4base/file4base-app/server/internal/calc"
	"github.com/file4base/file4base-app/server/internal/dbal"
	"github.com/file4base/file4base-app/server/internal/fmsql"
	"github.com/shopspring/decimal"
)

// ExecuteSQL: FileMaker's ExecuteSQL function, run where the formula is
// computed, on the server, as the account the service reads as.
//
// The query is parsed and translated by fmsql into a statement of the
// solution's database, built from the solution's names alone, with every
// value bound as a parameter. It reads the table occurrences of this
// solution, each table only if the account may read it, as a related field
// is read (checkRead): a table it may not read answers "?", never its data.
// It ignores the relationships graph, as FileMaker's does.

// The bounds of one query.
const (
	// maxSQLRows is the most rows a query may answer: one answering more
	// is refused rather than read whole into memory.
	maxSQLRows = 10000
	// maxSQLBytes is the most text the values of an answer may hold.
	maxSQLBytes = 16 << 20
	// sqlTimeout stops a query, from reading its tables' fields, that runs
	// longer.
	sqlTimeout = 5 * time.Second
)

// ExecuteSQL implements calc.SQL.
func (c *unstoredContext) ExecuteSQL(query string, args []calc.SQLArgument) ([][]string, error) {
	return c.reader.executeSQL(c.ctx, query, args)
}

func (r *relatedReader) executeSQL(ctx context.Context, query string, args []calc.SQLArgument) ([][]string, error) {
	ctx, cancel := context.WithTimeout(ctx, sqlTimeout)
	defer cancel()
	stmt, err := fmsql.Parse(query)
	if err != nil {
		return nil, err
	}
	values := make([]fmsql.Value, len(args))
	for i, a := range args {
		v, ok := fmsql.Argument(sqlArgumentKind(a.Kind), a.Text)
		if !ok {
			return nil, fmt.Errorf("argument %d (%q) is not a %s SQL can read", i+1, a.Text, a.Kind)
		}
		values[i] = v
	}
	if ctx.Err() != nil {
		return nil, sqlRunError(ctx, ctx.Err())
	}
	dialect := r.s.driver.Dialect()
	cat := &sqlCatalog{r: r, ctx: ctx}
	q, err := fmsql.Translate(stmt, cat, dialect, values, fmsql.Options{MaxRows: maxSQLRows})
	if ctx.Err() != nil {
		return nil, sqlRunError(ctx, ctx.Err())
	}
	if err != nil {
		return nil, err
	}

	if cat.usesFileMakerFields {
		cteSQL, cteArgs, cerr := cat.fileMakerFieldsCTE(dialect)
		if cerr != nil {
			return nil, sqlRunError(ctx, cerr)
		}
		mainSQL := q.SQL
		if len(cteArgs) > 0 {
			mainSQL = shiftPostgresPlaceholders(mainSQL, len(cteArgs))
		}
		q.SQL = cteSQL + " " + mainSQL
		q.Args = append(cteArgs, q.Args...)
	} else if dialect.Engine() == dbal.EngineSQLite {
		if sumOut, handled, err := r.tryExactSQLiteSum(ctx, stmt, cat, dialect, values); handled || err != nil {
			return sumOut, err
		}
	}

	statement := q.SQL
	rows, err := r.s.driver.DB().QueryContext(ctx, statement, q.Args...)
	if err != nil {
		return nil, sqlRunError(ctx, err)
	}
	defer rows.Close()
	var out [][]string
	size := 0
	raw := make([]any, len(q.Columns))
	ptrs := make([]any, len(raw))
	for i := range raw {
		ptrs[i] = &raw[i]
	}
	for rows.Next() {
		if len(out) == maxSQLRows {
			return nil, fmt.Errorf("the query answers more than %d rows; ask for fewer with WHERE or FETCH FIRST", maxSQLRows)
		}
		if err := rows.Scan(ptrs...); err != nil {
			return nil, sqlRunError(ctx, err)
		}
		row := make([]string, len(raw))
		for i, v := range raw {
			if f, ok := v.(float64); ok && dialect.Engine() != dbal.EngineSQLite {
				// Only SQLite holds a REAL to 15 digits. The other engines
				// hand back the value they hold, in its shortest exact form.
				v = strconv.FormatFloat(f, 'g', -1, 64)
			}
			text, err := fmsql.Format(q.Columns[i], v)
			if err != nil {
				return nil, fmt.Errorf("column %d of the answer cannot be read: %w", i+1, err)
			}
			row[i] = text
			if size += len(text) + 1; size > maxSQLBytes {
				return nil, fmt.Errorf("the answer is longer than %d MB; ask for fewer rows or columns", maxSQLBytes>>20)
			}
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, sqlRunError(ctx, err)
	}
	return out, nil
}

// sqlRunError says why the database did not answer.
func sqlRunError(ctx context.Context, err error) error {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return fmt.Errorf("the query ran longer than %s and was stopped", sqlTimeout)
	}
	return fmt.Errorf("the query could not be run: %v", err)
}

func sqlArgumentKind(kind string) fmsql.Kind {
	switch kind {
	case "text":
		return fmsql.KindText
	case "number":
		return fmsql.KindNumber
	case "date":
		return fmsql.KindDate
	case "time":
		return fmsql.KindTime
	case "timestamp":
		return fmsql.KindTimestamp
	}
	return fmsql.KindNull
}

// sqlCatalog is the table occurrences of the solution a reader reads, as a
// query names them.
type sqlCatalog struct {
	r                   *relatedReader
	ctx                 context.Context
	usesFileMakerFields bool
}

// errSQLExternal refuses an occurrence of another solution's table.
var errSQLExternal = errors.New("it is an occurrence of a table of another solution, which ExecuteSQL does not read")

const virtualFileMakerFields = "FileMaker_Fields"

func (c *sqlCatalog) Occurrence(name string) (*fmsql.Table, error) {
	if strings.EqualFold(strings.TrimSpace(name), virtualFileMakerFields) {
		c.usesFileMakerFields = true
		return fileMakerFieldsTableSchema(), nil
	}
	graph, err := c.r.occurrenceGraph(c.ctx)
	if err != nil {
		return nil, err
	}
	o, ok := graph.byName[strings.ToLower(strings.TrimSpace(name))]
	if !ok {
		return nil, nil
	}
	if o.external != nil {
		return nil, errSQLExternal
	}
	if err := c.r.checkRead(c.ctx, o.table); err != nil {
		if errors.Is(err, ErrNoAccess) {
			return nil, fmt.Errorf("this account may not read it (%v)", ErrNoAccess)
		}
		return nil, err
	}
	return c.r.sqlTable(c.ctx, o.table)
}

func fileMakerFieldsTableSchema() *fmsql.Table {
	return &fmsql.Table{
		Name: virtualFileMakerFields,
		Fields: []fmsql.Field{
			{Name: "tablename", DisplayName: "TableName", Type: dbal.FieldTypeText},
			{Name: "fieldname", DisplayName: "FieldName", Type: dbal.FieldTypeText},
			{Name: "fieldtype", DisplayName: "FieldType", Type: dbal.FieldTypeText},
			{Name: "fieldclass", DisplayName: "FieldClass", Type: dbal.FieldTypeText},
			{Name: "fieldreps", DisplayName: "FieldReps", Type: dbal.FieldTypeNumber},
			{Name: "modcount", DisplayName: "ModCount", Type: dbal.FieldTypeNumber},
		},
	}
}

func (c *sqlCatalog) fileMakerFieldsCTE(dialect dbal.Dialect) (string, []any, error) {
	graph, err := c.r.occurrenceGraph(c.ctx)
	if err != nil {
		return "", nil, err
	}
	type fmFieldRow struct {
		tableName  string
		fieldName  string
		fieldType  string
		fieldClass string
		reps       int
	}
	occNames := make([]string, 0, len(graph.byName))
	for _, o := range graph.byName {
		if o.external != nil || o.table == "" {
			continue
		}
		if err := c.r.checkRead(c.ctx, o.table); err != nil {
			continue
		}
		occNames = append(occNames, o.name)
	}
	sort.Strings(occNames)

	var entries []fmFieldRow
	for _, occName := range occNames {
		o := graph.byName[strings.ToLower(occName)]
		hidden, err := c.r.hiddenIn(c.ctx, o.table)
		if err != nil {
			return "", nil, err
		}
		q := `SELECT c.name, c.display_name, c.field_type, COALESCE(c.max_repetitions, 1)
			FROM sys_columns c JOIN sys_tables t ON t.id = c.table_id
			WHERE t.name = ` + dialect.Placeholder(1) + ` AND COALESCE(c.is_primary_key, FALSE) = FALSE ORDER BY c.created_at ASC`
		rows, err := c.r.s.driver.DB().QueryContext(c.ctx, q, o.table)
		if err != nil {
			return "", nil, err
		}
		for rows.Next() {
			var name, display, ftype string
			var reps int
			if scanErr := rows.Scan(&name, &display, &ftype, &reps); scanErr != nil {
				rows.Close()
				return "", nil, scanErr
			}
			if hidden[strings.ToLower(name)] {
				continue
			}
			disp := display
			if disp == "" {
				disp = name
			}
			cls := "Normal"
			switch dbal.AgnosticFieldType(ftype) {
			case dbal.FieldTypeCalculation:
				cls = "Calculated"
			case dbal.FieldTypeSummary:
				cls = "Summary"
			}
			if reps < 1 {
				reps = 1
			}
			entries = append(entries, fmFieldRow{
				tableName:  o.name,
				fieldName:  disp,
				fieldType:  strings.ToLower(ftype),
				fieldClass: cls,
				reps:       reps,
			})
		}
		if rerr := rows.Err(); rerr != nil {
			rows.Close()
			return "", nil, rerr
		}
		rows.Close()
	}

	colNames := `("tablename", "fieldname", "fieldtype", "fieldclass", "fieldreps", "modcount")`
	if len(entries) == 0 {
		return `WITH "FileMaker_Fields" ` + colNames + ` AS (SELECT CAST('' AS TEXT), CAST('' AS TEXT), CAST('' AS TEXT), CAST('' AS TEXT), 0, 0 WHERE 1=0)`, nil, nil
	}
	var sb strings.Builder
	sb.WriteString(`WITH "FileMaker_Fields" `)
	sb.WriteString(colNames)
	sb.WriteString(` AS (`)
	args := make([]any, 0, len(entries)*2)
	for i, e := range entries {
		if i > 0 {
			sb.WriteString(` UNION ALL `)
		}
		p1 := dialect.Placeholder(len(args) + 1)
		p2 := dialect.Placeholder(len(args) + 2)
		args = append(args, e.tableName, e.fieldName)
		sb.WriteString(`SELECT CAST(` + p1 + ` AS TEXT), CAST(` + p2 + ` AS TEXT), '` + e.fieldType + `', '` + e.fieldClass + `', ` + strconv.Itoa(e.reps) + `, 0`)
	}
	sb.WriteString(`)`)
	return sb.String(), args, nil
}

var pgPlaceholderRe = regexp.MustCompile(`\$(\d+)`)

func shiftPostgresPlaceholders(sqlStr string, offset int) string {
	return pgPlaceholderRe.ReplaceAllStringFunc(sqlStr, func(m string) string {
		n, err := strconv.Atoi(m[1:])
		if err != nil {
			return m
		}
		return "$" + strconv.Itoa(n+offset)
	})
}

func (r *relatedReader) tryExactSQLiteSum(
	ctx context.Context, stmt *fmsql.Select, cat *sqlCatalog, dialect dbal.Dialect, values []fmsql.Value,
) ([][]string, bool, error) {
	if stmt == nil || stmt.Distinct || len(stmt.GroupBy) > 0 || stmt.Having != nil ||
		len(stmt.Items) != 1 || len(stmt.From) != 1 || len(stmt.From[0].Joins) > 0 ||
		stmt.Offset != nil || stmt.Fetch != nil {
		return nil, false, nil
	}
	call, ok := stmt.Items[0].Expr.(*fmsql.Call)
	if !ok || call.Name != "SUM" || call.Star || call.Distinct || len(call.Args) != 1 {
		return nil, false, nil
	}
	col, ok := call.Args[0].(*fmsql.Column)
	if !ok {
		return nil, false, nil
	}
	occName := stmt.From[0].Table.Name
	graph, err := r.occurrenceGraph(ctx)
	if err != nil {
		return nil, false, nil
	}
	o, ok := graph.byName[strings.ToLower(strings.TrimSpace(occName))]
	if !ok || o.external != nil || o.table == "" {
		return nil, false, nil
	}
	tbl, err := r.sqlTable(ctx, o.table)
	if err != nil {
		return nil, false, nil
	}
	texts := r.tableNumberTexts(ctx, r.s, o.table)
	if len(texts) == 0 {
		return nil, false, nil
	}
	matchedFields, ok := tbl.FieldByName(col.Name)
	if !ok || len(matchedFields) != 1 || matchedFields[0].Type != dbal.FieldTypeNumber || matchedFields[0].Unreadable != "" {
		return nil, false, nil
	}
	targetColName := matchedFields[0].Name
	resolvedStmt, err := fmsql.Translate(stmt, cat, dialect, values, fmsql.Options{MaxRows: maxSQLRows})
	if err != nil {
		return nil, false, nil
	}
	_ = resolvedStmt

	rowStmt := &fmsql.Select{
		Items: []fmsql.SelectItem{
			{Expr: &fmsql.Column{Name: "id"}},
			{Expr: col},
		},
		From:   stmt.From,
		Where:  stmt.Where,
		Params: stmt.Params,
	}
	rq, err := fmsql.Translate(rowStmt, cat, dialect, values, fmsql.Options{MaxRows: maxSQLRows})
	if err != nil {
		return nil, false, nil
	}
	rows, err := r.s.driver.DB().QueryContext(ctx, rq.SQL, rq.Args...)
	if err != nil {
		return nil, true, sqlRunError(ctx, err)
	}
	defer rows.Close()

	sum := decimal.Zero
	anyVal := false
	for rows.Next() {
		var rowID, val any
		if err := rows.Scan(&rowID, &val); err != nil {
			return nil, true, sqlRunError(ctx, err)
		}
		if val == nil {
			continue
		}
		idStr := fmt.Sprint(rowID)
		if txt, has := texts[idStr][targetColName]; has && strings.TrimSpace(txt) != "" && dbal.RoundingOf(dbal.EngineSQLite, txt, val) {
			if d, derr := decimal.NewFromString(strings.TrimSpace(txt)); derr == nil {
				sum = sum.Add(d)
				anyVal = true
				continue
			}
		}
		formatted, ferr := fmsql.Format(fmsql.KindNumber, val)
		if ferr == nil && strings.TrimSpace(formatted) != "" {
			if d, derr := decimal.NewFromString(strings.TrimSpace(formatted)); derr == nil {
				sum = sum.Add(d)
				anyVal = true
			}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, true, sqlRunError(ctx, err)
	}
	if !anyVal {
		return [][]string{{""}}, true, nil
	}
	return [][]string{{trimSQLDecimalString(sum.String())}}, true, nil
}

func trimSQLDecimalString(s string) string {
	if strings.Contains(s, ".") {
		s = strings.TrimRight(s, "0")
		s = strings.TrimRight(s, ".")
	}
	return s
}

// sqlTable is a table's fields as a query reads them, read once per request.
func (r *relatedReader) sqlTable(ctx context.Context, tableName string) (*fmsql.Table, error) {
	if t, ok := r.sqlTables[tableName]; ok {
		return t, nil
	}
	hidden, err := r.hiddenIn(ctx, tableName)
	if err != nil {
		return nil, err
	}
	dialect := r.s.driver.Dialect()
	q := `SELECT c.name, c.display_name, c.field_type, c.calculation_formula, COALESCE(c.is_primary_key, FALSE)
		FROM sys_columns c JOIN sys_tables t ON t.id = c.table_id
		WHERE t.name = ` + dialect.Placeholder(1) + ` ORDER BY c.created_at ASC`
	rows, err := r.s.driver.DB().QueryContext(ctx, q, tableName)
	if err != nil {
		return nil, fmt.Errorf("failed reading the fields of %s: %w", tableName, err)
	}
	defer rows.Close()
	table := &fmsql.Table{Name: tableName}
	for rows.Next() {
		var name, display, fieldType string
		var formula *string
		var key bool
		if err := rows.Scan(&name, &display, &fieldType, &formula, &key); err != nil {
			return nil, err
		}
		f := fmsql.Field{Name: name, DisplayName: display, Key: key,
			Type: StorageType(dbal.AgnosticFieldType(fieldType), formula)}
		switch {
		case hidden[strings.ToLower(name)]:
			f.Unreadable = fmt.Sprintf("this account may not read it (%v)", ErrNoAccess)
		case dbal.AgnosticFieldType(fieldType) == dbal.FieldTypeCalculation && formula != nil &&
			!ReadStoredCalculation(*formula).IsStored():
			f.Unreadable = "it is an unstored calculation, computed only when a record is shown"
		case f.Type == dbal.FieldTypeSummary:
			f.Unreadable = "it is a summary field"
		case f.Type == dbal.FieldTypeContainer, f.Type == FieldTypeContainerResult:
			f.Unreadable = "it is a container field"
			f.NullCheckOnly = true
		}
		table.Fields = append(table.Fields, f)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if r.sqlTables == nil {
		r.sqlTables = map[string]*fmsql.Table{}
	}
	r.sqlTables[tableName] = table
	return table, nil
}
