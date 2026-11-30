package api_test

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type grantSignIn struct {
	Token string `json:"token"`
	User  struct {
		Role          string `json:"role"`
		ServerAccount bool   `json:"server_account"`
	} `json:"user"`
	Capabilities []string `json:"capabilities"`
	Access       struct {
		Level  string `json:"level"`
		Design bool   `json:"design"`
	} `json:"access"`
}

// grantedSession creates a server account holding one grant on aliceDB and
// signs it in there. The table "notes" exists in aliceDB.
func grantedSession(t *testing.T, s *serverToolsHarness, name string, grant map[string]interface{}) grantSignIn {
	t.Helper()
	id := createServerAccount(t, s, map[string]interface{}{"name": name, "password": name + "-pass-1"})
	rec := s.do(http.MethodPut, "/api/v1/server/accounts/"+id+"/grants/"+s.aliceDB, s.adminToken, grant, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var reply grantSignIn
	rec = s.do(http.MethodPost, "/api/v1/auth/login", "", map[string]string{
		"database": s.aliceDB, "username": name, "password": name + "-pass-1",
	}, &reply)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.True(t, reply.User.ServerAccount)
	return reply
}

func notesTable(t *testing.T, s *serverToolsHarness) {
	t.Helper()
	var table struct {
		ID string `json:"id"`
	}
	rec := s.do(http.MethodPost, "/api/v1/schemas/tables", s.aliceToken, map[string]string{"display_name": "Notes", "custom_name": "notes"}, &table)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	rec = s.do(http.MethodPost, "/api/v1/schemas/tables/"+table.ID+"/columns", s.aliceToken, map[string]interface{}{
		"name": "body", "display_name": "body", "field_type": "TEXT", "is_nullable": true,
	}, nil)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	rec = s.do(http.MethodPost, "/api/v1/data/notes", s.aliceToken, map[string]string{"body": "seed"}, nil)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
}

func client(level string) map[string]interface{} {
	return map[string]interface{}{"level": level, "paths": map[string]bool{"client": true}}
}

// The grant level decides the session role and whether records can change
// (spec 2.3, level table).
func TestServerAccessEnforcement_LevelDecidesTheSession(t *testing.T) {
	s := newServerToolsHarness(t, true)
	notesTable(t, s)

	ro := grantedSession(t, s, "reader", client("read_only"))
	assert.Equal(t, "user", ro.User.Role)
	assert.Equal(t, "read_only", ro.Access.Level)
	rec := s.do(http.MethodGet, "/api/v1/data/notes", ro.Token, nil, nil)
	assert.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	rec = s.do(http.MethodPost, "/api/v1/data/notes", ro.Token, map[string]string{"body": "no"}, nil)
	assert.Equal(t, http.StatusForbidden, rec.Code, "read_only writes nothing: %s", rec.Body.String())

	rw := grantedSession(t, s, "writer", client("read_write"))
	assert.Equal(t, "user", rw.User.Role)
	rec = s.do(http.MethodPost, "/api/v1/data/notes", rw.Token, map[string]string{"body": "yes"}, nil)
	assert.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	rec = s.do(http.MethodPost, "/api/v1/schemas/tables", rw.Token, map[string]string{"display_name": "T2", "custom_name": "t2"}, nil)
	assert.Equal(t, http.StatusForbidden, rec.Code, "no design: %s", rec.Body.String())

	designer := client("read_write")
	designer["design"] = true
	ds := grantedSession(t, s, "designer", designer)
	assert.Equal(t, "admin", ds.User.Role)
	rec = s.do(http.MethodPost, "/api/v1/schemas/tables", ds.Token, map[string]string{"display_name": "T3", "custom_name": "t3"}, nil)
	assert.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	// Design is not full access: accounts, privilege sets and data sources
	// stay out of reach, as do whole-database operations.
	for _, c := range []struct{ method, path string }{
		{http.MethodGet, "/api/v1/security/users"},
		{http.MethodGet, "/api/v1/data-sources"},
		{http.MethodGet, "/api/v1/solutions/export"},
	} {
		rec = s.do(c.method, c.path, ds.Token, nil, nil)
		assert.Equal(t, http.StatusForbidden, rec.Code, c.method+" "+c.path)
	}

	full := grantedSession(t, s, "owner", client("full"))
	assert.Equal(t, "owner", full.User.Role)
	assert.True(t, full.Access.Design, "full implies design")
	rec = s.do(http.MethodGet, "/api/v1/security/users", full.Token, nil, nil)
	assert.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	var who map[string]interface{}
	rec = s.do(http.MethodGet, "/api/v1/auth/session", ro.Token, nil, &who)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, true, who["server_account"])
	require.IsType(t, map[string]interface{}{}, who["access"])
	assert.Equal(t, "read_only", who["access"].(map[string]interface{})["level"])
}

