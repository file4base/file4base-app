package main

import (
	"os"
	"path/filepath"
	"testing"
)

// A control store that cannot be opened is an error: the server never falls
// back to an empty one, which would look like a fresh install.
func TestOpenControlStoreFailsClosed(t *testing.T) {
	dir := t.TempDir()
	blocker := filepath.Join(dir, "not-a-directory")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	corrupt := filepath.Join(dir, "corrupt.db")
	if err := os.WriteFile(corrupt, []byte("this is not an SQLite database, but long enough to have a header"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, path := range map[string]string{
		"not a database":      corrupt,
		"parent is a file":    filepath.Join(blocker, "file4base_control.db"),
		"path is a directory": dir,
	} {
		store, persistent, err := openControlStore(path)
		if err == nil {
			store.Close()
			t.Errorf("%s: opened %s (persistent=%v), want an error", name, path, persistent)
		}
	}
}

// A file path opens a persistent store; ":memory:" only when asked for by
// name, and says it is not persistent.
func TestOpenControlStore(t *testing.T) {
	store, persistent, err := openControlStore(filepath.Join(t.TempDir(), "data", "file4base_control.db"))
	if err != nil || !persistent {
		t.Fatalf("file path: persistent=%v err=%v, want a persistent store", persistent, err)
	}
	store.Close()

	store, persistent, err = openControlStore(" :memory: ")
	if err != nil || persistent {
		t.Fatalf(":memory:: persistent=%v err=%v, want an in-memory store", persistent, err)
	}
	store.Close()
}
