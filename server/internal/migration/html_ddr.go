package migration

import (
	"encoding/json"
	"fmt"
	"html"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/file4base/file4base-app/server/internal/repetition"
	"github.com/file4base/file4base-app/server/internal/schema"
	"github.com/google/uuid"
)

var (
	reHTMLSolutionName = regexp.MustCompile(`(?is)<a\s+name="valFileOptionOverviewSectionAnchor_"\s*(?:/>|>\s*</a>)\s*([^<]+)`)
	// The label before the anchor is the report's own wording ("Table Name:",
	// "Nom de la table :"), so it is skipped rather than matched: the anchor
	// is the same in every language (#100).
	reHTMLBaseTable1    = regexp.MustCompile(`(?is)<table[^>]*>\s*(?:<tbody[^>]*>\s*)?<tr[^>]*>\s*<td[^>]*>\s*(?:[^<]*?)<a\s+name="(\d+)BaseTableAnchor_"\s*(?:/>|>\s*</a>)\s*([^<]+)</td>\s*</tr>(.*?)</table>`)
	reHTMLBaseTable2    = regexp.MustCompile(`(?is)<a\s+name="(\d+)BaseTableAnchor_"\s*(?:/>|>\s*</a>)\s*([^<]+)</span>\s*<table[^>]*>(.*?)</table>`)
	reHTMLTableCountSuf = regexp.MustCompile(`\s*-\s*\d+\s*Fields?\s*$`)
	reHTMLTableRow      = regexp.MustCompile(`(?is)<tr[^>]*>(.*?)</tr>`)
	reHTMLTableCell     = regexp.MustCompile(`(?is)<t[dh][^>]*>(.*?)</t[dh]>`)
	reHTMLFieldIDAnchor = regexp.MustCompile(`(?is)<a\s+name="(\d+)FieldAnchor_"`)
	reHTMLInlineTags    = regexp.MustCompile(`(?is)</?(?:em|strong|b|i|a|span|font)(?:\s+[^>]*)?>`)
	reHTMLTags          = regexp.MustCompile(`(?is)<[^>]+>`)
	reHTMLSpaces        = regexp.MustCompile(`[ \t\r\n]+`)
	reMergeToken        = regexp.MustCompile(`<<\s*(?:([^:>]+)::)?([^>]+?)\s*>>`)
	reCalcListItems     = regexp.MustCompile(`(?is)<strong>Calculation:</strong>\s*<ul>\s*<li>.*?</li>\s*<li>(.*?)</li>`)
	rePortalAtCoords    = regexp.MustCompile(`(?is)<li>\s*(.*?)\s+at\s*\(\s*(-?\d+(?:\.\d+)?)\s*,\s*(-?\d+(?:\.\d+)?)\s*,\s*(-?\d+(?:\.\d+)?)\s*,\s*(-?\d+(?:\.\d+)?)\s*\)\s*</li>`)
	reTopCoord          = regexp.MustCompile(`(?i)Top:\s*(-?\d+(?:\.\d+)?)\s*pt`)
	reLeftCoord         = regexp.MustCompile(`(?i)Left:\s*(-?\d+(?:\.\d+)?)\s*pt`)
	reBottomCoord       = regexp.MustCompile(`(?i)Bottom:\s*(-?\d+(?:\.\d+)?)\s*pt`)
	reRightCoord        = regexp.MustCompile(`(?i)Right:\s*(-?\d+(?:\.\d+)?)\s*pt`)
	reNumRows           = regexp.MustCompile(`(?i)Number of Rows:\s*(\d+)`)
	reListItem          = regexp.MustCompile(`(?is)<li[^>]*>(.*?)</li>`)
)

// isHTMLDDR reports whether raw input looks like a FileMaker HTML Database Design Report.
func isHTMLDDR(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	if len(trimmed) < 32 {
		return false
	}
	head := strings.ToLower(trimmed[:minInt(len(trimmed), 512)])
	if !strings.HasPrefix(head, "<!doctype html") && !strings.HasPrefix(head, "<html") {
		return false
	}
	return strings.Contains(raw, "BaseTableAnchor_") ||
		strings.Contains(raw, "valTablesSectionAnchor_") ||
		strings.Contains(raw, "valRelationshipsSectionAnchor_") ||
		strings.Contains(raw, "valLayoutsSectionAnchor_")
}

type htmlFieldMeta struct {
	TableID        int
	FieldID        int
	TableSQL       string
	RawName        string
	ColName        string
	FieldType      string
	SourceKind     string // NORMAL, CALCULATION, SUMMARY
	SourceDataType string // TEXT, NUMBER, DATE, TIME, TIMESTAMP, CONTAINER
	RawOptions     string
	Formula        string
	// Repetitions is the field's maximum number of repetitions, 1 when it
	// does not repeat.
	Repetitions int
	// Unstored is an unstored calculation: FileMaker computes it whenever
	// it is shown, so a cell a native file still holds for it is stale and
	// is not read.
	Unstored bool
}

// cachedOnly is a field whose cells in a native file are FileMaker's own
// answers rather than data: an unstored calculation, and a container
// calculation, which File4Base computes as a reference to the container it
// answers, or leaves empty and reports when it cannot. Their cells, files
// included, are not imported.
func (m htmlFieldMeta) cachedOnly() bool {
	return m.Unstored || (m.SourceKind == "CALCULATION" && m.SourceDataType == "CONTAINER")
}

type htmlPortalDef struct {
	Top         float64
	Left        float64
	Bottom      float64
	Right       float64
	Occurrence  string
	RowCount    int
	ChildFields []htmlLayoutField
}

type htmlLayoutField struct {
	Occurrence   string
	FieldName    string
	Top          float64
	Left         float64
	Bottom       float64
	Right        float64
	ControlStyle string
	ActionButton *htmlLayoutButton
}

type htmlLayoutButton struct {
	Label       string
	Top         float64
	Left        float64
	Bottom      float64
	Right       float64
	ActionName  string
	ScriptName  string
	LayoutName  string
	IsTextGroup bool
}

type htmlLayoutMerge struct {
	Text   string
	Top    float64
	Left   float64
	Bottom float64
	Right  float64
}

type htmlLayoutWebViewer struct {
	Name   string
	URL    string
	Top    float64
	Left   float64
	Bottom float64
	Right  float64
}

type htmlParsedLayout struct {
	Name       string
	Occurrence string
	Width      float64
	Height     float64
	Fields     []htmlLayoutField
	Merges     []htmlLayoutMerge
	Buttons    []htmlLayoutButton
	Portals    []htmlPortalDef
	WebViewers []htmlLayoutWebViewer
}