// Export and import come from the grant, whatever the database's privilege
// sets say; fmrest is never granted to a server account in phase A.
func TestServerAccessEnforcement_CapabilitiesComeFromTheGrant(t *testing.T) {
	s := newServerToolsHarness(t, true)
	notesTable(t, s)

	plain := grantedSession(t, s, "plain", client("read_write"))
	assert.Empty(t, plain.Capabilities)
	rec := s.do(http.MethodPost, "/api/v1/data/notes/export", plain.Token, map[string]string{"format": "csv"}, nil)
	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())

	exporter := client("read_write")
	exporter["export"] = true
	ex := grantedSession(t, s, "exporter", exporter)
	assert.Equal(t, []string{"bulk_export"}, ex.Capabilities)
	rec = s.do(http.MethodPost, "/api/v1/data/notes/export", ex.Token, map[string]string{"format": "csv"}, nil)
	assert.NotEqual(t, http.StatusForbidden, rec.Code, rec.Body.String())

	full := grantedSession(t, s, "fuller", client("full"))
	assert.ElementsMatch(t, []string{"bulk_export", "bulk_import"}, full.Capabilities)
}

// paths.client=false refuses the sign-in with a reason once the password is
// right; level none is no grant at all, so the database's own accounts decide.
func TestServerAccessEnforcement_PathAndNone(t *testing.T) {
	s := newServerToolsHarness(t, true)
	id := createServerAccount(t, s, map[string]interface{}{"name": "pathless", "password": "pathless-pass-1"})
	rec := s.do(http.MethodPut, "/api/v1/server/accounts/"+id+"/grants/"+s.aliceDB, s.adminToken,
		map[string]interface{}{"level": "read_write", "paths": map[string]bool{"client": false}}, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var problem struct {
		Code string `json:"code"`
	}
	rec = s.do(http.MethodPost, "/api/v1/auth/login", "", map[string]string{
		"database": s.aliceDB, "username": "pathless", "password": "pathless-pass-1",
	}, &problem)
	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	assert.Equal(t, "access_path_denied", problem.Code)
	rec = s.do(http.MethodPost, "/api/v1/auth/login", "", map[string]string{
		"database": s.aliceDB, "username": "pathless", "password": "wrong-pass-1",
	}, nil)
	assert.Equal(t, http.StatusUnauthorized, rec.Code, "a wrong password tells nothing about paths")

	// A none grant on aliceDB overrides a * grant: the server account does
	// not take the name there, so the database account "alice" signs in.
	alice := createServerAccount(t, s, map[string]interface{}{"name": "alice", "password": "server-alice-1"})
	rec = s.do(http.MethodPut, "/api/v1/server/accounts/"+alice+"/grants/%2A", s.adminToken, client("read_write"), nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	rec = s.do(http.MethodPut, "/api/v1/server/accounts/"+alice+"/grants/"+s.aliceDB, s.adminToken, client("none"), nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var reply grantSignIn
	rec = s.do(http.MethodPost, "/api/v1/auth/login", "", map[string]string{
		"database": s.aliceDB, "username": "alice", "password": "alice-pass-1",
	}, &reply)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.False(t, reply.User.ServerAccount)
}
