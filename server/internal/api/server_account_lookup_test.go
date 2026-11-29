package api_test

import (
	"net/http"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/file4base/file4base-app/server/internal/api"
	"github.com/file4base/file4base-app/server/internal/control"
)

// #190, finding 3: when the control store cannot be read, a sign-in cannot
// tell whether the name is a server account, so it is refused (503) rather
// than checked against the database's own accounts. On an engine server
// accounts do not sign in to, the answer does not depend on the control
// store, which is not read.
func TestServerAccountLookup_FailsClosed(t *testing.T) {
	requireServerAccountSignIn(t)
	store, err := control.NewStore(filepath.Join(t.TempDir(), "control.db"))
	require.NoError(t, err)
	s := newServerToolsHarnessWith(t, true, func(o *api.Options) { o.ControlStore = store })

	code, _ := signIn(t, s, s.aliceDB, "alice", "alice-pass-1")
	require.Equal(t, http.StatusOK, code)

	require.NoError(t, store.Close())
	code, _ = signIn(t, s, s.aliceDB, "alice", "alice-pass-1")
	assert.Equal(t, http.StatusServiceUnavailable, code)
}

// Fable review: a database is taken out of server accounts' scopes before it
// is dropped. When that cannot be written, the database is not dropped, so
// its name never stays in a scope for a database created later under it.
func TestServerAccountScope_DropStopsWhenTheScopeCannotBeCleared(t *testing.T) {
	store, err := control.NewStore(filepath.Join(t.TempDir(), "control.db"))
	require.NoError(t, err)
	s := newServerToolsHarnessWith(t, true, func(o *api.Options) { o.ControlStore = store })

	require.NoError(t, store.Close())
	rec := s.do(http.MethodDelete, "/api/v1/databases/"+s.aliceDB, s.aliceToken, nil, nil)
	assert.Equal(t, http.StatusServiceUnavailable, rec.Code, rec.Body.String())
	rec = s.do(http.MethodGet, "/api/v1/schemas/tables", s.aliceToken, nil, nil)
	assert.Equal(t, http.StatusOK, rec.Code, "the database is still there: %s", rec.Body.String())
}
