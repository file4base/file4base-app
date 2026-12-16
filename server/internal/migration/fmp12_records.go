package migration

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"strconv"
	"strings"

	"github.com/file4base/file4base-app/server/internal/calc"
	"github.com/file4base/file4base-app/server/internal/data"
	"github.com/file4base/file4base-app/server/internal/dataio"
	"github.com/file4base/file4base-app/server/internal/dbal"
	"github.com/file4base/file4base-app/server/internal/repetition"
	"github.com/file4base/file4base-app/server/internal/schema"
)

// MigrationXMLLimits are the per-table FMPXMLRESULT limits used during
// migration (#282), replacing dataio.DefaultLimits() (25 MiB / 100,000 rows).
var MigrationXMLLimits = dataio.Limits{
	MaxBytes:   2 << 30, // 2 GiB (int64, safe on 32-bit ARM)
	MaxRows:    5_000_000,
	MaxColumns: 2048,
}

type xmlDatasetInput struct {
	key      string
	inline   string
	filePath string
}

func collectXMLDatasets(req MigrationRequest) []xmlDatasetInput {
	var out []xmlDatasetInput
	for k, v := range req.DataFiles {
		if strings.TrimSpace(v) == "" {
			continue
		}
		out = append(out, xmlDatasetInput{key: k, inline: v})
	}
	for k, p := range req.dataFilePaths {
		if strings.TrimSpace(p) == "" {
			continue
		}
		out = append(out, xmlDatasetInput{key: k, filePath: p})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].key != out[j].key {
			return out[i].key < out[j].key
		}
		return out[i].filePath < out[j].filePath
	})
	return out
}

func parseMigrationXMLDataset(ds xmlDatasetInput) (*dataio.Table, error) {
	if ds.filePath != "" {
		f, err := os.Open(ds.filePath)
		if err != nil {
			return nil, err
		}
		defer f.Close()

		var sniff [4096]byte
		n, err := io.ReadFull(f, sniff[:])
		if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
			return nil, err
		}
		if IsFMP12Binary(ds.key, sniff[:n]) {
			return nil, ErrBinaryFMP12
		}
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return nil, err
		}
		parsed, err := dataio.ParseFMPXMLResult(f, MigrationXMLLimits)
		if err == nil || !errors.Is(err, dataio.ErrNotFMPXMLResult) {
			return parsed, err
		}
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return nil, err
		}
		raw, err := io.ReadAll(io.LimitReader(f, MigrationXMLLimits.MaxBytes+1))
		if err != nil {
			return nil, err
		}
		if int64(len(raw)) > MigrationXMLLimits.MaxBytes {
			return nil, fmt.Errorf("%w: exceeds the limit of %d bytes", dataio.ErrSourceTooLarge, MigrationXMLLimits.MaxBytes)
		}
		return dataio.Parse(raw, dataio.Options{Format: dataio.FormatXML, Limits: MigrationXMLLimits})
	}

	xmlContent := strings.TrimSpace(ds.inline)
	if IsFMP12Binary(ds.key, []byte(xmlContent)) {
		return nil, ErrBinaryFMP12
	}
	parsed, err := dataio.ParseFMPXMLResult(strings.NewReader(xmlContent), MigrationXMLLimits)
	if err == nil || !errors.Is(err, dataio.ErrNotFMPXMLResult) {
		return parsed, err
	}
	return dataio.Parse([]byte(xmlContent), dataio.Options{Format: dataio.FormatXML, Limits: MigrationXMLLimits})
}