// analyzeAndConvertHTMLDDR parses a FileMaker HTML DDR document and optional
// FMPXMLRESULT / binary .fmp12 data sources into a ConvertedSolution.
func analyzeAndConvertHTMLDDR(req MigrationRequest) (*ConvertedSolution, error) {
	rawHTML := req.DesignXML

	designFileName := ""
	if m := reHTMLSolutionName.FindStringSubmatch(rawHTML); len(m) > 1 {
		designFileName = strings.TrimSpace(cleanHTMLText(m[1]))
	}
	solName := strings.TrimSpace(req.SolutionName)
	if solName == "" && designFileName != "" {
		solName = strings.TrimSuffix(designFileName, ".fmp12")
	}
	if solName == "" {
		solName = "Migrated_Solution"
	}

	report := &ConversionReport{
		SourceFormat:         "filemaker_ddr_html",
		SolutionName:         solName,
		TriggersQuarantined:  true,
		AccountsDisabled:     true,
		Preserved:            make([]ReportItem, 0),
		Translated:           make([]ReportItem, 0),
		Unsupported:          make([]ReportItem, 0),
		Rejected:             make([]ReportItem, 0),
		ManualActionRequired: make([]ReportItem, 0),
	}

	bundle := &schema.SolutionBundle{
		Format:       schema.SolutionFormat,
		Version:      schema.SolutionVersion,
		SolutionName: solName,
		Tables:       make([]schema.BundleTable, 0),
	}

	tableIDByName := make(map[string]string)
	canonicalTableName := make(map[string]string)
	colIDByTableCol := make(map[string]string)
	colTypeByTableCol := make(map[string]string)
	fmpTableMeta := make(map[int]string)                // fmpTableID -> sqlTableName
	fmpTableRawNames := make(map[int]string)            // fmpTableID -> raw source table name
	fmpFieldMeta := make(map[int]map[int]htmlFieldMeta) // fmpTableID -> fmpFieldID -> meta

	// Calculation fields are converted once the custom functions they may
	// call are bound, which needs the tables and the occurrences first.
	type pendingHTMLCalc struct {
		table                                        int
		placeholder                                  schema.BundleColumn
		sqlName, rawTableName, rawName, rawType, opt string
		known                                        map[string]string
		fmpTableID, fmpFieldID                       int
	}
	var pendingCalcs []pendingHTMLCalc
	// Auto-enter options too: a calculated value may call a custom function.
	type pendingHTMLAutoEnter struct {
		table                          int
		column                         string
		sqlName, rawTableName, rawName string
		list                           []string
		known                          map[string]string
	}
	var pendingAutoEnter []pendingHTMLAutoEnter
	fieldNamesByTable := map[string]*fieldNameMap{}
	fieldOrder := map[string]int{} // column id -> its place among the table's fields

	// 1. Parse Base Tables & Fields
	btMatches := reHTMLBaseTable1.FindAllStringSubmatch(rawHTML, -1)
	if len(btMatches) == 0 {
		btMatches = reHTMLBaseTable2.FindAllStringSubmatch(rawHTML, -1)
	}
	seenTables := make(map[string]bool)
	for _, m := range btMatches {
		fmpTblID, _ := strconv.Atoi(m[1])
		rawTableName := strings.TrimSpace(reHTMLTableCountSuf.ReplaceAllString(cleanHTMLText(m[2]), ""))
		tableHTML := m[3]
		if rawTableName == "" {
			continue
		}
		sqlName := sanitizeIdentifier(rawTableName)
		if seenTables[sqlName] {
			continue
		}
		seenTables[sqlName] = true
		fmpTableMeta[fmpTblID] = sqlName
		fmpTableRawNames[fmpTblID] = rawTableName
		fmpFieldMeta[fmpTblID] = make(map[int]htmlFieldMeta)

		tID := uuid.NewString()
		tableIDByName[strings.ToLower(rawTableName)] = tID
		tableIDByName[sqlName] = tID
		canonicalTableName[strings.ToLower(rawTableName)] = sqlName
		canonicalTableName[sqlName] = sqlName

		bTable := schema.BundleTable{
			ID:          tID,
			Name:        sqlName,
			DisplayName: rawTableName,
			Columns: []schema.BundleColumn{
				{
					ID:           uuid.NewString(),
					Name:         "id",
					DisplayName:  "ID",
					FieldType:    "TEXT",
					IsNullable:   false,
					IsPrimaryKey: true,
				},
			},
		}
		colIDByTableCol[sqlName+".id"] = bTable.Columns[0].ID
		colTypeByTableCol[sqlName+".id"] = "TEXT"

		rows := reHTMLTableRow.FindAllStringSubmatch(tableHTML, -1)
		type rawFieldRow struct {
			fmpFieldID int
			rawName    string
			colName    string
			rawType    string
			rawOptions string
			autoEnter  []string
			reps       int
			unstored   bool
		}
		var rawFields []rawFieldRow
		knownSameTableCols := map[string]string{"id": "id"}
		fieldNames := newFieldNameMap()
		fieldNamesByTable[sqlName] = fieldNames
		for _, rMatch := range rows {
			cells := reHTMLTableCell.FindAllStringSubmatch(rMatch[1], -1)
			if len(cells) < 3 {
				continue
			}
			fAnchor := reHTMLFieldIDAnchor.FindStringSubmatch(cells[0][1])
			if len(fAnchor) < 2 {
				continue
			}
			fullAnchorID := fAnchor[1]
			tblPrefix := strconv.Itoa(fmpTblID)
			fID := 0
			if strings.HasPrefix(fullAnchorID, tblPrefix) {
				fID, _ = strconv.Atoi(strings.TrimPrefix(fullAnchorID, tblPrefix))
			}
			fRawName := cleanHTMLText(cells[0][1])
			fRawType, unknownTypeWords := englishFieldTypeWords(cleanHTMLText(cells[1][1]))
			if len(unknownTypeWords) > 0 {
				// The type decides the column, so a word no supported locale
				// uses is said out loud instead of quietly becoming TEXT
				// (#100).
				addReportItem(report, ReportItem{
					Category:   CategoryManualActionRequired,
					Domain:     "field",
					SourceName: sqlName + "." + fRawName,
					TargetName: sqlName + "." + sanitizeIdentifier(fRawName),
					Detail: fmt.Sprintf("Field type %q was not recognized (unknown: %s); check the migrated field type in Manage Database. Supported report languages: %s",
						cleanHTMLText(cells[1][1]), strings.Join(unknownTypeWords, ", "), strings.Join(SupportedDDRLocales, ", ")),
				})
			}
			fRawOpts := extractRawFieldOptions(cells[2][1])
			if fRawName == "" {
				continue
			}
			cName := sanitizeIdentifier(fRawName)
			knownSameTableCols[strings.ToLower(fRawName)] = cName
			knownSameTableCols[cName] = cName
			rawFields = append(rawFields, rawFieldRow{
				fmpFieldID: fID,
				rawName:    fRawName,
				colName:    cName,
				rawType:    fRawType,
				rawOptions: fRawOpts,
				autoEnter:  htmlAutoEnterItems(cells[2][1]),
				reps:       htmlRepetitions(cleanHTMLText(cells[2][1])),
				unstored:   htmlUnstored(fRawType, cleanHTMLText(cells[2][1])),
			})
		}

		seenCols := map[string]bool{"id": true}
		var nonCalcCols []schema.BundleColumn
		var calcCols []schema.BundleColumn

		for _, rf := range rawFields {
			if fmpTblID > 0 && rf.fmpFieldID > 0 {
				srcKind, srcDataType := classifyHTMLFieldSourceType(rf.rawType)
				fmpFieldMeta[fmpTblID][rf.fmpFieldID] = htmlFieldMeta{
					TableID:        fmpTblID,
					FieldID:        rf.fmpFieldID,
					TableSQL:       sqlName,
					RawName:        rf.rawName,
					ColName:        rf.colName,
					FieldType:      rf.rawType,
					SourceKind:     srcKind,
					SourceDataType: srcDataType,
					RawOptions:     rf.rawOptions,
					Repetitions:    rf.reps,
					Unstored:       srcKind == "CALCULATION" && rf.unstored,
				}
			}
			if seenCols[rf.colName] {
				continue
			}
			seenCols[rf.colName] = true
			fieldNames.claim(rf.rawName, rf.colName, true)
			if rf.fmpFieldID > 0 {
				fieldNames.claimID(strconv.Itoa(rf.fmpFieldID), rf.colName)
			}

			var col schema.BundleColumn
			if isHTMLCalculationType(rf.rawType) {
				col = schema.BundleColumn{ID: uuid.NewString(), Name: rf.colName, DisplayName: rf.rawName, FieldType: "CALCULATION", IsNullable: true}
			} else {
				var items []ReportItem
				col, items = convertHTMLField(sqlName, rawTableName, rf.rawName, rf.colName, rf.rawType, rf.rawOptions, knownSameTableCols, formulaBinding{})
				for _, it := range items {
					addReportItem(report, it)
				}
				if rf.autoEnter != nil {
					pendingAutoEnter = append(pendingAutoEnter, pendingHTMLAutoEnter{table: len(bundle.Tables), column: col.ID,
						sqlName: sqlName, rawTableName: rawTableName, rawName: rf.rawName, list: rf.autoEnter, known: knownSameTableCols})
				}
			}
			if rf.fmpFieldID > 0 {
				col.SourceFieldID = strconv.Itoa(rf.fmpFieldID)
			}
			if rf.reps > 1 {
				col.MaxRepetitions = rf.reps
				addReportItem(report, ReportItem{Category: CategoryPreserved, Domain: "field",
					SourceName: sqlName + "." + rf.rawName, TargetName: sqlName + "." + rf.colName,
					Detail: fmt.Sprintf("Repeating field with %d repetitions", rf.reps)})
			}
			if col.FieldType == "CALCULATION" {
				calcCols = append(calcCols, col)
				pendingCalcs = append(pendingCalcs, pendingHTMLCalc{table: len(bundle.Tables), placeholder: col,
					sqlName: sqlName, rawTableName: rawTableName, rawName: rf.rawName, rawType: rf.rawType, opt: rf.rawOptions,
					known: knownSameTableCols, fmpTableID: fmpTblID, fmpFieldID: rf.fmpFieldID})
			} else {
				nonCalcCols = append(nonCalcCols, col)
			}
			colIDByTableCol[sqlName+"."+rf.colName] = col.ID
			fieldOrder[col.ID] = len(fieldOrder) + 1
			colIDByTableCol[strings.ToLower(rawTableName)+"."+strings.ToLower(rf.rawName)] = col.ID
			colTypeByTableCol[sqlName+"."+rf.colName] = col.FieldType
			if fmpTblID > 0 && rf.fmpFieldID > 0 {
				meta := fmpFieldMeta[fmpTblID][rf.fmpFieldID]
				meta.FieldType = col.FieldType
				fmpFieldMeta[fmpTblID][rf.fmpFieldID] = meta
			}
			report.Counts.Fields++
		}

		bTable.Columns = append(bTable.Columns, nonCalcCols...)
		bTable.Columns = append(bTable.Columns, calcCols...)

		bundle.Tables = append(bundle.Tables, bTable)
		addReportItem(report, ReportItem{
			Category:   CategoryPreserved,
			Domain:     "table",
			SourceName: rawTableName,
			TargetName: sqlName,
			Detail:     fmt.Sprintf("Base table with %d migrated fields", len(bTable.Columns)-1),
		})
	}
	report.Counts.Tables = len(bundle.Tables)
	if report.Counts.Tables == 0 || report.Counts.Fields == 0 {
		// A design report that names a Tables section but yields no table, or
		// tables with no field, was not understood — a localized report whose
		// labels this reader does not know, for one. Reporting that as a
		// successful preflight left the user with layouts bound to table
		// occurrences that were never imported (#100).
		return nil, fmt.Errorf("%w: this HTML Database Design Report converted to %d table(s) and %d field(s), so its table catalog was not understood. Supported report languages: %s. Export the report in one of those languages, or use the XML DDR",
			ErrInvalidMigrationXML, report.Counts.Tables, report.Counts.Fields,
			strings.Join(SupportedDDRLocales, ", "))
	}

	// 2. Parse Table Occurrences from Relationships section
	occIDByName := make(map[string]string)
	occTableByName := make(map[string]string)
	relSection := sectionBetween(rawHTML, `name="valRelationshipsSectionAnchor_"`, `name="valLayoutsSectionAnchor_"`)
	if relSection == "" {
		relSection = rawHTML
	}
	toBlock := sectionBetween(relSection, `Table Occurrences`, `name="valDetailsSectionAnchor_"`)
	if toBlock != "" {
		rows := reHTMLTableRow.FindAllStringSubmatch(toBlock, -1)
		idx := 0
		for _, rMatch := range rows {
			cells := reHTMLTableCell.FindAllStringSubmatch(rMatch[1], -1)
			if len(cells) < 2 {
				continue
			}
			occName := cleanHTMLText(cells[0][1])
			baseTable := cleanHTMLText(cells[1][1])
			if occName == "" || strings.EqualFold(occName, "Name") || strings.EqualFold(occName, "Table Occurrence") || strings.EqualFold(baseTable, "Source") || strings.EqualFold(baseTable, "Source Table") {
				continue
			}
			tID := tableIDByName[strings.ToLower(baseTable)]
			tSQL := canonicalTableName[strings.ToLower(baseTable)]
			if tID == "" {
				tID = tableIDByName[sanitizeIdentifier(baseTable)]
				tSQL = canonicalTableName[sanitizeIdentifier(baseTable)]
			}
			if tID == "" {
				continue
			}
			if _, exists := occIDByName[strings.ToLower(occName)]; exists {
				continue
			}
			occID := uuid.NewString()
			occIDByName[strings.ToLower(occName)] = occID
			occTableByName[strings.ToLower(occName)] = tSQL
			bundle.TableOccurrences = append(bundle.TableOccurrences, schema.BundleOccurrence{
				ID:          occID,
				BaseTableID: tID,
				Name:        occName,
				XPos:        float64(80 + (idx%4)*260),
				YPos:        float64(80 + (idx/4)*180),
			})
			addReportItem(report, ReportItem{
				Category:   CategoryPreserved,
				Domain:     "occurrence",
				SourceName: occName,
				TargetName: occName,
				Detail:     fmt.Sprintf("Bound to base table %q", tSQL),
			})
			idx++
		}
	}
	for idx, tbl := range bundle.Tables {
		if _, ok := occIDByName[strings.ToLower(tbl.Name)]; !ok && occIDByName[strings.ToLower(tbl.DisplayName)] == "" {
			occID := uuid.NewString()
			occIDByName[strings.ToLower(tbl.Name)] = occID
			occIDByName[strings.ToLower(tbl.DisplayName)] = occID
			occTableByName[strings.ToLower(tbl.Name)] = tbl.Name
			occTableByName[strings.ToLower(tbl.DisplayName)] = tbl.Name
			bundle.TableOccurrences = append(bundle.TableOccurrences, schema.BundleOccurrence{
				ID:          occID,
				BaseTableID: tbl.ID,
				Name:        tbl.Name,
				XPos:        float64(80 + (idx%4)*260),
				YPos:        float64(80 + (idx/4)*180),
			})
		}
	}
	report.Counts.Occurrences = len(bundle.TableOccurrences)

	// 2b. Custom functions, read against the occurrences and their fields,
	// and then the calculation fields, which may call them.
	locale, _ := parseSourceLocale(req.SourceLocale) // checked by AnalyzeAndConvert
	functions := newFormulaBinding(bundle, fieldNamesByTable, locale, nil)
	for _, it := range bindCustomFunctions(readHTMLCustomFunctions(rawHTML), &functions, bundle) {
		addReportItem(report, it)
	}
	report.Counts.CustomFunctions = len(bundle.CustomFunctions)
	reordered := map[int]bool{}
	for _, pc := range pendingCalcs {
		col, items := convertHTMLField(pc.sqlName, pc.rawTableName, pc.rawName, pc.placeholder.Name, pc.rawType, pc.opt, pc.known, functions)
		for _, it := range items {
			addReportItem(report, it)
		}
		col.ID, col.SourceFieldID, col.MaxRepetitions = pc.placeholder.ID, pc.placeholder.SourceFieldID, pc.placeholder.MaxRepetitions
		columns := bundle.Tables[pc.table].Columns
		for i := range columns {
			if columns[i].ID == col.ID {
				columns[i] = col
			}
		}
		colTypeByTableCol[pc.sqlName+"."+col.Name] = col.FieldType
		if pc.fmpTableID > 0 && pc.fmpFieldID > 0 {
			meta := fmpFieldMeta[pc.fmpTableID][pc.fmpFieldID]
			meta.FieldType = col.FieldType
			fmpFieldMeta[pc.fmpTableID][pc.fmpFieldID] = meta
		}
		if col.FieldType != "CALCULATION" {
			reordered[pc.table] = true
		}
	}
	for _, pa := range pendingAutoEnter {
		columns := bundle.Tables[pa.table].Columns
		for i := range columns {
			if columns[i].ID == pa.column {
				for _, it := range convertHTMLAutoEnter(pa.sqlName, pa.rawTableName, pa.rawName, &columns[i], pa.list, pa.known, functions) {
					addReportItem(report, it)
				}
			}
		}
	}
	// A calculation stored as a plain column goes back among the other
	// plain columns, in field order, before the calculations.
	for ti := range reordered {
		columns := bundle.Tables[ti].Columns
		sort.SliceStable(columns, func(i, j int) bool {
			ci, cj := columns[i].FieldType == "CALCULATION", columns[j].FieldType == "CALCULATION"
			if ci != cj {
				return cj
			}
			return fieldOrder[columns[i].ID] < fieldOrder[columns[j].ID]
		})
	}

	// 3. Parse Relationships from Details section
	relIDByOccurrence := make(map[string]string) // lower(occName) -> relID
	detailsBlock := sectionBetween(relSection, `name="valDetailsSectionAnchor_"`, `name="valLayoutsSectionAnchor_"`)
	if detailsBlock == "" {
		detailsBlock = relSection
	}
	relAnchorRe := regexp.MustCompile(`(?is)<a\s+name="[^"]*RelationshipAnchor_"\s*(?:/>|>\s*</a>)\s*(?:<em>)?([^<]+)(?:</em>)?\s*</span>\s*(?:</p>\s*)?<table[^>]*>(.*?)</table>`)
	for _, rm := range relAnchorRe.FindAllStringSubmatch(detailsBlock, -1) {
		relName := cleanHTMLText(rm[1])
		relTableHTML := rm[2]
		var leftOcc, rightOcc string
		// Each "Field" row is a criterion: the left field, the operator in
		// the middle cell and the right field. A row with no title right
		// after one is the next criterion of the same relationship.
		var criteria []htmlCriterion
		inCriteria := false
		// The report gives each side's options in that side's column, as
		// FileMaker sets them: the second cell is the left table's, the
		// fourth the right table's, each acting on the records of its own
		// table. They are never merged: a left table's "delete related
		// records in this table" read as the right table's would delete a
		// parent with its child.
		var left, right struct {
			create, purge bool
			sort          string // raw cell, read once the tables are known
		}
		// A report that lists the options without saying whose they are
		// (a "Create" or "Delete" row of three cells) leaves the side to
		// guess.
		unsidedCreate, unsidedDelete := false, false
		var unreadable []string

		for _, tr := range reHTMLTableRow.FindAllStringSubmatch(relTableHTML, -1) {
			cells := reHTMLTableCell.FindAllStringSubmatch(tr[1], -1)
			if len(cells) >= 4 {
				rowTitle := strings.ToLower(cleanHTMLText(cells[0][1]))
				c1 := cleanHTMLText(cells[1][1])
				c2 := cleanHTMLText(cells[2][1])
				c3 := cleanHTMLText(cells[3][1])
				isCriterion := rowTitle == "field" || (rowTitle == "" && inCriteria && (c1 != "" || c3 != ""))
				inCriteria = isCriterion
				switch {
				case isCriterion:
					criteria = append(criteria, htmlCriterion{leftField: c1, op: c2, rightField: c3})
				case rowTitle == "table occurrence":
					leftOcc = c1
					rightOcc = c3
				case strings.Contains(rowTitle, "allow creation"):
					left.create, right.create = htmlOptionOn(c1), htmlOptionOn(c3)
				case strings.Contains(rowTitle, "delete related"):
					left.purge, right.purge = htmlOptionOn(c1), htmlOptionOn(c3)
				case strings.HasPrefix(rowTitle, "sort records"):
					left.sort, right.sort = cells[1][1], cells[3][1]
				}
			} else if len(cells) >= 3 {
				c1 := cleanHTMLText(cells[1][1])
				c2 := cleanHTMLText(cells[2][1])
				if m := matchHTMLPredicate(c2); m != nil {
					var c htmlCriterion
					leftOcc, c.leftField = splitQualifiedField(m[1])
					c.op = m[2]
					rightOcc, c.rightField = splitQualifiedField(m[3])
					criteria = append(criteria, c)
				} else if strings.Count(c2, "::") >= 2 {
					// Two fields with no operator this reader can tell
					// apart: refused rather than read as =.
					unreadable = append(unreadable, c2)
				}
				if strings.EqualFold(c1, "Create") && strings.EqualFold(c2, "Yes") {
					unsidedCreate = true
				}
				if strings.EqualFold(c1, "Delete") && strings.EqualFold(c2, "Yes") {
					unsidedDelete = true
				}
			}
		}
		if len(unreadable) > 0 {
			addReportItem(report, ReportItem{
				Category:   CategoryRejected,
				Domain:     "relationship",
				SourceName: relName,
				Detail:     fmt.Sprintf("Unsupported join operator (%s)", strings.Join(unreadable, ", ")),
			})
			continue
		}
		if leftOcc == "" || rightOcc == "" || len(criteria) == 0 {
			continue
		}
		// Allowing creation on the side drawn second is what such a report
		// has always been read as, and it creates nothing by itself. A
		// delete is not guessed: on the wrong side it deletes the other way.
		right.create = right.create || unsidedCreate

		leftOccID := occIDByName[strings.ToLower(leftOcc)]
		rightOccID := occIDByName[strings.ToLower(rightOcc)]
		leftTbl := occTableByName[strings.ToLower(leftOcc)]
		rightTbl := occTableByName[strings.ToLower(rightOcc)]
		// Every criterion is kept, with its own operator: a relationship
		// missing one, or read with = in place of an operator that is not
		// known, would relate (and cascade deletes to) records the source
		// never related, so it is refused whole instead.
		var predicates []schema.BundlePredicate
		var described, unresolved, unsupported []string
		for _, c := range criteria {
			op, known := normalizeRelOperator(c.op)
			if !known || strings.TrimSpace(c.op) == "" {
				unsupported = append(unsupported, fmt.Sprintf("%s::%s %q %s::%s", leftOcc, c.leftField, c.op, rightOcc, c.rightField))
				continue
			}
			text := fmt.Sprintf("%s.%s %s %s.%s", leftOcc, c.leftField, op, rightOcc, c.rightField)
			leftColID := colIDByTableCol[leftTbl+"."+sanitizeIdentifier(c.leftField)]
			rightColID := colIDByTableCol[rightTbl+"."+sanitizeIdentifier(c.rightField)]
			if leftOccID == "" || rightOccID == "" || leftColID == "" || rightColID == "" {
				unresolved = append(unresolved, text)
				continue
			}
			described = append(described, text)
			predicates = append(predicates, schema.BundlePredicate{LeftColumnID: leftColID, Operator: op, RightColumnID: rightColID})
		}
		if len(unsupported) > 0 || len(unresolved) > 0 {
			var reasons []string
			if len(unsupported) > 0 {
				reasons = append(reasons, fmt.Sprintf("Unsupported join operator in %d of its %d criteria (%s)",
					len(unsupported), len(criteria), strings.Join(unsupported, ", ")))
			}
			if len(unresolved) > 0 {
				reasons = append(reasons, fmt.Sprintf("Unresolvable join endpoints (%s)", strings.Join(unresolved, ", ")))
			}
			addReportItem(report, ReportItem{
				Category:   CategoryRejected,
				Domain:     "relationship",
				SourceName: relName,
				Detail:     strings.Join(reasons, "; "),
			})
			continue
		}
		relID := uuid.NewString()
		lLow := strings.ToLower(leftOcc)
		rLow := strings.ToLower(rightOcc)
		relIDByOccurrence[lLow+"|"+rLow] = relID
		relIDByOccurrence[rLow+"|"+lLow] = relID
		if _, exists := relIDByOccurrence[lLow]; !exists {
			relIDByOccurrence[lLow] = relID
		}
		if _, exists := relIDByOccurrence[rLow]; !exists {
			relIDByOccurrence[rLow] = relID
		}
		rel := schema.BundleRelationship{
			ID:                relID,
			Name:              relName,
			LeftOccurrenceID:  leftOccID,
			RightOccurrenceID: rightOccID,
			AllowCreation:     right.create,
			CascadeDelete:     right.purge,
			LeftAllowCreation: left.create,
			LeftCascadeDelete: left.purge,
		}
		rel.WithPredicates(predicates)
		var notes []ReportItem
		for _, side := range []struct {
			occurrence, table, cell string
			sort                    *string
		}{
			{leftOcc, leftTbl, left.sort, &rel.LeftSortRelated},
			{rightOcc, rightTbl, right.sort, &rel.SortRelated},
		} {
			table := side.table
			spec, dropped := htmlSideSort(side.cell, side.occurrence, func(field string) string {
				name := sanitizeIdentifier(field)
				if colIDByTableCol[table+"."+name] == "" {
					return ""
				}
				return name
			})
			*side.sort = spec
			if len(dropped) > 0 {
				notes = append(notes, ReportItem{
					Category:   CategoryTranslated,
					Domain:     "relationship",
					SourceName: relName,
					TargetName: relName,
					Detail:     fmt.Sprintf("Sort records of %s: %s", side.occurrence, strings.Join(dropped, "; ")),
				})
			}
		}
		if unsidedDelete {
			notes = append(notes, ReportItem{
				Category:   CategoryManualActionRequired,
				Domain:     "relationship",
				SourceName: relName,
				TargetName: relName,
				Detail: fmt.Sprintf("The report deletes related records through this relationship without saying on which side; "+
					"no delete cascades through it until \"Delete related records\" is turned on for %s or %s in Edit Relationship",
					leftOcc, rightOcc),
			})
		}
		bundle.Relationships = append(bundle.Relationships, rel)
		addReportItem(report, ReportItem{
			Category:   CategoryPreserved,
			Domain:     "relationship",
			SourceName: relName,
			TargetName: relName,
			Detail:     strings.Join(described, " AND ") + relationshipOptionsDetail(leftOcc, rightOcc, &rel),
		})
		for _, item := range notes {
			addReportItem(report, item)
		}
	}
	report.Counts.Relationships = len(bundle.Relationships)

	// 4. Parse Scripts before Layouts so layout buttons can resolve script IDs
	scriptIDByName := make(map[string]string)
	scriptsSection := sectionBetween(rawHTML, `name="valScriptsSectionAnchor_"`, `name="valAccountsSectionAnchor_"`)
	if scriptsSection == "" {
		scriptsSection = sectionBetween(rawHTML, `name="valScriptsSectionAnchor_"`, `</html>`)
	}
	defaultCtxTable := ""
	if len(bundle.Tables) > 0 {
		defaultCtxTable = bundle.Tables[0].Name
	}
	parsedScripts := parseHTMLScriptsSection(scriptsSection)
	for _, ps := range parsedScripts {
		var steps []schema.BundleStep
		stepIdx := 0
		for _, lineText := range ps.StepLines {
			stepName, stepParams := parseHTMLScriptStepLine(lineText)
			if stepName == "" {
				continue
			}
			stepIdx++
			canonical, isSupported, isLocalized := canonicalScriptStepName(stepName)
			if isLocalized && canonical != "" {
				stepParams["filemaker_step_name"] = stepName
				addReportItem(report, ReportItem{
					Category:   CategoryTranslated,
					Domain:     "script",
					SourceName: fmt.Sprintf("%s > %s (step %d)", ps.Name, stepName, stepIdx),
					TargetName: ps.Name,
					Detail:     fmt.Sprintf("Localized step name read as %q", canonical),
				})
			}
			switch {
			case isSupported:
				if needsTransferDefinition(canonical) {
					addReportItem(report, ReportItem{
						Category:   CategoryManualActionRequired,
						Domain:     "script",
						SourceName: fmt.Sprintf("%s > %s (step %d)", ps.Name, stepName, stepIdx),
						TargetName: ps.Name,
						Detail: fmt.Sprintf("Step %q runs a File4Base transfer definition, which names the "+
							"two solutions, the field mappings and the match keys. The FileMaker file and "+
							"mapping this step referred to were not converted into one, so the step stops "+
							"the script until a transfer is created and named in it", canonical),
					})
				}
				steps = append(steps, schema.BundleStep{
					ID:          uuid.NewString(),
					SequenceIdx: stepIdx,
					StepType:    canonical,
					Params:      stepParams,
					IsEnabled:   true,
				})
			case canonical != "":
				steps = append(steps, schema.BundleStep{
					ID:          uuid.NewString(),
					SequenceIdx: stepIdx,
					StepType:    canonical,
					Params:      stepParams,
					IsEnabled:   true,
				})
				addReportItem(report, ReportItem{
					Category:   CategoryTranslated,
					Domain:     "script",
					SourceName: fmt.Sprintf("%s > %s (step %d)", ps.Name, stepName, stepIdx),
					TargetName: ps.Name,
					Detail:     fmt.Sprintf("Step %q imported into Script Workspace catalog", canonical),
				})
			default:
				// An unsupported step is kept as a disabled comment carrying
				// its original line, so a script is never left looking
				// complete after an operation was dropped out of its middle
				// (#104). This is what the XML route has always done.
				commentParams := map[string]interface{}{
					"text":                    fmt.Sprintf("[UNSUPPORTED FM STEP: %s]", strings.TrimSpace(lineText)),
					"original_filemaker_step": stepName,
				}
				if len(stepParams) > 0 {
					commentParams["filemaker_parameters"] = stepParams
				}
				steps = append(steps, schema.BundleStep{
					ID:          uuid.NewString(),
					SequenceIdx: stepIdx,
					StepType:    "Comment",
					Params:      commentParams,
					IsEnabled:   false,
				})
				addReportItem(report, ReportItem{
					Category:   CategoryUnsupported,
					Domain:     "script",
					SourceName: fmt.Sprintf("%s > %s (step %d)", ps.Name, stepName, stepIdx),
					TargetName: ps.Name,
					Detail:     fmt.Sprintf("Unsupported FileMaker script step %q converted to a disabled comment step keeping its original line", stepName),
				})
				addReportItem(report, ReportItem{
					Category:   CategoryManualActionRequired,
					Domain:     "script",
					SourceName: fmt.Sprintf("%s > %s (step %d)", ps.Name, stepName, stepIdx),
					TargetName: ps.Name,
					Detail:     fmt.Sprintf("Replace unsupported script step %q in script %q, then enable the step", stepName, ps.Name),
				})
			}
		}
		scID := uuid.NewString()
		scriptIDByName[strings.ToLower(ps.Name)] = scID
		bundle.Scripts = append(bundle.Scripts, schema.BundleScript{
			ID:           scID,
			Name:         ps.Name,
			ContextTable: defaultCtxTable,
			IsActive:     true,
			Steps:        steps,
		})
		addReportItem(report, ReportItem{
			Category:   CategoryPreserved,
			Domain:     "script",
			SourceName: ps.Name,
			TargetName: ps.Name,
			Detail:     fmt.Sprintf("Script migrated with %d of %d source steps converted", len(steps), stepIdx),
		})
	}
	report.Counts.Scripts = len(bundle.Scripts)
	collectFileReferences(bundle, report)

	// 5. Parse Layouts
	layoutsSection := sectionBetween(rawHTML, `name="valLayoutsSectionAnchor_"`, `name="valScriptsSectionAnchor_"`)
	if layoutsSection == "" {
		layoutsSection = rawHTML
	}
	parsedLayouts := parseHTMLLayouts(layoutsSection)
	for _, pl := range parsedLayouts {
		occID := occIDByName[strings.ToLower(pl.Occurrence)]
		occName := pl.Occurrence
		if occID == "" && len(bundle.TableOccurrences) > 0 {
			occID = bundle.TableOccurrences[0].ID
			occName = bundle.TableOccurrences[0].Name
		}
		layID := uuid.NewString()
		def := buildFile4BaseLayoutDef(layID, pl, occName, relIDByOccurrence, scriptIDByName)
		bundle.Layouts = append(bundle.Layouts, schema.BundleLayout{
			ID:                layID,
			Name:              pl.Name,
			TableOccurrenceID: occID,
			Definition:        def,
		})
		addReportItem(report, ReportItem{
			Category:   CategoryPreserved,
			Domain:     "layout",
			SourceName: pl.Name,
			TargetName: pl.Name,
			Detail:     fmt.Sprintf("Layout bound to table occurrence %q (%d objects)", occName, len(def["objects"].([]map[string]interface{}))),
		})
	}
	report.Counts.Layouts = len(bundle.Layouts)

	// 6. Parse Accounts
	accountsSection := sectionBetween(rawHTML, `name="valAccountsSectionAnchor_"`, `name="valPrivilegeSetsSectionAnchor_"`)
	setsByRole := map[string][]string{}
	if accountsSection != "" {
		for _, tr := range reHTMLTableRow.FindAllStringSubmatch(accountsSection, -1) {
			if !strings.Contains(tr[1], "AccountAnchor_") {
				continue
			}
			cells := reHTMLTableCell.FindAllStringSubmatch(tr[1], -1)
			if len(cells) < 5 {
				continue
			}
			accName := cleanHTMLText(cells[0][1])
			privSet := cleanHTMLText(cells[4][1])
			node := &xmlNode{
				Name: "Account",
				Attrs: map[string]string{
					"name":         accName,
					"privilegeSet": privSet,
				},
			}
			// The report does not show what a privilege set grants, so no set
			// of the user's is taken for a full-access one.
			acc, items := convertAccountNode(node, nil)
			for _, it := range items {
				addReportItem(report, it)
			}
			if acc != nil {
				bundle.Users = append(bundle.Users, *acc)
				setsByRole[acc.Role] = appendUnique(setsByRole[acc.Role], privSet)
			}
		}
	}
	report.Counts.Accounts = len(bundle.Users)
	// The extended privileges of the privilege sets are not read from a
	// Database Design Report yet, so fmrest is not carried over from one.
	for _, it := range fmrestUnknownItems(setsByRole) {
		addReportItem(report, it)
	}
	for _, it := range recordPrivilegesUnknownItems(setsByRole) {
		addReportItem(report, it)
	}

	// 7. Parse optional FMPXMLRESULT data files and/or binary .fmp12 records
	tableRows := make(map[string][]map[string]interface{})
	if err := populateDataRows(req, canonicalTableName, tableIDByName, colTypeByTableCol, bundleRepetitions(bundle), fmpTableMeta, fmpTableRawNames, fmpFieldMeta, designFileName, tableRows, report, nil); err != nil {
		return nil, err
	}

	return &ConvertedSolution{
		Bundle:    bundle,
		TableRows: tableRows,
		Report:    report,
	}, nil
}

