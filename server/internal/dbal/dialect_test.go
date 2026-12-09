package dbal_test

import (
	"testing"

	"github.com/file4base/file4base-app/server/internal/dbal"
	"github.com/file4base/file4base-app/server/internal/dbal/postgres"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func init() {
	dbal.RegisterDialect(dbal.EnginePostgres, func() dbal.Dialect { return postgres.New() })
}

func sampleTable() dbal.TableDefinition {
	return dbal.TableDefinition{
		Name: "customers",
		Columns: []dbal.ColumnDefinition{
			{Name: "id", Type: dbal.FieldTypeText, IsPrimaryKey: true},
			{Name: "first_name", Type: dbal.FieldTypeText, IsNullable: false},
			{Name: "balance", Type: dbal.FieldTypeNumber, IsNullable: true},
			{Name: "status", Type: dbal.FieldTypeText, IsNullable: false},
		},
	}
}

func TestPostgresDialect_BuildCreateTableSQL(t *testing.T) {
	dialect := postgres.New()
	sql, err := dialect.BuildCreateTableSQL(sampleTable())
	require.NoError(t, err)
	assert.Contains(t, sql, "CREATE TABLE \"customers\" (")
	assert.NotContains(t, sql, "IF NOT EXISTS")
	assert.Contains(t, sql, "\"id\" TEXT PRIMARY KEY")
	assert.Contains(t, sql, "\"first_name\" TEXT NOT NULL")
	assert.Contains(t, sql, "\"balance\" NUMERIC")
	assert.Contains(t, sql, "\"status\" TEXT NOT NULL")
	assert.NotContains(t, sql, "DEFAULT", "DDL never carries caller-supplied defaults (#1)")
}

func TestPostgresDialect_BuildAddDropColumnSQL(t *testing.T) {
	dialect := postgres.New()
	addSQL, err := dialect.BuildAddColumnSQL("customers", dbal.ColumnDefinition{
		Name:       "email",
		Type:       dbal.FieldTypeText,
		IsNullable: true,
	})
	require.NoError(t, err)
	assert.Equal(t, "ALTER TABLE \"customers\" ADD COLUMN \"email\" TEXT;", addSQL)

	dropSQL, err := dialect.BuildDropColumnSQL("customers", "email")
	require.NoError(t, err)
	assert.Equal(t, "ALTER TABLE \"customers\" DROP COLUMN IF EXISTS \"email\";", dropSQL)
}

// Every user table numbers its records in creation order, in a column the
// engine fills; an existing table is given it.
func TestDialects_CreationOrderColumn(t *testing.T) {
	def := sampleTable()
	def.CreationOrder = true
	pg, err := postgres.New().BuildCreateTableSQL(def)
	require.NoError(t, err)
	assert.Contains(t, pg, `"f4b$creation_order" BIGINT GENERATED ALWAYS AS IDENTITY UNIQUE`)
	assert.Contains(t, pg, `"f4b$mod_count" BIGINT NOT NULL DEFAULT 0`, "and counts each record's modifications")
	assert.Equal(t, `ALTER TABLE "customers" ADD COLUMN "f4b$mod_count" BIGINT NOT NULL DEFAULT 0`,
		dbal.AddModCountSQL(postgres.New(), "customers"))
	assert.Equal(t, " OVERRIDING SYSTEM VALUE", dbal.OverridingSystemValue(dbal.EnginePostgres))
	assert.Empty(t, dbal.OverridingSystemValue(dbal.EngineSQLite))

	assert.Equal(t, `ALTER TABLE "customers" ADD COLUMN "f4b$creation_order" BIGINT GENERATED ALWAYS AS IDENTITY UNIQUE`,
		dbal.AddCreationOrderSQL(postgres.New(), "customers"), "PostgreSQL bounds the wait with lock_timeout")
}
