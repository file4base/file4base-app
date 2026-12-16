package schema

import (
	"database/sql"
	"testing"

	"github.com/file4base/file4base-app/server/internal/dbal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPoolClose_EvictsUpgradedCatalogs(t *testing.T) {
	db1, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	db2, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	defer db2.Close()

	upgradedCatalogs.Store(db1, true)
	upgradedCatalogs.Store(db2, true)
	t.Cleanup(func() {
		upgradedCatalogs.Delete(db1)
		upgradedCatalogs.Delete(db2)
	})

	dialect, err := dbal.NewDialect(dbal.EngineSQLite)
	require.NoError(t, err)
	drv := dbal.NewGenericDriver(dialect, db1)
	require.NoError(t, drv.Close())

	_, ok1 := upgradedCatalogs.Load(db1)
	_, ok2 := upgradedCatalogs.Load(db2)
	assert.False(t, ok1)
	assert.True(t, ok2, "unrelated pool cache entry must remain intact")
}