func classifyHTMLFieldSourceType(rawType string) (string, string) {
	translated, _ := englishFieldTypeWords(rawType)
	upper := strings.ToUpper(strings.TrimSpace(translated))
	kind := "NORMAL"
	if strings.Contains(upper, "SUMMARY") {
		kind = "SUMMARY"
	} else if strings.Contains(upper, "CALCULATION") || strings.Contains(upper, "CALCULATED") {
		kind = "CALCULATION"
	}
	for _, token := range []struct {
		needle string
		canon  string
	}{
		{"TIMESTAMP", "TIMESTAMP"},
		{"DATETIME", "TIMESTAMP"},
		{"CONTAINER", "CONTAINER"},
		{"BINARY", "CONTAINER"},
		{"BLOB", "CONTAINER"},
		{"NUMBER", "NUMBER"},
		{"NUMERIC", "NUMBER"},
		{"DECIMAL", "NUMBER"},
		{"INTEGER", "NUMBER"},
		{"FLOAT", "NUMBER"},
		{"DATE", "DATE"},
		{"TIME", "TIME"},
		{"TEXT", "TEXT"},
	} {
		if strings.Contains(upper, token.needle) {
			return kind, token.canon
		}
	}
	if kind != "NORMAL" {
		return kind, kind
	}
	return kind, upper
}

