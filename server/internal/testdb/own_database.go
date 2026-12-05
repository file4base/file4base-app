package testdb

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/file4base/file4base-app/server/internal/dbal"
)

// RunInOwnDatabase runs a package's tests against a database created for this
// test binary and dropped after it, and points DevDSN at it. `go test ./...`
// runs the packages in parallel, and a scratch database they all share lets
// one package see another's half-made tables: a test that exports the whole
// database then fails at random. A package's TestMain calls it:
//
//	func TestMain(m *testing.M) { os.Exit(testdb.RunInOwnDatabase(m)) }
//
// Without a database server the tests run as they did before, and the tests
// that need a database skip or fail as usual.
func RunInOwnDatabase(m *testing.M) int {
	mgr, err := dbal.NewMultiDatabaseManager(Engine(), AdminDSN())
	if err != nil {
		fmt.Fprintln(os.Stderr, "testdb: no database server:", err)
		return m.Run()
	}
	defer mgr.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	name := fmt.Sprintf("f4b_t_%d_%d", os.Getpid(), time.Now().UnixNano())
	if err := mgr.CreateDatabase(ctx, name); err != nil {
		fmt.Fprintln(os.Stderr, "testdb: cannot create a database:", err)
		return m.Run()
	}
	defer func() {
		if err := mgr.DropDatabase(context.Background(), name); err != nil {
			fmt.Fprintln(os.Stderr, "testdb: cannot drop", name+":", err)
		}
	}()
	// The override is read by DevDSN on every call, so the whole binary uses the
	// database of this run, whatever F4B_TEST_DEV_DSN the environment names.
	if err := os.Setenv("F4B_TEST_DEV_DSN", mgr.BuildDSN(name)); err != nil {
		fmt.Fprintln(os.Stderr, "testdb: cannot point DevDSN at", name+":", err)
		return m.Run()
	}
	return m.Run()
}