// populateDataRows populates tableRows from optional FMPXMLRESULT data files
// and/or an attached binary .fmp12 file (base64-encoded in req.FMP12Base64).
func populateDataRows(
	req MigrationRequest,
	canonicalTableName map[string]string,
	tableIDByName map[string]string,
	colTypeByTableCol map[string]string,
	repsByTableCol map[string]int,
	fmpTableMeta map[int]string,
	fmpTableRawNames map[int]string,
	fmpFieldMeta map[int]map[int]htmlFieldMeta,
	designFileName string,
	tableRows map[string][]map[string]interface{},
	report *ConversionReport,
	fieldNamesByTable map[string]*fieldNameMap,
) error {
	// 1. Parse optional FMPXMLRESULT / XML data files per table
	if xmlDatasets := collectXMLDatasets(req); len(xmlDatasets) > 0 {
		seenTargets := map[string]bool{}
		for _, ds := range xmlDatasets {
			rawTableKey := ds.key
			sqlTable := canonicalTableName[strings.ToLower(strings.TrimSpace(rawTableKey))]
			if sqlTable == "" {
				sqlTable = sanitizeIdentifier(rawTableKey)
			}
			if tableIDByName[sqlTable] == "" {
				addReportItem(report, ReportItem{
					Category:   CategoryRejected,
					Domain:     "data",
					SourceName: rawTableKey,
					Detail:     fmt.Sprintf("Data file targeting unknown table %q was rejected", rawTableKey),
				})
				continue
			}
			if seenTargets[sqlTable] {
				addReportItem(report, ReportItem{
					Category:   CategoryRejected,
					Domain:     "data",
					SourceName: rawTableKey,
					TargetName: sqlTable,
					Detail:     fmt.Sprintf("Duplicate data file for table %q was rejected", sqlTable),
				})
				continue
			}
			seenTargets[sqlTable] = true
			parsed, err := parseMigrationXMLDataset(ds)
			if err != nil {
				if errors.Is(err, ErrBinaryFMP12) {
					return ErrBinaryFMP12
				}
				addReportItem(report, ReportItem{
					Category:   CategoryRejected,
					Domain:     "data",
					SourceName: rawTableKey,
					TargetName: sqlTable,
					Detail:     fmt.Sprintf("Failed parsing FMPXMLRESULT / XML records: %v", err),
				})
				continue
			}
			if parsed.Truncated {
				addReportItem(report, ReportItem{
					Category:   CategoryRejected,
					Domain:     "data",
					SourceName: rawTableKey,
					TargetName: sqlTable,
					Detail:     fmt.Sprintf("FMPXMLRESULT / XML dataset exceeds the migration row limit (%d rows); no rows from this dataset were accepted", MigrationXMLLimits.MaxRows),
				})
				continue
			}
			locale, err := parseSourceLocale(req.SourceLocale)
			if err != nil {
				return err
			}
			rows := make([]map[string]interface{}, 0, len(parsed.Rows))
			rejectedCells := 0
			unnumbered := 0
			seen := map[int64]bool{}
			for rowIdx, rawRow := range parsed.Rows {
				rec := make(map[string]interface{})
				// The record keeps the record ID and modification count
				// FileMaker gave it (RECORDID, MODID); one the file does
				// not give, or gives another record too, is given a new ID,
				// after the others (#208).
				recordID, hasID := xmlRecordNumber(parsed.RecordIDs, rowIdx)
				if !hasID || recordID == 0 || seen[recordID] {
					recordID, hasID = 0, false
					unnumbered++
				}
				seen[recordID] = true
				modID, hasModID := xmlRecordNumber(parsed.ModIDs, rowIdx)
				if hasID || hasModID {
					schema.SetRecordIdentity(rec, recordID, modID)
				}
				for colIdx, colHeader := range parsed.Columns {
					if colIdx >= len(rawRow) {
						continue
					}
					// The cell keeps the spaces the export wrote: trimming
					// someone's data is not the migration's business (#90).
					valStr := rawRow[colIdx]
					if valStr == "" {
						continue // nothing to write; the record is kept all the same
					}
					colName := sanitizeIdentifier(colHeader)
					if names := fieldNamesByTable[sqlTable]; names != nil {
						resolved, ok := names.resolve(colHeader)
						if !ok {
							rejectedCells++
							addReportItem(report, ReportItem{Category: CategoryRejected, Domain: "data", SourceName: colHeader,
								TargetName: sqlTable, Detail: "Exported field does not exist in the source design; its value was not imported"})
							continue
						}
						colName = resolved
					}
					fType := colTypeByTableCol[sqlTable+"."+colName]
					if fType != "TEXT" && strings.TrimSpace(valStr) == "" {
						continue
					}
					if fType == "CALCULATION" || fType == "SUMMARY" {
						continue // Server calculation engine computes these
					}
					// A repeating field's DATA elements arrive joined by the
					// group separator (see dataio): each is its own value.
					parts := []string{valStr}
					if reps := repsByTableCol[sqlTable+"."+colName]; reps > 1 {
						parts = splitRepetitions(valStr, reps)
					}
					for rep, part := range parts {
						if part == "" || (fType != "TEXT" && strings.TrimSpace(part) == "") {
							continue
						}
						key := repetition.Key(colName, rep+1)
						var value interface{}
						var original string
						if locale != nil && (fType == "NUMBER" || fType == "DATE" || fType == "TIMESTAMP") {
							// FMPXMLRESULT writes its dates month first whatever
							// the file's locale; its numbers as the field holds them.
							value, original, err = interpretSourceValue(part, fType, locale, data.DateMDY)
						} else {
							value, err = coerceSourceValue(part, fType)
						}
						if err != nil {
							rejectedCells++
							detail := fmt.Sprintf("Value %q was not imported: %v", part, err)
							if locale == nil && !errors.Is(err, errSourceRepetitions) {
								detail += "; name the source file's locale (source_locale) to migrate it with its original text"
							}
							addReportItem(report, ReportItem{
								Category:   CategoryRejected,
								Domain:     "data",
								SourceName: fmt.Sprintf("%s row %d, %s", rawTableKey, rowIdx+1, colHeader),
								TargetName: sqlTable + "." + key,
								Detail:     detail,
							})
							continue
						}
						// The original text is kept for the first repetition
						// only: the store of original texts (#124) is by field.
						if original != "" && rep == 0 {
							addSourceText(rec, colName, original)
						}
						rec[key] = value
					}
				}
				// A record every exported field of which is blank is still a
				// record, and it is counted as one (#90).
				rows = append(rows, rec)
			}
			report.Counts.RecordsDetected += len(rows)
			detail := fmt.Sprintf("Parsed %d records from FMPXMLRESULT dataset", len(rows))
			if rejectedCells > 0 {
				addReportItem(report, ReportItem{Category: CategoryRejected, Domain: "data", SourceName: rawTableKey,
					TargetName: sqlTable, Detail: fmt.Sprintf("Dataset has %d records and %d unrepresentable value(s); no rows from this dataset are ready", len(rows), rejectedCells)})
				continue
			}
			tableRows[sqlTable] = rows
			report.Counts.RecordsReady += len(rows)
			addReportItem(report, ReportItem{
				Category:   CategoryPreserved,
				Domain:     "data",
				SourceName: rawTableKey,
				TargetName: sqlTable,
				Detail:     detail,
			})
			reportUnnumberedRecords(report, rawTableKey, sqlTable, unnumbered)
			if unnumbered > 0 {
				report.Counts.RecordsRenumbered += unnumbered
				report.RecordIdentityWarnings = append(report.RecordIdentityWarnings, TableIdentityWarning{
					Table:             sqlTable,
					Source:            "xml",
					TotalRecords:      len(rows),
					RenumberedRecords: unnumbered,
					ModIDsPreserved:   true,
					Detail: fmt.Sprintf("%d of %d record(s) in table %q did not carry a unique valid RECORDID and will be assigned new recordId values after the numbered records",
						unnumbered, len(rows), sqlTable),
				})
			}
			reportSourceTexts(report, rawTableKey, sqlTable, rows, locale)
		}
	}

	// 2. Extract records & embedded container blobs from optional binary .fmp12 (HBAM2)
	if len(req.nativeData) > 0 || strings.TrimSpace(req.FMP12Base64) != "" {
		rawBytes := req.nativeData
		if len(rawBytes) == 0 {
			var err error
			rawBytes, err = base64.StdEncoding.DecodeString(strings.TrimSpace(req.FMP12Base64))
			if err != nil {
				return fmt.Errorf("invalid base64 in fmp12_base64: %w", err)
			}
		}
		if len(fmpTableMeta) == 0 {
			// Records in a .fmp12 are addressed by the numeric table and field
			// ids of the design it belongs to; without them the attachment
			// cannot be read, and saying so beats reporting a data-bearing
			// migration as complete with no records (#91).
			addReportItem(report, ReportItem{
				Category:   CategoryRejected,
				Domain:     "data",
				SourceName: "fmp12_binary",
				Detail:     "The attached .fmp12 could not be read: this design document carries no table and field ids to address its records by. Export the records as FMPXMLRESULT, or supply the HTML Database Design Report of the same solution.",
			})
			addReportItem(report, ReportItem{
				Category:   CategoryManualActionRequired,
				Domain:     "data",
				SourceName: "fmp12_binary",
				Detail:     "Import the records separately (FMPXMLRESULT per table), or rerun the migration with the HTML design report that carries the ids the binary is keyed by",
			})
			return nil
		}
		locale, err := parseSourceLocale(req.SourceLocale)
		if err != nil {
			return err
		}
		extResolver := req.externalContainerResolver
		if extResolver == nil && len(req.ExternalFiles) > 0 {
			extResolver, err = buildMapExternalResolver(req.ExternalFiles)
			if err != nil {
				return err
			}
		}
		cStats := &containerStats{ReconstructedByTbl: map[string]int{}}
		nulStripped := 0
		unnumbered := map[string]int{}
		extracted, containersCount, err := extractFMP12Records(rawBytes, fmpTableMeta, fmpFieldMeta, colTypeByTableCol,
			nativeReadOptions{
				dateOrder:        req.NativeDateOrder,
				locale:           locale,
				nulStripped:      &nulStripped,
				tableRawNames:    fmpTableRawNames,
				designFileName:   designFileName,
				nativeFileName:   req.NativeFileName,
				externalResolver: extResolver,
				containers:       cStats,
				recordIDs:        unnumbered,
			})
		if err == nil && nulStripped > 0 {
			addReportItem(report, ReportItem{
				Category:   CategoryTranslated,
				Domain:     "data",
				SourceName: "fmp12_binary",
				Detail: fmt.Sprintf("%d Text value(s) held NUL characters, which the target cannot store; "+
					"the NUL characters were removed and the rest of each value kept", nulStripped),
			})
		}
		report.Counts.ContainerCellsDetected += cStats.CellsDetected
		report.Counts.ContainerFilesReconstructed += cStats.FilesReconstructed
		report.Counts.ContainerFilesMissing += cStats.FilesMissing
		report.Counts.ContainerFilesLost += cStats.FilesLost
		for _, miss := range cStats.Missing {
			detail := fmt.Sprintf("Container cell %s.%s (row %d) could not be migrated: %s", miss.Table, miss.Column, miss.RowNum, miss.Reason)
			category := CategoryRejected
			if miss.RefPath != "" {
				detail = fmt.Sprintf("External container file %q referenced by %s.%s (row %d) is missing", miss.RefPath, miss.Table, miss.Column, miss.RowNum)
			}
			if miss.Lost {
				category = CategoryManualActionRequired
				detail = fmt.Sprintf("Container cell %s.%s (row %d) was migrated empty: its data is not in the file in full (%s). "+
					"The rest of the record was migrated; insert the file again if it is still needed", miss.Table, miss.Column, miss.RowNum, miss.Reason)
			}
			if miss.ByReference {
				category = CategoryUnsupported
				detail = fmt.Sprintf("Container cell %s.%s (row %d) stored only a reference to %q, which was not supplied; "+
					"the cell was migrated empty. Insert the file again if it is still needed", miss.Table, miss.Column, miss.RowNum, miss.RefPath)
			}
			addReportItem(report, ReportItem{
				Category:   category,
				Domain:     "data",
				SourceName: fmt.Sprintf("%s.%s (row %d)", miss.Table, miss.Column, miss.RowNum),
				TargetName: miss.Table + "." + miss.Column,
				Detail:     detail,
			})
		}
		if err != nil {
			detail := fmt.Sprintf("Failed extracting records from .fmp12 binary: %v", err)
			if _, ok := err.(*nativeCatalogMismatchError); ok {
				detail = err.Error()
			} else if issue, ok := err.(*nativeValueError); ok {
				report.Counts.RecordsDetected += issue.Records
				if locale == nil && (issue.Counts["NUMBER"] > 0 || issue.Counts["DATE"] > 0 || issue.Counts["TIMESTAMP"] > 0 || issue.Counts["NUL_TEXT"] > 0) {
					detail += "; name the source file's locale (source_locale) to migrate permissive Number, Date and " +
						"Time values with their original text and remove NUL characters from Text instead of refusing them"
				}
			}
			addReportItem(report, ReportItem{
				Category:   CategoryRejected,
				Domain:     "data",
				SourceName: "fmp12_binary",
				Detail:     detail,
			})
		} else {
			tableNames := make([]string, 0, len(extracted))
			for k := range extracted {
				tableNames = append(tableNames, k)
			}
			sort.Strings(tableNames)
			extractedTotal := 0
			for _, tbl := range tableNames {
				extractedTotal += len(extracted[tbl])
			}
			report.Counts.RecordsDetected += extractedTotal
			if extractedTotal == 0 {
				addReportItem(report, ReportItem{
					Category:   CategoryRejected,
					Domain:     "data",
					SourceName: "fmp12_binary",
					Detail:     "The attached .fmp12 was read but held no records this design's tables could be matched to; no record was migrated from it",
				})
			}
			for _, tbl := range tableNames {
				rows := extracted[tbl]
				if len(rows) == 0 {
					continue
				}
				tableRows[tbl] = append(tableRows[tbl], rows...)
				report.Counts.RecordsReady += len(rows)
				detail := fmt.Sprintf("Extracted %d records from the native .fmp12 page tree", len(rows))
				if containersCount[tbl] > 0 {
					detail = fmt.Sprintf("Extracted %d records (including %d reconstructed container file(s)) from the native .fmp12 page tree", len(rows), containersCount[tbl])
				}
				addReportItem(report, ReportItem{
					Category:   CategoryPreserved,
					Domain:     "data",
					SourceName: tbl + " (.fmp12)",
					TargetName: tbl,
					Detail:     detail,
				})
				reportSourceTexts(report, tbl+" (.fmp12)", tbl, rows, locale)
				renumbered := unnumberedRows(rows)
				if renumbered > 0 {
					report.Counts.RecordsRenumbered += renumbered
					reportUnnumberedRecords(report, tbl+" (.fmp12)", tbl, renumbered)
					report.RecordIdentityWarnings = append(report.RecordIdentityWarnings, TableIdentityWarning{
						Table:             tbl,
						Source:            "native",
						TotalRecords:      len(rows),
						RenumberedRecords: renumbered,
						ModIDsPreserved:   false,
						Detail: fmt.Sprintf("%d of %d record(s) in table %q will be renumbered (record token outside supported 1-3 byte range) and all records will start at modId 0; export this table as FMPXMLRESULT (multipart data:<Table>) to preserve exact recordId and modId",
							renumbered, len(rows), tbl),
					})
				} else {
					report.RecordIdentityWarnings = append(report.RecordIdentityWarnings, TableIdentityWarning{
						Table:             tbl,
						Source:            "native",
						TotalRecords:      len(rows),
						RenumberedRecords: 0,
						ModIDsPreserved:   false,
						Detail: fmt.Sprintf("Native .fmp12 preserves recordId for all %d record(s) in table %q, but does not carry FileMaker's MODID (records start at modId 0); send an FMPXMLRESULT export as a multipart data:<Table> part if exact MODIDs are required",
							len(rows), tbl),
					})
				}
			}
		}
	}

	// 3. Evaluate same-table calculation fields & cross-table List() fields on extracted rows
	precomputeExtractedCalculations(tableRows, fmpTableMeta, fmpFieldMeta, colTypeByTableCol)

	return nil
}

