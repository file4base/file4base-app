package dbal

// CatalogColumnsSQL is a subquery of the physical columns of the database a
// connection works in, with the columns table_name, column_name,
// is_nullable ('YES' or 'NO') and column_default, as
// information_schema.columns gives them.
func CatalogColumnsSQL(engine EngineType) string {
	switch engine {
	case EngineMariaDB:
		return `(SELECT table_name, column_name, is_nullable, column_default FROM information_schema.columns WHERE table_schema = DATABASE())`
	default:
		return `(SELECT table_name, column_name, is_nullable, column_default FROM information_schema.columns WHERE table_schema = current_schema())`
	}
}

// CatalogTablesSQL is a subquery of the physical tables of the database a
// connection works in, with the column table_name.
func CatalogTablesSQL(engine EngineType) string {
	switch engine {
	case EngineMariaDB:
		return `(SELECT table_name FROM information_schema.tables WHERE table_schema = DATABASE())`
	default:
		return `(SELECT table_name FROM information_schema.tables WHERE table_schema = current_schema())`
	}
}

// RowLockClause locks the rows a SELECT in a transaction reads until it
// ends, so a read-then-write cannot race another one. On PostgreSQL the lock
// does not block the foreign keys that point at the rows.
func RowLockClause(engine EngineType) string {
	if engine == EnginePostgres {
		return " FOR NO KEY UPDATE"
	}
	return " FOR UPDATE"
}
