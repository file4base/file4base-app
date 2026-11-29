package api

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/file4base/file4base-app/server/internal/control"
)

// #190, point 4: the sign-in compares database names exactly, as the
// control store does on every request, so it never opens a session the next
// request refuses (or a row in a database the account does not reach).
func TestServerAccountReaches_ComparesDatabaseNamesExactly(t *testing.T) {
	acc := &control.ServerAccount{Databases: []string{"sales"}}
	assert.True(t, serverAccountReaches(acc, "sales"))
	assert.False(t, serverAccountReaches(acc, "Sales"))
	assert.True(t, serverAccountReaches(&control.ServerAccount{AllDatabases: true}, "Sales"))
}