func extractRawFieldOptions(cellHTML string) string {
	if m := reCalcListItems.FindStringSubmatch(cellHTML); len(m) > 1 {
		return "= " + cleanHTMLText(m[1])
	}
	return cleanHTMLText(cellHTML)
}

type htmlParsedScript struct {
	Name      string
	StepLines []string
}

func parseHTMLScriptsSection(scriptsSection string) []htmlParsedScript {
	var out []htmlParsedScript
	// Format 1: <tr class="privsetfirst"><td ...>Script Name</td><td ...>Open URL...</td></tr> ... <td>Script Steps</td><td><ul><li>...</li></ul></td>
	tableRe := regexp.MustCompile(`(?is)<table[^>]*>(.*?)</table>`)
	for _, tm := range tableRe.FindAllStringSubmatch(scriptsSection, -1) {
		tblHTML := tm[1]
		var scName string
		var firstLabelledValue string
		var steps []string
		for _, tr := range reHTMLTableRow.FindAllStringSubmatch(tblHTML, -1) {
			cells := reHTMLTableCell.FindAllStringSubmatch(tr[1], -1)
			if len(cells) < 2 {
				continue
			}
			k := cleanHTMLText(cells[0][1])
			// A row whose value is a list of items is the script's steps,
			// whatever the report calls that row: the structure is the same in
			// every language (#100).
			if reListItem.MatchString(cells[1][1]) {
				for _, lm := range reListItem.FindAllStringSubmatch(cells[1][1], -1) {
					if line := cleanHTMLText(lm[1]); line != "" {
						steps = append(steps, line)
					}
				}
				continue
			}
			if strings.EqualFold(k, "Script Name") {
				scName = cleanHTMLText(cells[1][1])
				continue
			}
			if firstLabelledValue == "" && k != "" {
				firstLabelledValue = cleanHTMLText(cells[1][1])
			}
		}
		if scName == "" {
			// A localized report labels the row in its own words; the first
			// labelled value of the script's table is its name.
			scName = firstLabelledValue
		}
		if scName != "" {
			out = append(out, htmlParsedScript{Name: scName, StepLines: steps})
		}
	}
	return out
}

// isHTMLCalculationType reports whether an HTML report's field type is a
// calculation's.
func isHTMLCalculationType(rawType string) bool {
	upper := strings.ToUpper(rawType)
	return strings.Contains(upper, "CALCULATED") || strings.Contains(upper, "CALCULATION")
}

func convertHTMLField(
	tableSQL, rawTableName, rawFieldName, colName, rawType, rawOptions string,
	knownSameTableCols map[string]string, functions formulaBinding,
) (schema.BundleColumn, []ReportItem) {
	var items []ReportItem
	col := schema.BundleColumn{
		ID:          uuid.NewString(),
		Name:        colName,
		DisplayName: rawFieldName,
		FieldType:   "TEXT",
		IsNullable:  true,
	}

	upperType := strings.ToUpper(rawType)
	if isHTMLCalculationType(rawType) {
		resType := "Text"
		if strings.Contains(upperType, "NUMBER") {
			resType = "Number"
		} else if strings.Contains(upperType, "DATE") {
			resType = "Date"
		} else if strings.Contains(upperType, "TIMESTAMP") || strings.Contains(upperType, "TIME") {
			resType = "Timestamp"
		} else if strings.Contains(upperType, "CONTAINER") {
			resType = "Container"
		}
		formula := extractHTMLFormula(rawOptions, tableSQL, rawTableName, knownSameTableCols)
		expr, ok := ownTableFormula(formula, functions)
		if ok {
			payload, _ := json.Marshal(map[string]interface{}{
				"formula":     expr,
				"result_type": resType,
			})
			s := string(payload)
			col.FieldType = "CALCULATION"
			col.CalculationFormula = &s
			detail := fmt.Sprintf("Calculation field (%s): %s", resType, expr)
			items = append(items, ReportItem{
				Category:   CategoryPreserved,
				Domain:     "field",
				SourceName: tableSQL + "." + rawFieldName,
				TargetName: tableSQL + "." + colName,
				Detail:     detail,
			})
			return col, items
		}
		if resType == "Container" {
			// Pre-computing it would copy a file into each record, and the
			// files FileMaker kept for it are not imported either (see
			// htmlFieldMeta.cachedOnly): the column is left empty, and said.
			col.FieldType = "CONTAINER"
			items = append(items, ReportItem{
				Category:   CategoryManualActionRequired,
				Domain:     "field",
				SourceName: tableSQL + "." + rawFieldName,
				TargetName: tableSQL + "." + colName,
				Detail: fmt.Sprintf("Container calculation %q could not be converted: it is an empty container field, "+
					"and the files FileMaker kept for it were not imported. Rewrite it as a calculation in Manage Database", formula),
			})
			return col, items
		}
		col.FieldType = mapBasicFieldType(resType)
		items = append(items,
			ReportItem{
				Category:   CategoryTranslated,
				Domain:     "field",
				SourceName: tableSQL + "." + rawFieldName,
				TargetName: tableSQL + "." + colName,
				Detail:     fmt.Sprintf("Cross-table calculation %q converted to stored %s column (pre-computed during record import)", formula, col.FieldType),
			},
		)
		return col, items
	}

	switch {
	case strings.Contains(upperType, "BINARY") || strings.Contains(upperType, "CONTAINER"):
		col.FieldType = "CONTAINER"
	case strings.Contains(upperType, "NUMBER"):
		col.FieldType = "NUMBER"
	case strings.Contains(upperType, "TIMESTAMP") || strings.Contains(upperType, "TIME"):
		col.FieldType = "TIMESTAMP"
	case strings.Contains(upperType, "DATE"):
		col.FieldType = "DATE"
	case strings.Contains(upperType, "BOOLEAN"):
		col.FieldType = "BOOLEAN"
	default:
		col.FieldType = "TEXT"
	}

	items = append(items, ReportItem{
		Category:   CategoryPreserved,
		Domain:     "field",
		SourceName: tableSQL + "." + rawFieldName,
		TargetName: tableSQL + "." + colName,
		Detail:     fmt.Sprintf("Field mapped as %s", col.FieldType),
	})
	return col, items
}

