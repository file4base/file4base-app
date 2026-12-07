package extsource_test

import (
	"os"
	"testing"

	"github.com/file4base/file4base-app/server/internal/testdb"
)

// TestMain gives this package a database of its own (see testdb.RunInOwnDatabase).
func TestMain(m *testing.M) { os.Exit(testdb.RunInOwnDatabase(m)) }