// xmlRecordNumber reads the RECORDID or MODID of an FMPXMLRESULT row.
func xmlRecordNumber(values []string, row int) (int64, bool) {
	if row >= len(values) {
		return 0, false
	}
	n, err := strconv.ParseInt(values[row], 10, 64)
	if err != nil || n < 0 || n > dbal.MaxRecordIdentity {
		return 0, false
	}
	return n, true
}

// unnumberedRows counts the rows that carry no record ID of their own.
func unnumberedRows(rows []map[string]interface{}) int {
	n := 0
	for _, row := range rows {
		identity, _ := row[schema.RecordIdentityKey].(map[string]interface{})
		if _, ok := identity["record_id"]; !ok {
			n++
		}
	}
	return n
}

// reportUnnumberedRecords says that records of a table could not keep the
// record ID FileMaker gave them, and were given new ones.
func reportUnnumberedRecords(report *ConversionReport, source, table string, n int) {
	if n == 0 {
		return
	}
	addReportItem(report, ReportItem{
		Category:   CategoryTranslated,
		Domain:     "data",
		SourceName: source,
		TargetName: table,
		Detail: fmt.Sprintf("%d record(s) did not say a record ID FileMaker gave them alone; they were given new ones, "+
			"after the records that did, so their Get ( RecordID ) and Data API recordId differ from FileMaker's", n),
	})
}

