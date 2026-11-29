package api

import (
	"context"

	"github.com/file4base/file4base-app/server/internal/data"
)

// ParseSortOrderForTest exposes the `sort` query parser to the package's
// external tests.
func ParseSortOrderForTest(values []string) []data.SortField { return parseSortOrder(values) }

// SetBackupHookForTest runs f while a backup is taken, between reading its
// design and its records. It returns what undoes it.
func SetBackupHookForTest(f func()) func() {
	if f == nil {
		return SetBackupContextHookForTest(nil)
	}
	return SetBackupContextHookForTest(func(context.Context) { f() })
}

// SetBackupContextHookForTest is SetBackupHookForTest with the backup's
// context, which a hook can wait on as a hung backup would.
func SetBackupContextHookForTest(f func(context.Context)) func() {
	backupHookForTest = f
	return func() { backupHookForTest = nil }
}
