package main

import (
	"strings"

	"github.com/file4base/file4base-app/server/internal/control"
)

// openControlStore opens the control store at path. A store that cannot be
// opened is an error, never replaced by an empty one held in memory: the
// control store holds the server's accounts, grants, reserved names and
// schedules, so an empty one would make a configured server look like a
// fresh install, open to its first-run setup, and lose whatever was then
// written to it at the next start. Only ":memory:", asked for by name, runs
// without one, and persistent then reports false.
func openControlStore(path string) (store *control.Store, persistent bool, err error) {
	inMemory := strings.TrimSpace(path) == ":memory:"
	store, err = control.NewStore(path)
	if err != nil {
		return nil, false, err
	}
	return store, !inMemory, nil
}
