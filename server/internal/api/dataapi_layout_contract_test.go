package api_test

import (
	"context"
	"testing"

	"github.com/file4base/file4base-app/server/internal/api"
	"github.com/file4base/file4base-app/server/internal/control"
	"github.com/file4base/file4base-app/server/internal/fmdapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestDataAPIConformanceLayoutContract checks every step of the layout_metadata
// fixtures in full, including valueLists and <No Access> field entries.
func TestDataAPIConformanceLayoutContract(t *testing.T) {
	var fixtures []daFixture
	for _, f := range loadDataAPIFixtures(t) {
		if f.Scenario == "metadata/layout_metadata" {
			fixtures = append(fixtures, f)
		}
	}
	require.Len(t, fixtures, 3, "one layout_metadata fixture per API version")

	store, err := control.NewStore(":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, store.Close()) })
	h := newAPIHarness(t, api.Options{
		AllowPublicDatabaseCreation: true,
		ControlStore:                store,
		DataAPI: &fmdapi.Config{Databases: []fmdapi.DatabaseAlias{
			{Name: dataAPIDatabase, Database: dataAPIDatabase},
		}},
	})
	_, exists, err := h.mgr.LookupDatabase(t.Context(), dataAPIDatabase)
	require.NoError(t, err)
	require.False(t, exists, "a database named %s already exists on the test server; drop it first", dataAPIDatabase)
	created := false
	t.Cleanup(func() {
		if created {
			if err := h.mgr.DropDatabase(context.Background(), dataAPIDatabase); err != nil {
				t.Errorf("dropping %s: %v", dataAPIDatabase, err)
			}
		}
	})
	if err := migrateDataAPIReference(t, h, &created); err != nil {
		t.Fatalf("the reference file does not migrate here: %v", err)
	}

	for _, f := range fixtures {
		t.Run(f.Fixture, func(t *testing.T) {
			st := &daState{tokens: map[string]string{}, vars: map[string]string{}}
			for _, step := range f.Steps {
				require.NotNil(t, step.Request, step.ID)
				require.NotNil(t, step.Response, step.ID)
				where := f.Fixture + " step " + step.ID
				res := sendDataAPIRequest(h, st, step)
				require.NoError(t, res.err, where)
				for _, d := range compareDataAPIResponse(where, step.Response, res) {
					t.Error(d.msg)
				}
			}
		})
	}
}