// extractFMP12Records walks the HBAM2 leaf B-tree pages of a FileMaker 12+
// (.fmp12) binary file and extracts all table rows and embedded JPEG/PNG
// container streams.
func extractFMP12Records(
	data []byte,
	fmpTableMeta map[int]string,
	fmpFieldMeta map[int]map[int]htmlFieldMeta,
	colTypeByTableCol map[string]string,
	opts nativeReadOptions,
) (map[string][]map[string]interface{}, map[string]int, error) {
	if len(data) >= 20 && string(data[15:20]) == "HBAM7" {
		return readHBAM7RecordsWith(data, fmpTableMeta, fmpFieldMeta, colTypeByTableCol, opts)
	}
	const pageSize = 4096
	if len(data) < pageSize*3 || !bytes.Contains(data[:minInt(len(data), pageSize)], []byte("HBAM2")) {
		return nil, nil, fmt.Errorf("not a valid FileMaker HBAM2 (.fmp12) file")
	}

	numPages := len(data) / pageSize
	// Follow the doubly-linked leaf page chain starting at page 2; also collect
	// any unvisited leaf pages (flags == 0, level == 0) in page order.
	visited := make(map[int]bool)
	var leafPayloads [][]byte

	curr := 2
	for curr > 0 && curr < numPages && !visited[curr] {
		visited[curr] = true
		blk := data[curr*pageSize : (curr+1)*pageSize]
		flags := binary.BigEndian.Uint16(blk[0:2])
		level := binary.BigEndian.Uint16(blk[2:4])
		nextPg := int(binary.BigEndian.Uint32(blk[8:12]))
		freeBytes := int(binary.BigEndian.Uint16(blk[14:16]))
		if flags == 0 && level == 0 {
			endOff := pageSize - freeBytes
			if endOff > pageSize || endOff < 20 {
				endOff = pageSize
			}
			leafPayloads = append(leafPayloads, blk[20:endOff])
		}
		curr = nextPg
	}

	// Step A: Extract embedded JPEG container blobs keyed by container index (1, 2, 3...)
	containers := extractFMP12Containers(leafPayloads)

	// Step B: Reassemble continuous record streams per table index (fmpTableID = 128 + tblIdx)
	tableStreams := make(map[int][]byte)
	var tableOrder []int
	ensureTableStream := func(fmpTblID int) {
		if _, exists := tableStreams[fmpTblID]; !exists {
			tableStreams[fmpTblID] = nil
			tableOrder = append(tableOrder, fmpTblID)
		}
	}

	for _, p := range leafPayloads {
		// 1. Continuation page for a table's record tree (20 05):
		// Starts with: 28 80 <tbl_idx> 20 05 20 <rec_id> ...
		if len(p) >= 7 && p[0] == 0x28 && p[1] == 0x80 && p[3] == 0x20 && p[4] == 0x05 && p[5] == 0x20 {
			fmpTblID := 128 + int(p[2])
			if fmpTableMeta[fmpTblID] != "" {
				ensureTableStream(fmpTblID)
				endIdx := len(p)
				for k := 7; k+2 < len(p); k++ {
					if p[k] == 0x28 && p[k+1] == 0x80 && p[k+2] >= 1 && p[k+2] <= 32 {
						endIdx = k
						break
					}
				}
				tableStreams[fmpTblID] = append(tableStreams[fmpTblID], p[7:endIdx]...)
			}
		}

		// 2. Primary record section start: 40 40 40 20 05 80 preceded earlier on the page by 28 80 <tbl_idx>
		idx40 := bytes.Index(p, []byte{0x40, 0x40, 0x40, 0x20, 0x05, 0x80})
		if idx40 >= 0 {
			fmpTblID := 0
			for back := idx40 - 1; back >= 0; back-- {
				if back+2 < len(p) && p[back] == 0x28 && p[back+1] == 0x80 {
					cand := 128 + int(p[back+2])
					if fmpTableMeta[cand] != "" {
						fmpTblID = cand
						break
					}
				}
			}
			if fmpTblID != 0 {
				ensureTableStream(fmpTblID)
				endIdx := len(p)
				for k := idx40 + 6; k+2 < len(p); k++ {
					if p[k] == 0x28 && p[k+1] == 0x80 && p[k+2] >= 1 && p[k+2] <= 32 {
						endIdx = k
						break
					}
				}
				tableStreams[fmpTblID] = append(tableStreams[fmpTblID], p[idx40+6:endIdx]...)
			}
		}
	}

	outRows := make(map[string][]map[string]interface{})
	containerCounts := make(map[string]int)

	for _, fmpTblID := range tableOrder {
		sqlTable := fmpTableMeta[fmpTblID]
		fieldsMeta := fmpFieldMeta[fmpTblID]
		if sqlTable == "" || len(fieldsMeta) == 0 {
			continue
		}
		recOrder, recMap := splitTableRecordStream(tableStreams[fmpTblID])
		for _, recID := range recOrder {
			rawStream := recMap[recID]
			row, hasContainer := decodeFMP12RecordFields(rawStream, sqlTable, fieldsMeta, colTypeByTableCol, containers)
			if len(row) > 0 {
				outRows[sqlTable] = append(outRows[sqlTable], row)
				if hasContainer {
					containerCounts[sqlTable]++
				}
			}
		}
	}

	return outRows, containerCounts, nil
}

