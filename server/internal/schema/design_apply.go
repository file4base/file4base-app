package schema

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/file4base/file4base-app/server/internal/dbal"
	"github.com/file4base/file4base-app/server/internal/designreport"
)

// ErrDestructiveDesignChange is returned when ApplyDesign encounters deletions
// and ApplyDesignOptions.AllowDelete is false.
var ErrDestructiveDesignChange = errors.New("destructive design changes require allow_delete=true")

// ApplyDesignOptions controls declarative design diff/apply behavior (#257).
type ApplyDesignOptions struct {
	DryRun       bool
	AllowDelete  bool
	SolutionName string
	Database     string
}

// ApplyDesignResult summarizes a dry-run plan or applied declarative design change.
type ApplyDesignResult struct {
	Applied bool              `json:"applied"`
	Plan    designreport.Plan `json:"plan"`
}

// ApplyDesign compares desired against the current catalog design report and,
// unless DryRun is true, converges tables, fields, occurrences, relationships,
// value lists, layouts, and scripts to match desired.
func (s *Service) ApplyDesign(ctx context.Context, desired *designreport.Report, opts ApplyDesignOptions) (ApplyDesignResult, error) {
	if desired == nil {
		return ApplyDesignResult{}, errors.New("desired design report is required")
	}
	if desired.Format != "" && desired.Format != designreport.ReportFormat {
		return ApplyDesignResult{}, fmt.Errorf("unsupported design report format %q (want %q)", desired.Format, designreport.ReportFormat)
	}

	current, err := s.DesignReport(ctx, DesignReportOptions{
		SolutionName: opts.SolutionName,
		Database:     opts.Database,
		Timestamped:  false,
	})
	if err != nil {
		return ApplyDesignResult{}, err
	}

	plan := designreport.Diff(current, desired)
	res := ApplyDesignResult{Applied: false, Plan: plan}
	if opts.DryRun || len(plan.Changes) == 0 {
		return res, nil
	}
	if plan.Summary.Destructive > 0 && !opts.AllowDelete {
		return res, ErrDestructiveDesignChange
	}

	desiredOccs := make(map[string]designreport.Occurrence, len(desired.Occurrences))
	for _, o := range desired.Occurrences {
		desiredOccs[strings.ToLower(o.Name)] = o
	}
	desiredTables := make(map[string]designreport.Table, len(desired.Tables))
	for _, t := range desired.Tables {
		desiredTables[strings.ToLower(t.Name)] = t
	}
	desiredRels := make(map[string]designreport.Relationship, len(desired.Relationships))
	for _, r := range desired.Relationships {
		if strings.TrimSpace(r.Name) != "" {
			desiredRels[strings.ToLower(strings.TrimSpace(r.Name))] = r
		}
	}
	desiredVLs := make(map[string]designreport.ValueList, len(desired.ValueLists))
	for _, v := range desired.ValueLists {
		desiredVLs[strings.ToLower(v.Name)] = v
	}
	desiredLayouts := make(map[string]designreport.Layout, len(desired.Layouts))
	for _, l := range desired.Layouts {
		desiredLayouts[strings.ToLower(l.Name)] = l
	}
	desiredScripts := make(map[string]designreport.Script, len(desired.Scripts))
	for _, sc := range desired.Scripts {
		desiredScripts[strings.ToLower(sc.Name)] = sc
	}

	// 1. Deletions (reverse dependency order) when allow_delete=true.
	if opts.AllowDelete {
		scripts, err := s.ListScripts(ctx)
		if err != nil {
			return res, err
		}
		for _, sc := range scripts {
			if _, keep := desiredScripts[strings.ToLower(sc.Name)]; !keep {
				if err := s.DeleteScript(ctx, sc.ID); err != nil {
					return res, err
				}
			}
		}

		layouts, err := s.ListLayouts(ctx)
		if err != nil {
			return res, err
		}
		for _, l := range layouts {
			if _, keep := desiredLayouts[strings.ToLower(l.Name)]; !keep {
				if err := s.DeleteLayout(ctx, l.ID); err != nil {
					return res, err
				}
			}
		}

		vls, err := s.ListValueLists(ctx)
		if err != nil {
			return res, err
		}
		for _, vl := range vls {
			if _, keep := desiredVLs[strings.ToLower(vl.Name)]; !keep {
				if err := s.DeleteValueList(ctx, vl.ID); err != nil {
					return res, err
				}
			}
		}

		rels, err := s.ListRelationships(ctx)
		if err != nil {
			return res, err
		}
		for _, r := range rels {
			if _, keep := desiredRels[strings.ToLower(strings.TrimSpace(r.Name))]; !keep {
				if err := s.DeleteRelationship(ctx, r.ID); err != nil {
					return res, err
				}
			}
		}

		occs, err := s.ListTableOccurrences(ctx)
		if err != nil {
			return res, err
		}
		tables, err := s.ListTables(ctx)
		if err != nil {
			return res, err
		}
		tableByID := make(map[string]TableMetadata, len(tables))
		for _, t := range tables {
			tableByID[t.ID] = t
		}
		for _, o := range occs {
			if _, keep := desiredOccs[strings.ToLower(o.Name)]; !keep {
				if tbl, ok := tableByID[o.BaseTableID]; ok {
					if _, keepTbl := desiredTables[strings.ToLower(tbl.Name)]; !keepTbl {
						// Whole table is deleted next; skip deleting its default occurrence separately.
						continue
					}
				}
				_ = s.DeleteTableOccurrence(ctx, o.ID)
			}
		}

		for _, t := range tables {
			dt, keepTbl := desiredTables[strings.ToLower(t.Name)]
			if !keepTbl {
				if err := s.DeleteTable(ctx, t.ID); err != nil {
					return res, err
				}
				continue
			}
			desiredCols := make(map[string]bool, len(dt.Fields))
			for _, f := range dt.Fields {
				desiredCols[strings.ToLower(f.Name)] = true
			}
			for _, c := range t.Columns {
				if c.IsPrimaryKey || strings.EqualFold(c.Name, "id") {
					continue
				}
				if !desiredCols[strings.ToLower(c.Name)] {
					if err := s.DeleteColumn(ctx, t.ID, c.ID); err != nil {
						return res, err
					}
				}
			}
		}
	}

	// 2. Create/Update tables and fields.
	tables, err := s.ListTables(ctx)
	if err != nil {
		return res, err
	}
	tableByName := make(map[string]TableMetadata, len(tables))
	for _, t := range tables {
		tableByName[strings.ToLower(t.Name)] = t
	}
	for _, dt := range desired.Tables {
		curTbl, exists := tableByName[strings.ToLower(dt.Name)]
		if !exists {
			disp := dt.DisplayName
			if disp == "" {
				disp = dt.Name
			}
			created, cerr := s.CreateTable(ctx, disp, dt.Name)
			if cerr != nil {
				return res, cerr
			}
			curTbl = *created
			tableByName[strings.ToLower(curTbl.Name)] = curTbl
		}
		colByName := make(map[string]ColumnMetadata, len(curTbl.Columns))
		for _, c := range curTbl.Columns {
			colByName[strings.ToLower(c.Name)] = c
		}
		for _, df := range dt.Fields {
			if df.PrimaryKey || strings.EqualFold(df.Name, "id") {
				continue
			}
			calcPtr := jsonOrFallbackPtr(df.CalculationJSON, df.Calculation)
			optPtr := jsonOrFallbackPtr(df.OptionsJSON, df.Options)
			valPtr := jsonOrFallbackPtr(df.ValidationJSON, df.Validation)
			curCol, fExists := colByName[strings.ToLower(df.Name)]
			if !fExists {
				disp := df.DisplayName
				if disp == "" {
					disp = df.Name
				}
				added, aerr := s.AddColumn(ctx, curTbl.ID, ColumnMetadata{
					Name:               df.Name,
					DisplayName:        disp,
					FieldType:          dbal.AgnosticFieldType(df.Type),
					IsNullable:         df.Nullable,
					DefaultValue:       optPtr,
					CalculationFormula: calcPtr,
					ValidationRules:    valPtr,
				})
				if aerr != nil {
					return res, aerr
				}
				colByName[strings.ToLower(added.Name)] = *added
				continue
			}
			disp := df.DisplayName
			if disp == "" {
				disp = curCol.DisplayName
			}
			upOpts := UpdateColumnOptions{
				DisplayName:        disp,
				DefaultValue:       optPtr,
				UpdateDefaultValue: optPtr != nil || curCol.DefaultValue != nil,
				CalculationFormula: calcPtr,
				UpdateCalculation:  calcPtr != nil || curCol.CalculationFormula != nil,
				ValidationRules:    valPtr,
				UpdateValidation:   valPtr != nil || curCol.ValidationRules != nil,
			}
			if _, uerr := s.UpdateColumn(ctx, curTbl.ID, curCol.ID, upOpts); uerr != nil {
				return res, uerr
			}
		}
	}

	// Refresh tables & occurrences so subsequent steps have current IDs.
	tables, err = s.ListTables(ctx)
	if err != nil {
		return res, err
	}
	tableByName = make(map[string]TableMetadata, len(tables))
	colIDsByTableCol := map[string]string{}
	for _, t := range tables {
		tableByName[strings.ToLower(t.Name)] = t
		for _, c := range t.Columns {
			colIDsByTableCol[strings.ToLower(t.Name)+"."+strings.ToLower(c.Name)] = c.ID
		}
	}

	// 3. Create missing table occurrences.
	occs, err := s.ListTableOccurrences(ctx)
	if err != nil {
		return res, err
	}
	occByName := make(map[string]TableOccurrence, len(occs))
	for _, o := range occs {
		occByName[strings.ToLower(o.Name)] = o
	}
	for _, do := range desired.Occurrences {
		if _, exists := occByName[strings.ToLower(do.Name)]; exists {
			continue
		}
		if do.DataSource != "" {
			continue // external occurrences keep their linked configuration
		}
		tbl, ok := tableByName[strings.ToLower(do.BaseTable)]
		if !ok {
			continue
		}
		created, cerr := s.CreateTableOccurrence(ctx, CreateOccurrenceInput{
			Name:        do.Name,
			BaseTableID: tbl.ID,
		})
		if cerr != nil {
			return res, cerr
		}
		occByName[strings.ToLower(created.Name)] = *created
	}
	occBaseTableName := map[string]string{}
	tableNameByID := map[string]string{}
	for _, t := range tables {
		tableNameByID[t.ID] = t.Name
	}
	for _, o := range occByName {
		occBaseTableName[strings.ToLower(o.Name)] = tableNameByID[o.BaseTableID]
	}

	// 4. Create/Update relationships.
	curRels, err := s.ListRelationships(ctx)
	if err != nil {
		return res, err
	}
	relByName := make(map[string]RelationshipMetadata, len(curRels))
	for _, r := range curRels {
		relByName[strings.ToLower(strings.TrimSpace(r.Name))] = r
	}
	for _, dr := range desired.Relationships {
		leftOcc, okL := occByName[strings.ToLower(dr.Left)]
		rightOcc, okR := occByName[strings.ToLower(dr.Right)]
		if !okL || !okR {
			continue
		}
		leftColID := colIDsByTableCol[strings.ToLower(occBaseTableName[strings.ToLower(dr.Left)])+"."+strings.ToLower(dr.LeftField)]
		rightColID := colIDsByTableCol[strings.ToLower(occBaseTableName[strings.ToLower(dr.Right)])+"."+strings.ToLower(dr.RightField)]
		if leftColID == "" || rightColID == "" {
			continue
		}
		var sortR, sortL *string
		if dr.SortRelated != "" {
			v := dr.SortRelated
			sortR = &v
		}
		if dr.LeftSortRelated != "" {
			v := dr.LeftSortRelated
			sortL = &v
		}
		op := dr.Operator
		if op == "" {
			op = "="
		}
		existing, exists := relByName[strings.ToLower(strings.TrimSpace(dr.Name))]
		if !exists && dr.Name != "" {
			if _, cerr := s.CreateRelationship(ctx, CreateRelationshipInput{
				Name:              dr.Name,
				LeftOccurrenceID:  leftOcc.ID,
				LeftColumnID:      leftColID,
				RightOccurrenceID: rightOcc.ID,
				RightColumnID:     rightColID,
				Operator:          op,
				AllowCreation:     dr.AllowCreation,
				CascadeDelete:     dr.CascadeDelete,
				SortRelated:       sortR,
				LeftAllowCreation: dr.LeftAllowCreation,
				LeftCascadeDelete: dr.LeftCascadeDelete,
				LeftSortRelated:   sortL,
			}); cerr != nil {
				return res, cerr
			}
		} else if exists {
			name := dr.Name
			allowC, cascD := dr.AllowCreation, dr.CascadeDelete
			lAllowC, lCascD := dr.LeftAllowCreation, dr.LeftCascadeDelete
			if _, uerr := s.UpdateRelationship(ctx, existing.ID, UpdateRelationshipInput{
				Name:              &name,
				Operator:          &op,
				AllowCreation:     &allowC,
				CascadeDelete:     &cascD,
				SortRelated:       sortR,
				LeftAllowCreation: &lAllowC,
				LeftCascadeDelete: &lCascD,
				LeftSortRelated:   sortL,
			}); uerr != nil {
				return res, uerr
			}
		}
	}

	// 5. Create/Update value lists.
	curVLs, err := s.ListValueLists(ctx)
	if err != nil {
		return res, err
	}
	vlByName := make(map[string]ValueList, len(curVLs))
	for _, v := range curVLs {
		vlByName[strings.ToLower(v.Name)] = v
	}
	for _, dv := range desired.ValueLists {
		in := ValueListInput{
			Name:           dv.Name,
			Kind:           dv.Kind,
			CustomValues:   strings.Join(dv.Values, "\n"),
			ShowSecondOnly: dv.ShowSecondOnly,
			SortBy:         dv.SortBy,
		}
		if strings.EqualFold(dv.Kind, ValueListFromField) && strings.Contains(dv.Source, "::") {
			tblPart, colPart, _ := strings.Cut(dv.Source, "::")
			if tbl, ok := tableByName[strings.ToLower(tblPart)]; ok {
				tid := tbl.ID
				in.SourceTableID = &tid
				if cid := colIDsByTableCol[strings.ToLower(tbl.Name)+"."+strings.ToLower(colPart)]; cid != "" {
					in.SourceColumnID = &cid
				}
				if dv.Second != "" {
					if scid := colIDsByTableCol[strings.ToLower(tbl.Name)+"."+strings.ToLower(dv.Second)]; scid != "" {
						in.SecondColumnID = &scid
					}
				}
			}
			if dv.RelatedFrom != "" {
				if ro, ok := occByName[strings.ToLower(dv.RelatedFrom)]; ok {
					rid := ro.ID
					in.RelatedOccurrenceID = &rid
				}
			}
		}
		if curVL, exists := vlByName[strings.ToLower(dv.Name)]; !exists {
			if _, cerr := s.CreateValueList(ctx, in); cerr != nil {
				return res, cerr
			}
		} else {
			if _, uerr := s.UpdateValueList(ctx, curVL.ID, in); uerr != nil {
				return res, uerr
			}
		}
	}

	// 6. Create/Update layouts.
	curLayouts, err := s.ListLayouts(ctx)
	if err != nil {
		return res, err
	}
	layoutByName := make(map[string]LayoutMetadata, len(curLayouts))
	for _, l := range curLayouts {
		layoutByName[strings.ToLower(l.Name)] = l
	}
	for _, dl := range desired.Layouts {
		defRaw := jsonRawOrDefault(dl.DefinitionJSON, dl.Definition, `{"objects":[]}`)
		if curL, exists := layoutByName[strings.ToLower(dl.Name)]; !exists {
			occ, ok := occByName[strings.ToLower(dl.Occurrence)]
			if !ok {
				return res, fmt.Errorf("layout %q references unknown table occurrence %q", dl.Name, dl.Occurrence)
			}
			if _, cerr := s.CreateLayout(ctx, dl.Name, occ.ID, defRaw); cerr != nil {
				return res, cerr
			}
		} else {
			if _, uerr := s.UpdateLayout(ctx, curL.ID, dl.Name, defRaw); uerr != nil {
				return res, uerr
			}
		}
	}

	// 7. Create/Update scripts.
	curScripts, err := s.ListScripts(ctx)
	if err != nil {
		return res, err
	}
	scriptByName := make(map[string]ScriptMetadata, len(curScripts))
	for _, sc := range curScripts {
		scriptByName[strings.ToLower(sc.Name)] = sc
	}
	for _, ds := range desired.Scripts {
		steps := make([]ScriptStepMetadata, 0, len(ds.Steps))
		for i, st := range ds.Steps {
			seq := st.Sequence
			if seq <= 0 {
				seq = i + 1
			}
			steps = append(steps, ScriptStepMetadata{
				SequenceIdx: seq,
				StepType:    st.Type,
				Params:      jsonRawOrDefault(st.ParametersJSON, st.Parameters, `{}`),
				IsEnabled:   st.Enabled,
			})
		}
		if curSc, exists := scriptByName[strings.ToLower(ds.Name)]; !exists {
			if _, cerr := s.CreateScript(ctx, ds.Name, ds.ContextTable, nil, ds.Active, steps); cerr != nil {
				return res, cerr
			}
		} else {
			if _, uerr := s.UpdateScript(ctx, curSc.ID, ds.Name, ds.ContextTable, curSc.FolderID, ds.Active, steps); uerr != nil {
				return res, uerr
			}
		}
	}

	res.Applied = true
	return res, nil
}

func jsonOrFallbackPtr(jv designreport.JSONValue, fallback string) *string {
	if jv.Value != nil {
		s := jv.Text()
		return &s
	}
	if trimmed := strings.TrimSpace(fallback); trimmed != "" {
		return &trimmed
	}
	return nil
}

func jsonRawOrDefault(jv designreport.JSONValue, fallback, def string) json.RawMessage {
	if jv.Value != nil {
		if raw, err := json.Marshal(jv.Value); err == nil {
			return raw
		}
	}
	if trimmed := strings.TrimSpace(fallback); trimmed != "" {
		return json.RawMessage(trimmed)
	}
	return json.RawMessage(def)
}
