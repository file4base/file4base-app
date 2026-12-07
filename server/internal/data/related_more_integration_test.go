package data_test

import (
	"testing"

	"github.com/file4base/file4base-app/server/internal/data"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Whether related records go on past a page is exact (#206): a page that is
// exactly full has nothing after it, a page one short of the last record has
// more, and an offset past the end has nothing at all.
func TestRelatedRowsPageSaysWhetherThereIsMore(t *testing.T) {
	driver, ctx := relatedTestDriver(t)
	if driver == nil {
		return
	}
	f := newRelatedFixture(t, ctx, driver, false, false, "")

	company, err := f.dataSvc.InsertRow(ctx, f.companies, map[string]interface{}{"company": "Five Customers"})
	require.NoError(t, err)
	for _, name := range []string{"Ada", "Bea", "Cy", "Dee", "Eli"} {
		_, err := f.dataSvc.InsertRow(ctx, f.customers, map[string]interface{}{
			"company": "Five Customers", "last_name": name,
		})
		require.NoError(t, err)
	}
	from := data.LocalOrigin(f.companies)
	id := company["id"].(string)

	cases := []struct {
		name          string
		limit, offset int
		wantRows      int
		wantMore      bool
	}{
		{"a page short of the last record has more", 2, 0, 2, true},
		{"a middle page has more", 2, 2, 2, true},
		{"the last page has nothing after it", 2, 4, 1, false},
		{"a page exactly full of the last records has nothing after it", 5, 0, 5, false},
		{"a page larger than the records has nothing after it", 10, 0, 5, false},
		{"a page one short of the records has more", 4, 0, 4, true},
		{"an offset past the records has nothing", 2, 5, 0, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rows, more, err := f.dataSvc.RelatedRowsPage(ctx, from, id, f.relationship, f.customersOccurrence,
				data.QueryOptions{Limit: c.limit, Offset: c.offset})
			require.NoError(t, err)
			assert.Len(t, rows, c.wantRows)
			assert.Equal(t, c.wantMore, more)
		})
	}

	t.Run("RelatedRowsFrom returns the same page as RelatedRowsPage", func(t *testing.T) {
		rows, err := f.dataSvc.RelatedRowsFrom(ctx, from, id, f.relationship, f.customersOccurrence,
			data.QueryOptions{Limit: 2})
		require.NoError(t, err)
		assert.Len(t, rows, 2)
	})
}

// The batched read tells, for each record, whether its own related records go
// on past its page, whatever the other records in the batch hold (#206).
func TestRelatedRowsBatchPageSaysWhetherThereIsMore(t *testing.T) {
	driver, ctx := relatedTestDriver(t)
	if driver == nil {
		return
	}
	f := newRelatedFixture(t, ctx, driver, false, false, "")

	sizes := map[string]int{"Three": 3, "Two": 2, "Lone": 1, "Empty": 0}
	ids := map[string]string{}
	var all []string
	for name, members := range sizes {
		company, err := f.dataSvc.InsertRow(ctx, f.companies, map[string]interface{}{"company": name})
		require.NoError(t, err)
		ids[name] = company["id"].(string)
		all = append(all, ids[name])
		for i := 0; i < members; i++ {
			_, err := f.dataSvc.InsertRow(ctx, f.customers, map[string]interface{}{
				"company": name, "last_name": name + " member",
			})
			require.NoError(t, err)
		}
	}
	from := data.LocalOrigin(f.companies)

	t.Run("each record's page and its own more", func(t *testing.T) {
		rows, more, err := f.dataSvc.RelatedRowsBatchPage(ctx, from, all, f.relationship, f.customersOccurrence,
			data.QueryOptions{Limit: 2})
		require.NoError(t, err)

		assert.Len(t, rows[ids["Three"]], 2)
		assert.True(t, more[ids["Three"]], "three customers, a page of two")
		assert.Len(t, rows[ids["Two"]], 2)
		assert.False(t, more[ids["Two"]], "two customers fill the page exactly")
		assert.Len(t, rows[ids["Lone"]], 1)
		assert.False(t, more[ids["Lone"]])
		assert.Empty(t, rows[ids["Empty"]])
		assert.False(t, more[ids["Empty"]])

		for name, id := range ids {
			for _, r := range rows[id] {
				assert.Equal(t, name, r["company"], "a record gets only its own related records")
			}
		}
	})

	t.Run("without a page, every related record comes and none is more", func(t *testing.T) {
		rows, more, err := f.dataSvc.RelatedRowsBatchPage(ctx, from, all, f.relationship, f.customersOccurrence,
			data.QueryOptions{})
		require.NoError(t, err)
		assert.Len(t, rows[ids["Three"]], 3)
		for _, id := range all {
			assert.False(t, more[id])
		}
	})

	t.Run("the plain batched read returns the same rows", func(t *testing.T) {
		rows, err := f.dataSvc.RelatedRowsBatch(ctx, from, all, f.relationship, f.customersOccurrence,
			data.QueryOptions{Limit: 2})
		require.NoError(t, err)
		assert.Len(t, rows[ids["Three"]], 2)
		assert.Len(t, rows[ids["Two"]], 2)
	})
}