// splitTableRecordStream splits a table's reassembled 20 05 record tree stream
// into individual record byte slices by tracking nested subtrees (20 <id> 80 ... 40).
func splitTableRecordStream(s []byte) ([]int, map[int][]byte) {
	var recOrder []int
	recs := make(map[int][]byte)
	curRec := -1
	depth := 0
	i := 0

	startRec := func(id int) {
		curRec = id
		if _, exists := recs[id]; !exists {
			recOrder = append(recOrder, id)
		}
	}

	for i < len(s) {
		b := s[i]
		if curRec < 0 && b == 0x20 && i+3 <= len(s) && s[i+2] == 0x80 {
			startRec(int(s[i+1]))
			i += 3
			continue
		}
		if b == 0x40 {
			if depth == 0 && i+2 <= len(s) && s[i+1] == 0x40 {
				// 40 40 at depth 0 closes the 20 05 record tree
				break
			}
			if depth == 0 && i+4 <= len(s) && s[i+1] == 0x20 && s[i+3] == 0x80 {
				startRec(int(s[i+2]))
				i += 4
				continue
			}
			if depth > 0 {
				depth--
			}
			if curRec >= 0 {
				recs[curRec] = append(recs[curRec], b)
			}
			i++
			continue
		}
		if b == 0x20 && i+3 <= len(s) && s[i+2] == 0x80 {
			depth++
			if curRec >= 0 {
				recs[curRec] = append(recs[curRec], s[i:i+3]...)
			}
			i += 3
			continue
		}
		switch b {
		case 0x01, 0x02, 0x03, 0x04, 0x05:
			sz := int(b)*2 + 1
			if b == 0x01 {
				sz = 3
			} else if b == 0x02 {
				sz = 4
			} else if b == 0x03 {
				sz = 6
			} else if b == 0x04 {
				sz = 8
			} else if b == 0x05 {
				sz = 10
			}
			end := minInt(i+sz, len(s))
			if curRec >= 0 {
				recs[curRec] = append(recs[curRec], s[i:end]...)
			}
			i = end
		case 0x06:
			if i+3 <= len(s) {
				ln := int(s[i+2])
				end := minInt(i+3+ln, len(s))
				if curRec >= 0 {
					recs[curRec] = append(recs[curRec], s[i:end]...)
				}
				i = end
			} else {
				i++
			}
		case 0x07:
			if i+4 <= len(s) {
				ln := int(binary.BigEndian.Uint16(s[i+2 : i+4]))
				end := minInt(i+4+ln, len(s))
				if curRec >= 0 {
					recs[curRec] = append(recs[curRec], s[i:end]...)
				}
				i = end
			} else {
				i++
			}
		case 0xfc:
			if i+6 <= len(s) {
				i += 6
			} else {
				i++
			}
		case 0xfb:
			if i+3 <= len(s) {
				i += 3
			} else {
				i++
			}
		default:
			if curRec >= 0 {
				recs[curRec] = append(recs[curRec], b)
			}
			i++
		}
	}
	return recOrder, recs
}