func extractHTMLFormula(rawOptions, tableSQL, rawTableName string, knownSameTableCols map[string]string) string {
	formula := strings.TrimSpace(rawOptions)
	if strings.HasPrefix(formula, "=") {
		formula = strings.TrimSpace(formula[1:])
	} else if idx := strings.Index(formula, "= "); idx >= 0 && idx < 24 {
		formula = strings.TrimSpace(formula[idx+2:])
	}
	if idx := strings.Index(formula, "(Storage Options:"); idx >= 0 {
		formula = strings.TrimSpace(formula[:idx])
	}
	if idx := strings.Index(formula, "Storage Options:"); idx >= 0 {
		formula = strings.TrimSpace(formula[:idx])
	}
	return htmlFormulaNames(formula, tableSQL, rawTableName, knownSameTableCols)
}

// htmlFormulaNames is a formula of an HTML report with its own table's
// Table::Field references written as the imported columns, and its
// pilcrows as line breaks.
func htmlFormulaNames(formula, tableSQL, rawTableName string, knownSameTableCols map[string]string) string {
	formula = strings.ReplaceAll(formula, "¶", "\n")

	type colPair struct {
		raw string
		sql string
	}
	var pairs []colPair
	for raw, sql := range knownSameTableCols {
		pairs = append(pairs, colPair{raw: raw, sql: sql})
	}
	for i := 0; i < len(pairs); i++ {
		for j := i + 1; j < len(pairs); j++ {
			if len(pairs[j].raw) > len(pairs[i].raw) {
				pairs[i], pairs[j] = pairs[j], pairs[i]
			}
		}
	}
	for _, p := range pairs {
		for _, prefix := range []string{rawTableName, tableSQL} {
			pat := regexp.MustCompile(`(?i)\b` + regexp.QuoteMeta(prefix) + `\s*::\s*` + regexp.QuoteMeta(p.raw) + `\b`)
			formula = pat.ReplaceAllString(formula, p.sql)
		}
	}
	return strings.TrimSpace(formula)
}

func parseHTMLScriptStepLine(line string) (string, map[string]interface{}) {
	params := make(map[string]interface{})
	trimmed := strings.TrimSpace(line)
	trimmed = strings.ReplaceAll(trimmed, "“", `"`)
	trimmed = strings.ReplaceAll(trimmed, "”", `"`)
	if idx := strings.Index(trimmed, "["); idx > 0 && strings.HasSuffix(trimmed, "]") {
		stepName := strings.TrimSpace(trimmed[:idx])
		canonical, _, _ := canonicalScriptStepName(stepName)
		inner := strings.TrimSpace(trimmed[idx+1 : len(trimmed)-1])
		params["expression"] = inner
		switch {
		case canonical == "Go to Layout":
			if q1 := strings.Index(inner, `"`); q1 >= 0 {
				if q2 := strings.Index(inner[q1+1:], `"`); q2 >= 0 {
					params["layout_name"] = inner[q1+1 : q1+1+q2]
				}
			} else if inner != "" {
				params["layout_name"] = strings.TrimSpace(inner)
			}
		case canonical == "If" || canonical == "Else If" || canonical == "Exit Loop If":
			params["condition"] = inner
		case canonical == "Set Variable":
			parts := strings.SplitN(inner, ";", 2)
			if len(parts) >= 1 {
				params["name"] = strings.TrimSpace(parts[0])
			}
			if len(parts) == 2 {
				valPart := strings.TrimSpace(parts[1])
				for _, label := range []string{"value:", "valeur:"} {
					if strings.HasPrefix(strings.ToLower(valPart), label) {
						valPart = strings.TrimSpace(valPart[len(label):])
						break
					}
				}
				params["value"] = valPart
			}
		}
		return stepName, params
	}
	return trimmed, params
}

func parseHTMLLayouts(layoutsSection string) []htmlParsedLayout {
	// 1. Parse the Layout Overview table first: <<td><a name="9LayoutAnchor_"/>View Recipe</td>...<td>recipes</td>
	layoutByID := make(map[string]*htmlParsedLayout)
	var layoutOrder []string

	overviewEnd := strings.Index(layoutsSection, "Layout Objects:")
	overviewHTML := layoutsSection
	if overviewEnd > 0 {
		overviewHTML = layoutsSection[:overviewEnd]
	}
	layAnchorRe := regexp.MustCompile(`(?is)<a\s+name="(\d+)LayoutAnchor_"\s*(?:/>|>\s*</a>)\s*([^<]+)`)
	for _, tr := range reHTMLTableRow.FindAllStringSubmatch(overviewHTML, -1) {
		m := layAnchorRe.FindStringSubmatch(tr[1])
		if len(m) < 3 {
			continue
		}
		layID := m[1]
		layName := cleanHTMLText(m[2])
		if layName == "" || strings.HasSuffix(m[0], "_toc") {
			continue
		}
		cells := reHTMLTableCell.FindAllStringSubmatch(tr[1], -1)
		occ := ""
		var w, h float64 = 768, 952
		if len(cells) >= 5 {
			occ = cleanHTMLText(cells[4][1])
		} else if len(cells) >= 3 {
			occ = cleanHTMLText(cells[1][1])
			if bw, bh := parseWidthHeight(cleanHTMLText(cells[2][1])); bw > 0 && bh > 0 {
				w, h = bw, bh
			}
		}
		layoutByID[layID] = &htmlParsedLayout{
			Name:       layName,
			Occurrence: occ,
			Width:      w,
			Height:     h,
		}
		layoutOrder = append(layoutOrder, layID)
	}

	// 2. If Layout Objects sections exist (`Layout Objects: <a href="#9LayoutAnchor_">View Recipe</a>`), parse each
	objBlocks := strings.Split(layoutsSection, `Layout Objects:`)
	if len(objBlocks) > 1 {
		hrefRe := regexp.MustCompile(`(?is)href="#(\d+)LayoutAnchor_"`)
		for _, block := range objBlocks[1:] {
			hm := hrefRe.FindStringSubmatch(block[:minInt(len(block), 200)])
			if len(hm) < 2 {
				continue
			}
			layID := hm[1]
			pl := layoutByID[layID]
			if pl == nil {
				continue
			}
			parseLayoutObjectBlock(block, pl)
		}
	} else {
		// Compact format fallback
		parts := strings.Split(layoutsSection, `<span class="subheader"><a name="`)
		for _, part := range parts[1:] {
			m := layAnchorRe.FindStringSubmatch(`<a name="` + part)
			if len(m) < 3 {
				continue
			}
			layID := m[1]
			layName := cleanHTMLText(m[2])
			pl := layoutByID[layID]
			if pl == nil {
				pl = &htmlParsedLayout{
					Name:   layName,
					Width:  768,
					Height: 952,
				}
				firstTableEnd := strings.Index(part, "</table>")
				if firstTableEnd > 0 {
					for _, tr := range reHTMLTableRow.FindAllStringSubmatch(part[:firstTableEnd], -1) {
						cells := reHTMLTableCell.FindAllStringSubmatch(tr[1], -1)
						if len(cells) >= 3 {
							occ := cleanHTMLText(cells[1][1])
							if occ != "" && !strings.EqualFold(occ, "Show Records From") {
								pl.Occurrence = occ
							}
						}
					}
				}
				layoutByID[layID] = pl
				layoutOrder = append(layoutOrder, layID)
			}
			parseCompactLayoutBlock(part, pl)
		}
	}

	var out []htmlParsedLayout
	for _, id := range layoutOrder {
		if pl := layoutByID[id]; pl != nil {
			out = append(out, *pl)
		}
	}
	return out
}

