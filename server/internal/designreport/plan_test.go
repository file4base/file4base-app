package designreport

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestDiffPlanAndSummary(t *testing.T) {
	cur := &Report{
		Format: ReportFormat,
		Tables: []Table{
			{
				Name:        "customers",
				DisplayName: "Customers",
				Fields: []Field{
					{Name: "id", DisplayName: "id", Type: "TEXT", PrimaryKey: true},
					{Name: "name", DisplayName: "Name", Type: "TEXT"},
					{Name: "legacy", DisplayName: "Legacy", Type: "TEXT"},
				},
			},
		},
		Occurrences: []Occurrence{{Name: "Customers", BaseTable: "customers"}},
		ValueLists:  []ValueList{{Name: "Statuses", Kind: "custom", Values: []string{"Active", "Closed"}}},
		Layouts:     []Layout{{Name: "Customers", Occurrence: "Customers", DefinitionJSON: JSONValue{Value: map[string]any{"objects": []any{}}}}},
		Scripts: []Script{{
			Name:   "Hello",
			Active: true,
			Steps:  []Step{{Sequence: 1, Type: "Comment", Enabled: true}},
		}},
	}

	des := &Report{
		Format: ReportFormat,
		Tables: []Table{
			{
				Name:        "customers",
				DisplayName: "Customers",
				Fields: []Field{
					{Name: "id", DisplayName: "id", Type: "TEXT", PrimaryKey: true},
					{Name: "name", DisplayName: "Customer Name", Type: "TEXT"},
					{Name: "email", DisplayName: "Email", Type: "TEXT", Nullable: true},
				},
			},
			{
				Name:        "notes",
				DisplayName: "Notes",
				Fields: []Field{
					{Name: "body", DisplayName: "Body", Type: "TEXT", Nullable: true},
				},
			},
		},
		Occurrences: []Occurrence{
			{Name: "Customers", BaseTable: "customers"},
			{Name: "Notes", BaseTable: "notes"},
		},
		ValueLists: []ValueList{{Name: "Statuses", Kind: "custom", Values: []string{"Active", "Archived"}}},
		Layouts: []Layout{
			{Name: "Customers", Occurrence: "Customers", DefinitionJSON: JSONValue{Value: map[string]any{"objects": []any{}}}},
			{Name: "Notes", Occurrence: "Notes", DefinitionJSON: JSONValue{Value: map[string]any{"objects": []any{}}}},
		},
		Scripts: []Script{{
			Name:   "Hello",
			Active: true,
			Steps: []Step{
				{Sequence: 1, Type: "Comment", Enabled: true},
				{Sequence: 2, Type: "Exit Script", Enabled: true},
			},
		}},
	}

	plan := Diff(cur, des)
	require.Equal(t, 5, plan.Summary.Creates) // table notes, field notes.body, field customers.email, occ Notes, layout Notes
	require.Equal(t, 3, plan.Summary.Updates) // field customers.name, value_list Statuses, script Hello
	require.Equal(t, 1, plan.Summary.Deletes) // field customers.legacy
	require.Equal(t, 1, plan.Summary.Destructive)

	// Identical reports produce empty plan.
	require.Empty(t, Diff(cur, cur).Changes)
}