func decodeFMP12RecordFields(
	b []byte,
	sqlTable string,
	fieldsMeta map[int]htmlFieldMeta,
	colTypeByTableCol map[string]string,
	containers map[int][]byte,
) (map[string]interface{}, bool) {
	row := make(map[string]interface{})
	hasContainer := false
	i := 0

	setFieldVal := func(fid int, rawVal []byte) {
		meta, ok := fieldsMeta[fid]
		if !ok {
			return
		}
		fType := colTypeByTableCol[sqlTable+"."+meta.ColName]
		if fType == "CALCULATION" || fType == "SUMMARY" {
			return
		}
		if fType == "CONTAINER" {
			return
		}
		strVal := strings.TrimSpace(decodeFMP12Text(rawVal))
		if strVal == "" {
			return
		}
		row[meta.ColName] = coerceDataValue(strVal, fType)
	}

	for i < len(b) {
		tag := b[i]
		switch {
		case tag == 0xfc && i+6 <= len(b):
			i += 6
		case tag == 0xfb && i+3 <= len(b):
			i += 3
		case tag == 0x01 && i+3 <= len(b):
			setFieldVal(int(b[i+1]), b[i+2:i+3])
			i += 3
		case tag == 0x02 && i+4 <= len(b):
			setFieldVal(int(b[i+1]), b[i+2:i+4])
			i += 4
		case tag == 0x03 && i+6 <= len(b):
			setFieldVal(int(b[i+1]), b[i+2:i+6])
			i += 6
		case tag == 0x04 && i+8 <= len(b):
			setFieldVal(int(b[i+1]), b[i+2:i+8])
			i += 8
		case tag == 0x05 && i+10 <= len(b):
			setFieldVal(int(b[i+1]), b[i+2:i+10])
			i += 10
		case tag == 0x06 && i+3 <= len(b):
			fid := int(b[i+1])
			ln := int(b[i+2])
			end := minInt(i+3+ln, len(b))
			setFieldVal(fid, b[i+3:end])
			i = end
		case tag == 0x07 && i+4 <= len(b):
			fid := int(b[i+1])
			ln := int(binary.BigEndian.Uint16(b[i+2 : i+4]))
			end := minInt(i+4+ln, len(b))
			setFieldVal(fid, b[i+4:end])
			i = end
		case tag == 0x20 && i+3 <= len(b) && b[i+2] == 0x80:
			fid := int(b[i+1])
			meta, ok := fieldsMeta[fid]
			i += 3
			for i < len(b) {
				if b[i] == 0x40 {
					i++
					break
				}
				switch {
				case b[i] == 0x06 && i+3 <= len(b):
					subID := int(b[i+1])
					ln := int(b[i+2])
					end := minInt(i+3+ln, len(b))
					val := b[i+3 : end]
					if ok && subID == 1 {
						if meta.FieldType == "CONTAINER" || colTypeByTableCol[sqlTable+"."+meta.ColName] == "CONTAINER" {
							// First 2 XOR'd bytes encode the ASCII container index ("01", "02", "03")
							if len(val) >= 2 {
								cIdxStr := string([]byte{val[0] ^ 0x5A, val[1] ^ 0x5A})
								if cID, err := strconv.Atoi(cIdxStr); err == nil {
									if imgBytes, exists := containers[cID]; exists {
										row[meta.ColName] = imgBytes
										hasContainer = true
									}
								}
							}
						} else {
							setFieldVal(fid, val)
						}
					}
					i = end
				case b[i] == 0x07 && i+4 <= len(b):
					subID := int(b[i+1])
					ln := int(binary.BigEndian.Uint16(b[i+2 : i+4]))
					end := minInt(i+4+ln, len(b))
					if ok && subID == 1 {
						setFieldVal(fid, b[i+4:end])
					}
					i = end
				case b[i] == 0x05 && i+10 <= len(b):
					i += 10
				case b[i] == 0x04 && i+8 <= len(b):
					i += 8
				case b[i] == 0x03 && i+6 <= len(b):
					i += 6
				case b[i] == 0x02 && i+4 <= len(b):
					i += 4
				case b[i] == 0x01 && i+3 <= len(b):
					i += 3
				default:
					i++
				}
			}
		default:
			i++
		}
	}
	return row, hasContainer
}