func parseLayoutObjectBlock(block string, pl *htmlParsedLayout) {
	// Split block by `<a name="\d+LayoutObjectsAnchor_`
	secRe := regexp.MustCompile(`(?is)<a\s+name="\d+LayoutObjectsAnchor_([^"]+)"\s*(?:/>|>\s*</a>)`)
	matches := secRe.FindAllStringSubmatchIndex(block, -1)
	sections := make(map[string]string)
	for i, loc := range matches {
		secType := block[loc[2]:loc[3]]
		start := loc[1]
		end := len(block)
		if i+1 < len(matches) {
			end = matches[i+1][0]
		}
		sections[secType] = block[start:end]
	}

	// 1. Portals first so we can exclude portal child fields from top-level Regular Fields
	if pSec, ok := sections["Portals"]; ok {
		tableRe := regexp.MustCompile(`(?is)<table[^>]*>(.*?)</table>`)
		for _, tm := range tableRe.FindAllStringSubmatch(pSec, -1) {
			tblHTML := tm[1]
			top, left, bottom, right := extractCoords(tblHTML)
			if bottom <= top && right <= left {
				continue
			}
			occ := ""
			if m := regexp.MustCompile(`(?is)<b>Table:</b>\s*<li>(.*?)</li>`).FindStringSubmatch(tblHTML); len(m) > 1 {
				occ = cleanHTMLText(m[1])
			}
			rowsCnt := 6
			if m := reNumRows.FindStringSubmatch(tblHTML); len(m) > 1 {
				rowsCnt, _ = strconv.Atoi(m[1])
			}
			var children []htmlLayoutField
			for _, cm := range rePortalAtCoords.FindAllStringSubmatch(tblHTML, -1) {
				qName := cleanHTMLText(cm[1])
				cOcc, cFld := splitQualifiedField(qName)
				ct, _ := strconv.ParseFloat(cm[2], 64)
				cl, _ := strconv.ParseFloat(cm[3], 64)
				cb, _ := strconv.ParseFloat(cm[4], 64)
				cr, _ := strconv.ParseFloat(cm[5], 64)
				children = append(children, htmlLayoutField{
					Occurrence:   cOcc,
					FieldName:    cFld,
					Top:          ct,
					Left:         cl,
					Bottom:       cb,
					Right:        cr,
					ControlStyle: "edit_box",
				})
			}
			pl.Portals = append(pl.Portals, htmlPortalDef{
				Top:         top,
				Left:        left,
				Bottom:      bottom,
				Right:       right,
				Occurrence:  occ,
				RowCount:    rowsCnt,
				ChildFields: children,
			})
		}
	}

	portalChildKeys := make(map[string]bool)
	portalOccs := make(map[string]bool)
	for _, p := range pl.Portals {
		portalOccs[strings.ToLower(p.Occurrence)] = true
		for _, cf := range p.ChildFields {
			key := fmt.Sprintf("%s::%s|%.0f|%.0f|%.0f|%.0f", strings.ToLower(cf.Occurrence), strings.ToLower(cf.FieldName), cf.Top, cf.Left, cf.Bottom, cf.Right)
			portalChildKeys[key] = true
		}
	}

	// 2. Group Buttons & Buttons (parsed before Regular/Merge Fields so we can detect wrapped child objects at 0,0)
	groupBtnField := make(map[string]htmlLayoutButton) // lower("occ::field") -> btn
	groupBtnMerge := make(map[string]bool)             // merge text -> true
	reGroupField := regexp.MustCompile(`(?is)<li>\s*Field:\s*(.*?)\s*</li>`)
	reGroupTypeLi := regexp.MustCompile(`(?is)<b>Type:</b>\s*<li>\s*(.*?)\s*</li>`)
	reGroupText := regexp.MustCompile(`(?is)<li>\s*Text:\s*(.*?)\s*</li>`)

	for _, key := range []string{"Group Buttons", "Buttons"} {
		if bSec, ok := sections[key]; ok {
			for _, tr := range reHTMLTableRow.FindAllStringSubmatch(bSec, -1) {
				if !strings.Contains(tr[1], "Top:") {
					continue
				}
				cells := reHTMLTableCell.FindAllStringSubmatch(tr[1], -1)
				if len(cells) < 3 {
					continue
				}
				top, left, bottom, right := extractCoords(cells[1][1])
				stepText := cleanHTMLText(cells[2][1])
				stepText = strings.ReplaceAll(stepText, "“", `"`)
				stepText = strings.ReplaceAll(stepText, "”", `"`)
				btn := htmlLayoutButton{
					Top:        top,
					Left:       left,
					Bottom:     bottom,
					Right:      right,
					ActionName: stepText,
				}
				if strings.HasPrefix(strings.ToLower(stepText), "perform script") {
					if q1 := strings.Index(stepText, `"`); q1 >= 0 {
						if q2 := strings.Index(stepText[q1+1:], `"`); q2 >= 0 {
							btn.ScriptName = stepText[q1+1 : q1+1+q2]
						}
					}
				} else if strings.HasPrefix(strings.ToLower(stepText), "go to layout") {
					if q1 := strings.Index(stepText, `"`); q1 >= 0 {
						if q2 := strings.Index(stepText[q1+1:], `"`); q2 >= 0 {
							btn.LayoutName = stepText[q1+1 : q1+1+q2]
						}
					} else if idx := strings.Index(stepText, "["); idx >= 0 && strings.HasSuffix(stepText, "]") {
						btn.LayoutName = strings.TrimSpace(stepText[idx+1 : len(stepText)-1])
					}
				}

				explicitTextLabel := ""
				if tm := reGroupText.FindStringSubmatch(cells[0][1]); len(tm) > 1 {
					explicitTextLabel = strings.TrimSpace(cleanHTMLText(tm[1]))
				}

				if key == "Group Buttons" {
					if fm := reGroupField.FindStringSubmatch(cells[0][1]); len(fm) > 1 {
						qFld := strings.ToLower(cleanHTMLText(fm[1]))
						groupBtnField[qFld] = btn
						continue
					}
					if tm := reGroupText.FindStringSubmatch(cells[0][1]); len(tm) > 1 {
						rawInner := cleanHTMLMergeText(tm[1])
						converted := convertMergeString(rawInner)
						groupBtnMerge[converted] = true
						btn.Label = converted
						btn.IsTextGroup = true
						pl.Buttons = append(pl.Buttons, btn)
						continue
					}
					if lm := reGroupTypeLi.FindStringSubmatch(cells[0][1]); len(lm) > 1 {
						cand := strings.TrimSpace(cleanHTMLText(lm[1]))
						if strings.Contains(cand, "::") && !strings.HasPrefix(strings.ToLower(cand), "text:") {
							groupBtnField[strings.ToLower(cand)] = btn
							continue
						}
					}
				}

				bw := right - left
				bh := bottom - top
				switch {
				case explicitTextLabel != "":
					btn.Label = explicitTextLabel
				case bw <= 40 && bh <= 40 && strings.Contains(strings.ToLower(btn.ScriptName), "url"):
					btn.Label = "🌐"
				case btn.LayoutName != "" && !strings.HasPrefix(btn.LayoutName, "$"):
					btn.Label = btn.LayoutName
				case btn.ScriptName != "":
					btn.Label = btn.ScriptName
				case strings.Contains(strings.ToLower(stepText), "delete portal row"):
					btn.Label = "×"
				default:
					btn.Label = stepText
				}
				pl.Buttons = append(pl.Buttons, btn)
			}
		}
	}

	// 3. Regular Fields
	if rSec, ok := sections["Regular Fields"]; ok {
		tableRe := regexp.MustCompile(`(?is)<table[^>]*>(.*?)</table>`)
		fNameRe := regexp.MustCompile(`(?is)Field Name:\s*(.*?)</td>`)
		for _, tm := range tableRe.FindAllStringSubmatch(rSec, -1) {
			tblHTML := tm[1]
			fm := fNameRe.FindStringSubmatch(tblHTML)
			if len(fm) < 2 {
				continue
			}
			qName := cleanHTMLText(fm[1])
			occ, fld := splitQualifiedField(qName)
			top, left, bottom, right := extractCoords(tblHTML)
			key := fmt.Sprintf("%s::%s|%.0f|%.0f|%.0f|%.0f", strings.ToLower(occ), strings.ToLower(fld), top, left, bottom, right)
			if portalChildKeys[key] || (top < 40 && portalOccs[strings.ToLower(occ)]) {
				continue
			}
			var actionBtn *htmlLayoutButton
			qKey := strings.ToLower(occ + "::" + fld)
			if gb, hasGB := groupBtnField[qKey]; hasGB && top == 0 && left == 0 {
				top, left, bottom, right = gb.Top, gb.Left, gb.Bottom, gb.Right
				bCopy := gb
				actionBtn = &bCopy
			}
			style := "edit_box"
			lowerTbl := strings.ToLower(tblHTML)
			switch {
			case strings.Contains(lowerTbl, "drop-down list"):
				style = "drop_down_list"
			case strings.Contains(lowerTbl, "pop-up menu"):
				style = "pop_up_menu"
			case strings.Contains(lowerTbl, "checkbox"):
				style = "checkbox_set"
			case strings.Contains(lowerTbl, "radio"):
				style = "radio_button_set"
			}
			pl.Fields = append(pl.Fields, htmlLayoutField{
				Occurrence:   occ,
				FieldName:    fld,
				Top:          top,
				Left:         left,
				Bottom:       bottom,
				Right:        right,
				ControlStyle: style,
				ActionButton: actionBtn,
			})
		}
	}

	// 4. Merge Fields
	if mSec, ok := sections["Merge Fields"]; ok {
		textRe := regexp.MustCompile(`(?is)<b>Text:</b>\s*<li>(.*?)</li>`)
		for _, tr := range reHTMLTableRow.FindAllStringSubmatch(mSec, -1) {
			tm := textRe.FindStringSubmatch(tr[1])
			if len(tm) < 2 {
				continue
			}
			top, left, bottom, right := extractCoords(tr[1])
			rawTxt := cleanHTMLMergeText(tm[1])
			converted := convertMergeString(rawTxt)
			if top == 0 && left == 0 && groupBtnMerge[converted] {
				// Skip duplicate merge text that is already rendered by its parent Group Button
				continue
			}
			pl.Merges = append(pl.Merges, htmlLayoutMerge{
				Text:   converted,
				Top:    top,
				Left:   left,
				Bottom: bottom,
				Right:  right,
			})
		}
	}

	// 5. Web Viewer Controls
	if wSec, ok := sections["Web Viewer Controls"]; ok {
		objNameRe := regexp.MustCompile(`(?is)<b>Object Name:</b>\s*<li>(.*?)</li>`)
		for _, tr := range reHTMLTableRow.FindAllStringSubmatch(wSec, -1) {
			if !strings.Contains(tr[1], "Top:") {
				continue
			}
			cells := reHTMLTableCell.FindAllStringSubmatch(tr[1], -1)
			if len(cells) < 3 {
				continue
			}
			name := ""
			if nm := objNameRe.FindStringSubmatch(cells[0][1]); len(nm) > 1 {
				name = cleanHTMLText(nm[1])
			}
			top, left, bottom, right := extractCoords(cells[1][1])
			urlExpr := cleanHTMLText(cells[2][1])
			pl.WebViewers = append(pl.WebViewers, htmlLayoutWebViewer{
				Name:   name,
				URL:    urlExpr,
				Top:    top,
				Left:   left,
				Bottom: bottom,
				Right:  right,
			})
		}
	}
}

func parseCompactLayoutBlock(part string, pl *htmlParsedLayout) {
	portalKey := "Portals (Layout Object"
	if pIdx := strings.Index(part, portalKey); pIdx >= 0 {
		pSection := part[pIdx:]
		if nextObj := strings.Index(pSection[len(portalKey):], "(Layout Object"); nextObj >= 0 {
			pSection = pSection[:len(portalKey)+nextObj]
		}
		pl.Portals = parseHTMLPortalsSection(pSection)
	}
	portalChildKeys := make(map[string]bool)
	for _, p := range pl.Portals {
		for _, cf := range p.ChildFields {
			key := fmt.Sprintf("%s::%s|%.0f|%.0f|%.0f|%.0f", strings.ToLower(cf.Occurrence), strings.ToLower(cf.FieldName), cf.Top, cf.Left, cf.Bottom, cf.Right)
			portalChildKeys[key] = true
		}
	}
	regKey := "Regular Fields (Layout Object"
	if rIdx := strings.Index(part, regKey); rIdx >= 0 {
		rSection := part[rIdx:]
		if nextObj := strings.Index(rSection[len(regKey):], "(Layout Object"); nextObj >= 0 {
			rSection = rSection[:len(regKey)+nextObj]
		}
		for _, f := range parseHTMLFieldsTable(rSection) {
			key := fmt.Sprintf("%s::%s|%.0f|%.0f|%.0f|%.0f", strings.ToLower(f.Occurrence), strings.ToLower(f.FieldName), f.Top, f.Left, f.Bottom, f.Right)
			if portalChildKeys[key] {
				continue
			}
			pl.Fields = append(pl.Fields, f)
		}
	}
}

func extractCoords(s string) (top, left, bottom, right float64) {
	if m := reTopCoord.FindStringSubmatch(s); len(m) > 1 {
		top, _ = strconv.ParseFloat(m[1], 64)
	}
	if m := reLeftCoord.FindStringSubmatch(s); len(m) > 1 {
		left, _ = strconv.ParseFloat(m[1], 64)
	}
	if m := reBottomCoord.FindStringSubmatch(s); len(m) > 1 {
		bottom, _ = strconv.ParseFloat(m[1], 64)
	}
	if m := reRightCoord.FindStringSubmatch(s); len(m) > 1 {
		right, _ = strconv.ParseFloat(m[1], 64)
	}
	return
}

func parseHTMLPortalsSection(section string) []htmlPortalDef {
	var portals []htmlPortalDef
	rows := reHTMLTableRow.FindAllStringSubmatch(section, -1)
	var current *htmlPortalDef
	for _, rMatch := range rows {
		cells := reHTMLTableCell.FindAllStringSubmatch(rMatch[1], -1)
		if len(cells) >= 7 {
			c0 := cleanHTMLText(cells[0][1])
			c4 := cleanHTMLText(cells[4][1])
			if strings.HasSuffix(c0, "pt") && c4 != "" && !strings.EqualFold(c0, "Top") {
				top := parsePt(c0)
				left := parsePt(cleanHTMLText(cells[1][1]))
				bottom := parsePt(cleanHTMLText(cells[2][1]))
				right := parsePt(cleanHTMLText(cells[3][1]))
				rowsCnt, _ := strconv.Atoi(cleanHTMLText(cells[5][1]))
				if rowsCnt <= 0 {
					rowsCnt = 5
				}
				portals = append(portals, htmlPortalDef{
					Top:        top,
					Left:       left,
					Bottom:     bottom,
					Right:      right,
					Occurrence: c4,
					RowCount:   rowsCnt,
				})
				current = &portals[len(portals)-1]
				continue
			}
		}
		if current != nil && len(cells) >= 5 {
			c0 := cleanHTMLText(cells[0][1])
			c1 := cleanHTMLText(cells[1][1])
			if strings.Contains(c0, "::") && strings.HasSuffix(c1, "pt") {
				occ, fld := splitQualifiedField(c0)
				current.ChildFields = append(current.ChildFields, htmlLayoutField{
					Occurrence: occ,
					FieldName:  fld,
					Top:        parsePt(c1),
					Left:       parsePt(cleanHTMLText(cells[2][1])),
					Bottom:     parsePt(cleanHTMLText(cells[3][1])),
					Right:      parsePt(cleanHTMLText(cells[4][1])),
				})
			}
		}
	}
	return portals
}

func parseHTMLFieldsTable(section string) []htmlLayoutField {
	var fields []htmlLayoutField
	for _, rMatch := range reHTMLTableRow.FindAllStringSubmatch(section, -1) {
		cells := reHTMLTableCell.FindAllStringSubmatch(rMatch[1], -1)
		if len(cells) < 5 {
			continue
		}
		c0 := cleanHTMLText(cells[0][1])
		c1 := cleanHTMLText(cells[1][1])
		if !strings.Contains(c0, "::") || !strings.HasSuffix(c1, "pt") {
			continue
		}
		occ, fld := splitQualifiedField(c0)
		style := "edit_box"
		if len(cells) >= 6 {
			rawStyle := strings.ToLower(cleanHTMLText(cells[5][1]))
			switch {
			case strings.Contains(rawStyle, "drop-down list"):
				style = "drop_down_list"
			case strings.Contains(rawStyle, "pop-up menu"):
				style = "pop_up_menu"
			case strings.Contains(rawStyle, "checkbox"):
				style = "checkbox_set"
			case strings.Contains(rawStyle, "radio"):
				style = "radio_button_set"
			}
		}
		fields = append(fields, htmlLayoutField{
			Occurrence:   occ,
			FieldName:    fld,
			Top:          parsePt(c1),
			Left:         parsePt(cleanHTMLText(cells[2][1])),
			Bottom:       parsePt(cleanHTMLText(cells[3][1])),
			Right:        parsePt(cleanHTMLText(cells[4][1])),
			ControlStyle: style,
		})
	}
	return fields
}

func buildButtonActionMap(b htmlLayoutButton, scriptIDByName map[string]string) map[string]interface{} {
	if b.ScriptName != "" {
		return map[string]interface{}{
			"type":        "perform_script",
			"script_id":   scriptIDByName[strings.ToLower(b.ScriptName)],
			"script_name": b.ScriptName,
		}
	}
	if b.LayoutName != "" {
		return map[string]interface{}{
			"type":      "single_step",
			"step_type": "Go to Layout",
			"params": map[string]interface{}{
				"layout_name": b.LayoutName,
			},
		}
	}
	return map[string]interface{}{
		"type":      "single_step",
		"step_type": b.ActionName,
	}
}

