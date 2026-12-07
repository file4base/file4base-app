package dbal_test

import (
	"compress/gzip"
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/file4base/file4base-app/server/internal/dbal"
	"github.com/file4base/file4base-app/server/internal/testdb"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The password goes to the tool in its environment: an argument is listed by
// the process table to every user of the host.
func TestEngineDumpFor_PostgresKeepsThePasswordOutOfTheArguments(t *testing.T) {
	d, err := dbal.EngineDumpFor(dbal.EnginePostgres, "postgres://file4base:p%40ss%3Aword@db.example:5433/postgres?sslmode=require")
	require.NoError(t, err)
	assert.Equal(t, "pg_dumpall", d.Program)
	assert.Equal(t, []string{"--clean", "--if-exists", "--no-password",
		"-h", "db.example", "-p", "5433", "-U", "file4base", "-l", "postgres"}, d.Args)
	assert.Equal(t, []string{"PGPASSWORD=p@ss:word", "PGSSLMODE=require"}, d.Env)
	for _, a := range d.Args {
		assert.NotContains(t, a, "p@ss")
	}
	assert.Equal(t, "-- PostgreSQL database cluster dump complete", d.Marker)
}

func TestEngineDumpFor_MariaDBKeepsThePasswordOutOfTheArguments(t *testing.T) {
	d, err := dbal.EngineDumpFor(dbal.EngineMariaDB, "file4base:s3cret@tcp(db.example:3306)/mysql")
	require.NoError(t, err)
	assert.Equal(t, "mariadb-dump", d.Program)
	assert.Contains(t, d.Args, "--all-databases")
	assert.Equal(t, []string{"-h", "db.example", "-P", "3306"}, d.Args[len(d.Args)-4:])
	assert.Equal(t, []string{"MYSQL_PWD=s3cret"}, d.Env)
	for _, a := range d.Args {
		assert.NotContains(t, a, "s3cret")
	}
}

func TestEngineDumpFor_RefusesWhatIsNotAServer(t *testing.T) {
	_, err := dbal.EngineDumpFor(dbal.EnginePostgres, "postgres:///postgres")
	assert.ErrorContains(t, err, "the host of the server")
	_, err = dbal.EngineDumpFor(dbal.EngineSQLite, "./data/solutions")
	assert.ErrorContains(t, err, "one file per solution")
	_, err = dbal.EngineDumpFor(dbal.EngineMariaDB, "not a dsn")
	assert.Error(t, err)
}

// A dump is never written over a file, so a second run cannot lose the first.
func TestWriteEngineDump_RefusesAnExistingFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "dump.sql.gz")
	require.NoError(t, os.WriteFile(path, []byte("earlier"), 0o600))
	_, err := dbal.WriteEngineDump(context.Background(), dbal.EnginePostgres, "postgres://u:p@127.0.0.1:1/postgres", path)
	assert.ErrorContains(t, err, "already exists")
	content, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, "earlier", string(content))
}

// The dump of the test server: gzipped, complete, readable by its owner only.
// It needs the engine's tool on the PATH; without it the test is skipped.
func TestWriteEngineDump_WritesACompleteDumpOfTheTestServer(t *testing.T) {
	engine := testdb.Engine()
	if engine == dbal.EngineSQLite {
		t.Skip("SQLite has no server to dump")
	}
	dsn := testdb.AdminDSN()
	d, err := dbal.EngineDumpFor(engine, dsn)
	require.NoError(t, err)
	if _, err := exec.LookPath(d.Program); err != nil {
		t.Skipf("%s is not installed here", d.Program)
	}
	path := filepath.Join(t.TempDir(), "dump.sql.gz")
	size, err := dbal.WriteEngineDump(context.Background(), engine, dsn, path)
	require.NoError(t, err)
	require.Greater(t, size, int64(0))

	info, err := os.Stat(path)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	_, err = os.Stat(path + ".partial")
	assert.True(t, os.IsNotExist(err), "the partial file is renamed away")

	f, err := os.Open(path)
	require.NoError(t, err)
	defer f.Close()
	gz, err := gzip.NewReader(f)
	require.NoError(t, err)
	body, err := io.ReadAll(gz)
	require.NoError(t, err)
	assert.True(t, strings.Contains(string(body), d.Marker), "the dump is complete")
}