func decodeFMP12Text(raw []byte) string {
	xored := make([]byte, len(raw))
	for i, c := range raw {
		xored[i] = c ^ 0x5A
	}
	var out strings.Builder
	inFBLigature := false
	for i := 0; i < len(xored); i++ {
		b := xored[i]
		// FileMaker SCSU window switch 0x1B 0x9E for Latin ligatures (fi, fl)
		if b == 0x1B && i+1 < len(xored) {
			next := xored[i+1]
			if next == 0x9E {
				inFBLigature = true
				i++
				continue
			}
			if next == 0x5A {
				inFBLigature = false
				i++
				continue
			}
		}
		if inFBLigature {
			switch b {
			case 0x81:
				out.WriteString("fi")
			case 0x82:
				out.WriteString("fl")
			}
			inFBLigature = false
			continue
		}
		switch {
		case b == '\r' || b == '\n' || b == 0x0B:
			out.WriteByte('\n')
		case b == '\t':
			out.WriteByte('\t')
		case b >= 32 && b < 127:
			out.WriteByte(b)
		case b == 0xB0:
			out.WriteString("°")
		case b == 0xE9:
			out.WriteString("é")
		}
	}
	return out.String()
}

// extractFMP12Containers reconstructs embedded JPEG streams from HBAM2 leaf payloads.
func extractFMP12Containers(leafPayloads [][]byte) map[int][]byte {
	containers := make(map[int][]byte)
	curID := 0
	nextID := 0
	expectedLen := 0
	var curBuf []byte

	flush := func() {
		if curID > 0 && len(curBuf) > 0 {
			if expectedLen > 0 && len(curBuf) > expectedLen {
				curBuf = curBuf[:expectedLen]
			}
			containers[curID] = curBuf
		}
		curID = 0
		expectedLen = 0
		curBuf = nil
	}

	jpegMarker := []byte{0x38, 0x04, 'J', 'P', 'E', 'G', 0x80, 0x03, 0x00}
	for _, p := range leafPayloads {
		// 1. Continuation page for active container: starts with 28 80 01 20 1f 20 05 20 <id> 38 04 JPEG
		if curID > 0 && len(p) >= 16 && p[0] == 0x28 && p[1] == 0x80 && bytes.Equal(p[9:15], []byte{0x38, 0x04, 'J', 'P', 'E', 'G'}) && p[15] != 0x80 {
			cid := int(p[8])
			if cid == curID {
				pos := 15
				for pos < len(p) {
					if p[pos] == 0x07 && pos+4 <= len(p) {
						ln := int(binary.BigEndian.Uint16(p[pos+2 : pos+4]))
						end := minInt(pos+4+ln, len(p))
						curBuf = append(curBuf, p[pos+4:end]...)
						pos = end
					} else if p[pos] == 0x0f && pos+5 <= len(p) && p[pos+1] == 0x80 {
						ln := int(binary.BigEndian.Uint16(p[pos+3 : pos+5]))
						end := minInt(pos+5+ln, len(p))
						curBuf = append(curBuf, p[pos+5:end]...)
						pos = end
					} else if p[pos] == 0x06 && pos+3 <= len(p) {
						ln := int(p[pos+2])
						end := minInt(pos+3+ln, len(p))
						curBuf = append(curBuf, p[pos+3:end]...)
						pos = end
					} else {
						break
					}
				}
				if expectedLen > 0 && len(curBuf) >= expectedLen {
					flush()
				}
			}
		}

		// 2. Look for JPEG header chunk: ... 38 04 4a 50 45 47 80 03 00 <4_byte_len>
		if idx := bytes.Index(p, jpegMarker); idx >= 0 && idx+len(jpegMarker)+4 <= len(p) {
			flush()
			nextID++
			curID = nextID
			lenOff := idx + len(jpegMarker)
			expectedLen = int(binary.BigEndian.Uint32(p[lenOff : lenOff+4]))
			pos := lenOff + 4
			for pos < len(p) {
				if p[pos] == 0x07 && pos+4 <= len(p) {
					ln := int(binary.BigEndian.Uint16(p[pos+2 : pos+4]))
					end := minInt(pos+4+ln, len(p))
					curBuf = append(curBuf, p[pos+4:end]...)
					pos = end
				} else if p[pos] == 0x0f && pos+5 <= len(p) && p[pos+1] == 0x80 {
					ln := int(binary.BigEndian.Uint16(p[pos+3 : pos+5]))
					end := minInt(pos+5+ln, len(p))
					curBuf = append(curBuf, p[pos+5:end]...)
					pos = end
				} else {
					break
				}
			}
		}
	}
	flush()
	return containers
}