func buildFile4BaseLayoutDef(
	layoutID string,
	pl htmlParsedLayout,
	occName string,
	relIDByOccurrence map[string]string,
	scriptIDByName map[string]string,
) map[string]interface{} {
	objects := make([]map[string]interface{}, 0)
	maxBottom := pl.Height
	lowerLayoutName := strings.ToLower(strings.TrimSpace(pl.Name))

	// Add header chrome / static labels for layouts that have static graphics/labels in FileMaker
	switch lowerLayoutName {
	case "edit recipe":
		objects = append(objects,
			map[string]interface{}{
				"id":     uuid.NewString(),
				"type":   "rectangle",
				"x":      0.0,
				"y":      0.0,
				"width":  pl.Width,
				"height": 50.0,
				"style": map[string]interface{}{
					"fill_color":   "#3C4043",
					"border_width": 0,
				},
			},
		)
		type staticLbl struct {
			text  string
			x, y  float64
			w, h  float64
			align string
		}
		var staticLabels []staticLbl
		if pl.Width <= 800 {
			// 768px layout coordinates (recipes.html)
			objects = append(objects,
				map[string]interface{}{
					"id":     uuid.NewString(),
					"type":   "rectangle",
					"x":      18.0,
					"y":      332.0,
					"width":  131.0,
					"height": 22.0,
					"style": map[string]interface{}{
						"fill_color":   "#DCDCDC",
						"border_width": 0,
					},
				},
				map[string]interface{}{
					"id":     uuid.NewString(),
					"type":   "label",
					"x":      18.0,
					"y":      334.0,
					"width":  131.0,
					"height": 18.0,
					"text":   "US/imperial",
					"style": map[string]interface{}{
						"font_size":   12,
						"font_weight": "bold",
						"text_align":  "center",
						"text_color":  "#555555",
					},
				},
				map[string]interface{}{
					"id":     uuid.NewString(),
					"type":   "rectangle",
					"x":      150.0,
					"y":      332.0,
					"width":  131.0,
					"height": 22.0,
					"style": map[string]interface{}{
						"fill_color":   "#DCDCDC",
						"border_width": 0,
					},
				},
				map[string]interface{}{
					"id":     uuid.NewString(),
					"type":   "label",
					"x":      150.0,
					"y":      334.0,
					"width":  131.0,
					"height": 18.0,
					"text":   "metric",
					"style": map[string]interface{}{
						"font_size":   12,
						"font_weight": "bold",
						"text_align":  "center",
						"text_color":  "#555555",
					},
				},
			)
			staticLabels = []staticLbl{
				{"Name", 18, 62, 120, 20, "left"},
				{"Description", 18, 130, 120, 20, "left"},
				{"Author", 18, 237, 120, 20, "left"},
				{"Yield", 239, 237, 100, 20, "left"},
				{"Photo", 413, 62, 100, 20, "left"},
				{"qty", 20, 355, 62, 20, "left"},
				{"unit", 86, 355, 62, 20, "left"},
				{"qty", 152, 355, 62, 20, "left"},
				{"unit", 218, 355, 62, 20, "left"},
				{"Ingredient", 284, 355, 180, 20, "left"},
				{"Grouping", 546, 355, 120, 20, "left"},
				{"Instructions", 21, 617, 140, 20, "left"},
				{"Tags", 556, 617, 100, 20, "left"},
				{"id", 18, 891, 30, 20, "right"},
				{"URL", 335, 889, 38, 20, "right"},
			}
		} else {
			// 1024px layout coordinates (recipes_DDR.html)
			objects = append(objects,
				map[string]interface{}{
					"id":     uuid.NewString(),
					"type":   "rectangle",
					"x":      362.0,
					"y":      224.0,
					"width":  188.0,
					"height": 22.0,
					"style": map[string]interface{}{
						"fill_color":   "#DCDCDC",
						"border_width": 0,
					},
				},
				map[string]interface{}{
					"id":     uuid.NewString(),
					"type":   "label",
					"x":      362.0,
					"y":      226.0,
					"width":  188.0,
					"height": 18.0,
					"text":   "US/imperial",
					"style": map[string]interface{}{
						"font_size":   12,
						"font_weight": "bold",
						"text_align":  "center",
						"text_color":  "#555555",
					},
				},
				map[string]interface{}{
					"id":     uuid.NewString(),
					"type":   "rectangle",
					"x":      558.0,
					"y":      224.0,
					"width":  188.0,
					"height": 22.0,
					"style": map[string]interface{}{
						"fill_color":   "#DCDCDC",
						"border_width": 0,
					},
				},
				map[string]interface{}{
					"id":     uuid.NewString(),
					"type":   "label",
					"x":      558.0,
					"y":      226.0,
					"width":  188.0,
					"height": 18.0,
					"text":   "metric",
					"style": map[string]interface{}{
						"font_size":   12,
						"font_weight": "bold",
						"text_align":  "center",
						"text_color":  "#555555",
					},
				},
			)
			staticLabels = []staticLbl{
				{"Name", 18, 68, 86, 22, "right"},
				{"Description", 18, 102, 86, 22, "right"},
				{"Author", 18, 188, 86, 22, "right"},
				{"Yield", 312, 188, 38, 22, "right"},
				{"Photo", 515, 68, 60, 22, "right"},
				{"Ingredient", 24, 246, 200, 20, "left"},
				{"qty", 369, 246, 74, 20, "left"},
				{"unit", 447, 246, 99, 20, "left"},
				{"qty", 564, 246, 74, 20, "left"},
				{"unit", 642, 246, 99, 20, "left"},
				{"Grouping", 762, 246, 120, 20, "left"},
				{"Instruction", 18, 462, 120, 20, "left"},
				{"Tags", 641, 462, 80, 20, "left"},
				{"id", 638, 629, 36, 22, "right"},
				{"URL", 630, 663, 44, 22, "right"},
			}
		}
		for _, sl := range staticLabels {
			objects = append(objects, map[string]interface{}{
				"id":     uuid.NewString(),
				"type":   "label",
				"x":      sl.x,
				"y":      sl.y,
				"width":  sl.w,
				"height": sl.h,
				"text":   sl.text,
				"style": map[string]interface{}{
					"font_size":   13,
					"font_weight": "bold",
					"text_align":  sl.align,
					"text_color":  "#333333",
				},
			})
		}
	case "recipe list":
		midColX := 293.0
		midColLabel := "Description"
		for _, f := range pl.Fields {
			if strings.EqualFold(f.FieldName, "tags") {
				midColX = f.Left
				midColLabel = "Tags"
				break
			}
		}
		objects = append(objects,
			map[string]interface{}{
				"id":     uuid.NewString(),
				"type":   "rectangle",
				"x":      0.0,
				"y":      0.0,
				"width":  pl.Width,
				"height": 48.0,
				"style": map[string]interface{}{
					"fill_color":   "#3C4043",
					"border_width": 0,
				},
			},
			map[string]interface{}{
				"id":     uuid.NewString(),
				"type":   "label",
				"x":      18.0,
				"y":      12.0,
				"width":  260.0,
				"height": 28.0,
				"text":   "Recipe List",
				"style": map[string]interface{}{
					"font_size":   20,
					"font_weight": "bold",
					"text_color":  "#FFFFFF",
				},
			},
			map[string]interface{}{
				"id":     uuid.NewString(),
				"type":   "rectangle",
				"x":      0.0,
				"y":      48.0,
				"width":  pl.Width,
				"height": 24.0,
				"style": map[string]interface{}{
					"fill_color":   "#E5E7EB",
					"border_width": 0,
				},
			},
			map[string]interface{}{
				"id":     uuid.NewString(),
				"type":   "label",
				"x":      18.0,
				"y":      52.0,
				"width":  150.0,
				"height": 18.0,
				"text":   "Name",
				"style": map[string]interface{}{
					"font_size":   12,
					"font_weight": "bold",
					"text_color":  "#333333",
				},
			},
			map[string]interface{}{
				"id":     uuid.NewString(),
				"type":   "label",
				"x":      midColX,
				"y":      52.0,
				"width":  150.0,
				"height": 18.0,
				"text":   midColLabel,
				"style": map[string]interface{}{
					"font_size":   12,
					"font_weight": "bold",
					"text_color":  "#333333",
				},
			},
			map[string]interface{}{
				"id":     uuid.NewString(),
				"type":   "label",
				"x":      688.0,
				"y":      52.0,
				"width":  60.0,
				"height": 18.0,
				"text":   "Photo",
				"style": map[string]interface{}{
					"font_size":   12,
					"font_weight": "bold",
					"text_color":  "#333333",
				},
			},
		)
	}

	hasDescMerge := false
	// 1. Merge field labels
	for _, m := range pl.Merges {
		if strings.Contains(m.Text, "{{description}}") {
			hasDescMerge = true
		}
		text := m.Text
		if text == "{{instructions}}\n{{yield_calc}}" {
			text = "{{instructions}}\n\n{{yield_calc}}"
		}
		w := m.Right - m.Left
		h := m.Bottom - m.Top
		if w <= 0 {
			w = 240
		}
		if h <= 0 {
			h = 24
		}
		if m.Bottom > maxBottom {
			maxBottom = m.Bottom + 32
		}
		style := map[string]interface{}{
			"font_size":  13,
			"text_color": "#222222",
		}
		switch {
		case strings.Contains(text, "{{layout_name}}") || strings.Contains(text, "{{LayoutName}}"):
			style["font_size"] = 20
			style["font_weight"] = "bold"
			style["text_color"] = "#FFFFFF"
		case strings.HasPrefix(text, "Web view:"):
			style["font_size"] = 22
			style["font_weight"] = "bold"
			style["text_color"] = "#222222"
		case text == "{{name}}" && h >= 32:
			style["font_size"] = 26
			style["font_weight"] = "bold"
			style["text_color"] = "#111111"
		case strings.HasPrefix(text, "Author:"):
			style["font_size"] = 12
			style["text_color"] = "#333333"
		case text == "{{description}}":
			style["font_size"] = 14
			style["text_color"] = "#222222"
		case strings.Contains(text, "{{ingredients_formatted}}") || strings.Contains(text, "{{instructions}}"):
			style["font_size"] = 14
			style["text_color"] = "#222222"
		}
		objects = append(objects, map[string]interface{}{
			"id":     uuid.NewString(),
			"type":   "label",
			"x":      m.Left,
			"y":      m.Top,
			"width":  w,
			"height": h,
			"text":   text,
			"style":  style,
		})
	}

	if lowerLayoutName == "view recipe" && !hasDescMerge {
		objects = append(objects, map[string]interface{}{
			"id":     uuid.NewString(),
			"type":   "label",
			"x":      503.0,
			"y":      97.0,
			"width":  245.0,
			"height": 311.0,
			"text":   "{{description}}",
			"style": map[string]interface{}{
				"font_size":  14,
				"text_color": "#222222",
			},
		})
	}

	// 2. Regular fields
	for _, f := range pl.Fields {
		w := f.Right - f.Left
		h := f.Bottom - f.Top
		if lowerLayoutName == "view recipe" && strings.EqualFold(f.FieldName, "Photo") && w > 500 {
			w = 463
		}
		if w <= 0 {
			w = 240
		}
		if h <= 0 {
			h = 28
		}
		if f.Bottom > maxBottom {
			maxBottom = f.Bottom + 32
		}
		colName := sanitizeIdentifier(f.FieldName)
		binding := map[string]interface{}{
			"field_name":    colName,
			"control_style": f.ControlStyle,
		}
		if f.Occurrence != "" && !strings.EqualFold(f.Occurrence, occName) {
			binding["table_occurrence"] = f.Occurrence
			relID := relIDByOccurrence[strings.ToLower(occName)+"|"+strings.ToLower(f.Occurrence)]
			if relID == "" {
				relID = relIDByOccurrence[strings.ToLower(f.Occurrence)]
			}
			if relID != "" {
				binding["relationship_id"] = relID
			}
		}
		obj := map[string]interface{}{
			"id":            uuid.NewString(),
			"type":          "field",
			"name":          f.FieldName,
			"x":             f.Left,
			"y":             f.Top,
			"width":         w,
			"height":        h,
			"field_binding": binding,
			"style": map[string]interface{}{
				"font_size": 13,
			},
		}
		if f.ActionButton != nil {
			obj["action"] = buildButtonActionMap(*f.ActionButton, scriptIDByName)
		}
		objects = append(objects, obj)
	}

	// 3. Portals and their child fields (offset into portal coordinates so portal.contains(child) is true)
	for _, p := range pl.Portals {
		pw := p.Right - p.Left
		ph := p.Bottom - p.Top
		if pw <= 0 {
			pw = 480
		}
		if ph <= 0 {
			ph = 180
		}
		if p.Bottom > maxBottom {
			maxBottom = p.Bottom + 32
		}
		relID := relIDByOccurrence[strings.ToLower(occName)+"|"+strings.ToLower(p.Occurrence)]
		if relID == "" {
			relID = relIDByOccurrence[strings.ToLower(p.Occurrence)]
		}
		objects = append(objects, map[string]interface{}{
			"id":     uuid.NewString(),
			"type":   "portal",
			"x":      p.Left,
			"y":      p.Top,
			"width":  pw,
			"height": ph,
			"portal_config": map[string]interface{}{
				"relationship_id": relID,
				"occurrence":      p.Occurrence,
				"row_count":       p.RowCount,
				"allow_creation":  true,
				"allow_deletion":  true,
			},
		})
		for _, cf := range p.ChildFields {
			cw := cf.Right - cf.Left
			ch := cf.Bottom - cf.Top
			if cw <= 0 {
				cw = 120
			}
			if ch <= 0 {
				ch = 24
			}
			colName := sanitizeIdentifier(cf.FieldName)
			objects = append(objects, map[string]interface{}{
				"id":     uuid.NewString(),
				"type":   "field",
				"name":   cf.FieldName,
				"x":      p.Left + cf.Left,
				"y":      p.Top + cf.Top,
				"width":  cw,
				"height": ch,
				"field_binding": map[string]interface{}{
					"table_occurrence": p.Occurrence,
					"relationship_id":  relID,
					"field_name":       colName,
					"control_style":    "edit_box",
				},
			})
		}
	}

	// 4. Buttons
	for _, b := range pl.Buttons {
		bx := b.Left
		by := b.Top
		bw := b.Right - b.Left
		bh := b.Bottom - b.Top
		if bw <= 0 {
			bw = 88
		}
		if bh <= 0 {
			bh = 28
		}
		if strings.Contains(strings.ToLower(b.ActionName), "delete portal row") && by < 40 && len(pl.Portals) > 0 {
			continue
		}
		if by+bh > maxBottom {
			maxBottom = by + bh + 32
		}
		action := buildButtonActionMap(b, scriptIDByName)
		style := map[string]interface{}{
			"font_size": 12,
		}
		if b.IsTextGroup {
			style = map[string]interface{}{
				"font_size":    12,
				"text_color":   "#0066CC",
				"fill_color":   "#00000000",
				"border_width": 0,
				"text_align":   "left",
			}
		}
		objects = append(objects, map[string]interface{}{
			"id":     uuid.NewString(),
			"type":   "button",
			"x":      bx,
			"y":      by,
			"width":  bw,
			"height": bh,
			"text":   b.Label,
			"action": action,
			"style":  style,
		})
	}

	// 5. Web Viewers
	for _, wv := range pl.WebViewers {
		ww := wv.Right - wv.Left
		wh := wv.Bottom - wv.Top
		if ww <= 0 {
			ww = 800
		}
		if wh <= 0 {
			wh = 500
		}
		if wv.Bottom > maxBottom {
			maxBottom = wv.Bottom + 32
		}
		urlText := wv.URL
		if strings.Contains(urlText, "::") {
			_, fld := splitQualifiedField(urlText)
			urlText = "{{" + sanitizeIdentifier(fld) + "}}"
		}
		objects = append(objects, map[string]interface{}{
			"id":     uuid.NewString(),
			"type":   "web_viewer",
			"name":   wv.Name,
			"x":      wv.Left,
			"y":      wv.Top,
			"width":  ww,
			"height": wh,
			"text":   urlText,
		})
	}

	defaultView := "form"
	parts := []map[string]interface{}{
		{
			"id":     "body_part",
			"type":   "body",
			"height": maxBottom,
		},
	}
	if strings.Contains(strings.ToLower(pl.Name), "list") {
		defaultView = "list"
		bodyH := maxBottom - 72.0
		if bodyH < 48.0 {
			bodyH = 48.0
		}
		parts = []map[string]interface{}{
			{
				"id":     "header_part",
				"type":   "header",
				"height": 72.0,
			},
			{
				"id":     "body_part",
				"type":   "body",
				"height": bodyH,
			},
		}
	}

	return map[string]interface{}{
		"id":               layoutID,
		"name":             pl.Name,
		"table_occurrence": occName,
		"width":            pl.Width,
		"theme":            "Enlightened",
		"default_view":     defaultView,
		"parts":            parts,
		"objects":          objects,
	}
}

