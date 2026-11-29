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