// precomputeExtractedCalculations evaluates same-table calculations (such as
// yield_calc and ingredient_formatted) and cross-table List() aggregations
// (such as recipes.tags and recipes.ingredients_formatted) so imported rows
// immediately have their calculated values populated.
func precomputeExtractedCalculations(
	tableRows map[string][]map[string]interface{},
	fmpTableMeta map[int]string,
	fmpFieldMeta map[int]map[int]htmlFieldMeta,
	colTypeByTableCol map[string]string,
) {
	// 1. Evaluate same-table calculation formulas on recipe_ingredients and recipes
	for fmpTblID, sqlTable := range fmpTableMeta {
		rows := tableRows[sqlTable]
		if len(rows) == 0 {
			continue
		}
		fields := fmpFieldMeta[fmpTblID]
		knownCols := map[string]string{"id": "id"}
		for _, fm := range fields {
			knownCols[strings.ToLower(fm.RawName)] = fm.ColName
			knownCols[fm.ColName] = fm.ColName
		}
		for _, fm := range fields {
			if colTypeByTableCol[sqlTable+"."+fm.ColName] != "CALCULATION" || fm.SourceDataType == "CONTAINER" {
				continue // a container result is computed on import, as a reference
			}
			formula := extractHTMLFormula(fm.RawOptions, sqlTable, sqlTable, knownCols)
			exprStr, ok := ownTableFormula(formula, formulaBinding{})
			if !ok {
				continue
			}
			expr, err := calc.Parse(exprStr)
			if err != nil {
				continue
			}
			for _, r := range rows {
				if val, err := calc.Evaluate(expr, calc.Record(r), calc.ResultText); err == nil && val != nil {
					r[fm.ColName] = val
				}
			}
		}
	}

	// 2. Populate cross-table List() fields on recipes (tags, ingredients_formatted)
	recipesRows := tableRows["recipes"]
	if len(recipesRows) == 0 {
		return
	}
	ingRows := tableRows["recipe_ingredients"]
	tagRows := tableRows["recipe_tags"]

	for _, rec := range recipesRows {
		recID := strings.ToLower(fmt.Sprint(rec["id"]))
		if recID == "" {
			continue
		}
		if len(tagRows) > 0 {
			var tags []string
			for _, tr := range tagRows {
				if strings.EqualFold(fmt.Sprint(tr["recipe_id"]), recID) {
					if tVal := strings.TrimSpace(fmt.Sprint(tr["tag"])); tVal != "" && tr["tag"] != nil {
						tags = append(tags, tVal)
					}
				}
			}
			if len(tags) > 0 {
				rec["tags"] = strings.Join(tags, ", ")
			}
		}
		if len(ingRows) > 0 {
			var ings []string
			for _, ir := range ingRows {
				if strings.EqualFold(fmt.Sprint(ir["recipe_id"]), recID) {
					if fmtVal := strings.TrimSpace(fmt.Sprint(ir["ingredient_formatted"])); fmtVal != "" && ir["ingredient_formatted"] != nil {
						ings = append(ings, fmtVal)
					}
				}
			}
			if len(ings) > 0 {
				rec["ingredients_formatted"] = strings.Join(ings, "\n")
			}
		}
	}
}

// splitRepetitions spreads a source value over a repeating field's
// repetitions, which FileMaker separates with the group separator (0x1D).
// Values past the field's maximum have nowhere to go and are dropped, as
// FileMaker drops them on import.
func splitRepetitions(text string, reps int) []string {
	parts := strings.Split(text, "\x1d")
	if len(parts) > reps {
		parts = parts[:reps]
	}
	return parts
}

// bundleRepetitions is the maximum number of repetitions of every repeating
// field of a converted design, by "table.field".
func bundleRepetitions(bundle *schema.SolutionBundle) map[string]int {
	out := map[string]int{}
	for _, t := range bundle.Tables {
		for _, c := range t.Columns {
			if c.MaxRepetitions > 1 {
				out[t.Name+"."+c.Name] = c.MaxRepetitions
			}
		}
	}
	return out
}