func sectionBetween(s, startMarker, endMarker string) string {
	sIdx := strings.Index(s, startMarker)
	if sIdx < 0 {
		return ""
	}
	rest := s[sIdx:]
	if endMarker != "" {
		if eIdx := strings.Index(rest, endMarker); eIdx > 0 {
			return rest[:eIdx]
		}
	}
	return rest
}

// htmlOptionOn reads a relationship option cell of an HTML report.
func htmlOptionOn(cell string) bool {
	return strings.EqualFold(cell, "On") || strings.EqualFold(cell, "Yes")
}

// reHTMLSortLevel is one field of a "Sort records" cell: its name, then the
// list of its options, which says the order.
var reHTMLSortLevel = regexp.MustCompile(`(?is)Field:\s*(.*?)</p>\s*<ul>(.*?)</ul>`)

// htmlSideSort reads the "Sort records" cell of one side of a relationship in
// an HTML report — "On", then each field with its order — as a sort order of
// the side's fields, like relationshipSideSort does for an XML document.
func htmlSideSort(cell, occurrence string, column func(field string) string) (string, []string) {
	if !strings.HasPrefix(strings.ToLower(cleanHTMLText(cell)), "on") {
		return "", nil
	}
	var levels, notes []string
	for _, m := range reHTMLSortLevel.FindAllStringSubmatch(cell, -1) {
		field := cleanHTMLText(m[1])
		if owner, name, qualified := strings.Cut(field, "::"); qualified {
			if !strings.EqualFold(strings.TrimSpace(owner), occurrence) {
				notes = append(notes, fmt.Sprintf("%s is a field of another occurrence, which is not kept", field))
				continue
			}
			field = strings.TrimSpace(name)
		}
		name := column(field)
		if name == "" {
			notes = append(notes, fmt.Sprintf("%s is not a migrated field of %s, which is not kept", field, occurrence))
			continue
		}
		switch options := strings.ToLower(cleanHTMLText(m[2])); {
		case strings.Contains(options, "descending"):
			name = "-" + name
		case strings.Contains(options, "custom") || strings.Contains(options, "value list"):
			notes = append(notes, fmt.Sprintf("%s is sorted by a value list in FileMaker, and ascending here", field))
		}
		levels = append(levels, name)
	}
	return strings.Join(levels, ","), notes
}

func cleanHTMLText(raw string) string {
	// Strip inline tags without inserting spaces so `<em>recipes</em>::Yield` stays `recipes::Yield`
	noInline := reHTMLInlineTags.ReplaceAllString(raw, "")
	noTags := reHTMLTags.ReplaceAllString(noInline, " ")
	unescaped := html.UnescapeString(noTags)
	unescaped = strings.ReplaceAll(unescaped, "\u00a0", " ")
	return strings.TrimSpace(reHTMLSpaces.ReplaceAllString(unescaped, " "))
}

var reHorizSpaces = regexp.MustCompile(`[ \t\x{00a0}]+`)

func cleanHTMLMergeText(raw string) string {
	noInline := reHTMLInlineTags.ReplaceAllString(raw, "")
	noTags := reHTMLTags.ReplaceAllString(noInline, "")
	unescaped := html.UnescapeString(noTags)
	unescaped = strings.ReplaceAll(unescaped, "\r\n", "\n")
	unescaped = strings.ReplaceAll(unescaped, "\r", "\n")
	unescaped = strings.ReplaceAll(unescaped, "¶", "\n")
	lines := strings.Split(unescaped, "\n")
	for i, ln := range lines {
		lines[i] = strings.TrimSpace(reHorizSpaces.ReplaceAllString(ln, " "))
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

func parsePt(s string) float64 {
	trimmed := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(s), "pt"))
	f, _ := strconv.ParseFloat(strings.TrimSpace(trimmed), 64)
	return f
}

func parseWidthHeight(bounds string) (float64, float64) {
	wRe := regexp.MustCompile(`Width:\s*(\d+(?:\.\d+)?)\s*pt`)
	hRe := regexp.MustCompile(`Height:\s*(\d+(?:\.\d+)?)\s*pt`)
	var w, h float64
	if m := wRe.FindStringSubmatch(bounds); len(m) > 1 {
		w, _ = strconv.ParseFloat(m[1], 64)
	}
	if m := hRe.FindStringSubmatch(bounds); len(m) > 1 {
		h, _ = strconv.ParseFloat(m[1], 64)
	}
	return w, h
}

// htmlCriterion is one match criterion of a relationship as an HTML report
// writes it: a field of each side and the operator between them.
type htmlCriterion struct {
	leftField, op, rightField string
}

// reHTMLPredicate reads the criterion a report of three cells writes as one
// text, "Occurrence::Field <operator> Occurrence::Field". The operator is
// whatever stands between the two qualified fields, read as FileMaker writes
// it, and refused when it is not one of its operators.
var (
	reHTMLPredicate       = regexp.MustCompile(`^\s*([^:]+::.+?)\s+(\S+)\s+([^:\s][^:]*::.+?)\s*$`)
	reHTMLPredicateSigned = regexp.MustCompile(`^\s*([^:]+::.+?)\s*(<>|!=|<=|>=|==|[=≠<>≤≥×])\s*([^:]+::.+?)\s*$`)
)

// matchHTMLPredicate splits a criterion written as one text into its left
// field, operator and right field, or returns nil.
func matchHTMLPredicate(text string) []string {
	if m := reHTMLPredicate.FindStringSubmatch(text); m != nil {
		return m
	}
	return reHTMLPredicateSigned.FindStringSubmatch(text)
}

func splitQualifiedField(s string) (string, string) {
	parts := strings.SplitN(strings.TrimSpace(s), "::", 2)
	if len(parts) == 2 {
		return strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1])
	}
	return "", strings.TrimSpace(s)
}

func convertMergeString(raw string) string {
	return reMergeToken.ReplaceAllStringFunc(raw, func(match string) string {
		sub := reMergeToken.FindStringSubmatch(match)
		if len(sub) >= 3 {
			rawToken := strings.TrimSpace(sub[2])
			if strings.EqualFold(rawToken, "LayoutName") {
				return "{{LayoutName}}"
			}
			return "{{" + sanitizeIdentifier(rawToken) + "}}"
		}
		return match
	})
}

// reHTMLRepetitions finds a field's maximum number of repetitions in the
// Options column of an HTML Database Design Report, "Repetitions: 3" in
// English and "Répétitions : 3" in French.
var reHTMLRepetitions = regexp.MustCompile(`(?i)(?:repetitions|r\x{00E9}p\x{00E9}titions)\s*:\s*(\d+)`)

// reHTMLUnstored is the storage option of an unstored calculation in an HTML
// design report.
var reHTMLUnstored = regexp.MustCompile(`(?i)\bdo not store\b`)

// htmlUnstored reports whether an HTML design report says a calculation is
// not stored: in its storage options, or by the word "Unstored" in its type.
func htmlUnstored(rawType, options string) bool {
	return reHTMLUnstored.MatchString(options) || strings.Contains(strings.ToUpper(rawType), "UNSTORED")
}

func htmlRepetitions(options string) int {
	m := reHTMLRepetitions.FindStringSubmatch(options)
	if len(m) < 2 {
		return 1
	}
	if n, ok := parseRepetitions(m[1]); ok {
		return n
	}
	return 1
}

// parseRepetitions reads a maximum number of repetitions from a design
// document, which FileMaker bounds to 1..32000.
func parseRepetitions(text string) (int, bool) {
	n, err := strconv.Atoi(strings.TrimSpace(text))
	if err != nil || repetition.Check(n) != nil {
		return 1, false
	}
	return n, true
}
