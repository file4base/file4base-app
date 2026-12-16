package dbal

import (
	"database/sql"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDriverClose_EvictsSQLiteSortIndexes(t *testing.T) {
	db1, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	db2, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	defer db2.Close()

	k1 := fmt.Sprintf("%p\x00tbl\x00col1", db1)
	k2 := fmt.Sprintf("%p\x00tbl\x00col2", db1)
	kOther := fmt.Sprintf("%p\x00tbl\x00col1", db2)

	sqliteSortIndexes.Store(k1, true)
	sqliteSortIndexes.Store(k2, time.Now())
	sqliteSortIndexes.Store(kOther, true)
	t.Cleanup(func() {
		sqliteSortIndexes.Delete(k1)
		sqliteSortIndexes.Delete(k2)
		sqliteSortIndexes.Delete(kOther)
	})

	drv, err := NewDialect(EngineSQLite)
	require.NoError(t, err)
	d := NewGenericDriver(drv, db1)
	require.NoError(t, d.Close())

	_, ok1 := sqliteSortIndexes.Load(k1)
	_, ok2 := sqliteSortIndexes.Load(k2)
	_, okOther := sqliteSortIndexes.Load(kOther)
	assert.False(t, ok1)
	assert.False(t, ok2)
	assert.True(t, okOther, "entries for other pools must remain intact")
}
