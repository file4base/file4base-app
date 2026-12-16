// Command migration-preflight audits explicitly selected local files. It never
// connects to a database or executes scripts, triggers, schedules or transfers.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/file4base/file4base-app/server/internal/migration"
)

type dataFlag map[string]string

func (d dataFlag) String() string { return "" }

func (d dataFlag) Set(val string) error {
	table, path, ok := strings.Cut(val, "=")
	table = strings.TrimSpace(table)
	path = strings.TrimSpace(path)
	if !ok || table == "" || path == "" {
		return fmt.Errorf("expected Table=/path/to/export.xml")
	}
	d[table] = path
	return nil
}

func main() { os.Exit(run()) }
func run() int {
	design := flag.String("design", "", "design XML file")
	native := flag.String("native", "", "native database copy (optional when -data is given)")
	dataFiles := dataFlag{}
	flag.Var(dataFiles, "data", "FMPXMLRESULT file for a table, repeatable: -data Table=/path/to/export.xml")
	order := flag.String("native-date-order", "iso", "native date order: iso, dmy, mdy")
	sourceLocale := flag.String("source-locale", "", "optional source locale for permissive values (e.g. fr-FR, en-US)")
	externalDir := flag.String("external-containers", "", "optional local directory holding externally stored container files")
	output := flag.String("report", "", "new private report file (must not already exist)")
	flag.Parse()
	if *design == "" || (*native == "" && len(dataFiles) == 0) || *output == "" {
		flag.Usage()
		return 1
	}
	designBytes, err := os.ReadFile(*design)
	if err != nil {
		fmt.Fprintln(os.Stderr, "cannot read design input")
		return 1
	}
	req := migration.MigrationRequest{
		DesignXML:       string(designBytes),
		NativeDateOrder: *order,
		SourceLocale:    *sourceLocale,
	}
	if len(dataFiles) > 0 {
		req.SetDataFilePaths(dataFiles)
	}
	if *externalDir != "" {
		req.SetExternalContainerDir(*externalDir)
	}
	var converted *migration.ConvertedSolution
	if *native != "" {
		nativeBytes, err := os.ReadFile(*native)
		if err != nil {
			fmt.Fprintln(os.Stderr, "cannot read native input")
			return 1
		}
		req.NativeFileName = filepath.Base(*native)
		converted, err = migration.AnalyzeAndConvertNative(req, nativeBytes)
		if err != nil {
			fmt.Fprintln(os.Stderr, "input conversion failed; no target was changed")
			return 1
		}
	} else {
		converted, err = migration.AnalyzeAndConvert(req)
		if err != nil {
			fmt.Fprintln(os.Stderr, "input conversion failed; no target was changed")
			return 1
		}
	}
	report, err := os.OpenFile(*output, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		fmt.Fprintln(os.Stderr, "cannot create a new private report")
		return 1
	}
	encoder := json.NewEncoder(report)
	encoder.SetIndent("", "  ")
	encodeErr := encoder.Encode(converted.Report)
	closeErr := report.Close()
	if encodeErr != nil || closeErr != nil {
		fmt.Fprintln(os.Stderr, "report write failed")
		return 1
	}
	counts := converted.Report.Counts
	fmt.Printf("tables=%d detected_records=%d ready_records=%d source_text_values=%d containers_detected=%d containers_reconstructed=%d containers_missing=%d rejected=%d unsupported=%d manual_actions=%d\n",
		counts.Tables, counts.RecordsDetected, counts.RecordsReady, counts.SourceTextValues,
		counts.ContainerCellsDetected, counts.ContainerFilesReconstructed, counts.ContainerFilesMissing,
		counts.RejectedCount, counts.UnsupportedCount, counts.ManualActionCount)
	if counts.RecordsRenumbered > 0 {
		fmt.Printf("renumbered_records=%d\n", counts.RecordsRenumbered)
	}
	if len(counts.LayoutObjects) > 0 {
		source, migrated := 0, 0
		for _, c := range counts.LayoutObjects {
			source += c.Source
			migrated += c.Migrated
		}
		fmt.Printf("layout_objects=%d migrated_layout_objects=%d\n", source, migrated)
	}
	if counts.RejectedCount > 0 {
		return 2
	}
	return 0
}
