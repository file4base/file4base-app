package api_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/file4base/file4base-app/server/internal/schema"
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

func notesTable(t *testing.T, s *serverToolsHarness) string {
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
	return table.ID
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
		{http.MethodGet, "/api/v1/transfer-schedules"},
	} {
		rec = s.do(c.method, c.path, ds.Token, nil, nil)
		assert.Equal(t, http.StatusForbidden, rec.Code, c.method+" "+c.path)
	}

	full := grantedSession(t, s, "owner", client("full"))
	assert.Equal(t, "owner", full.User.Role)
	assert.True(t, full.Access.Design, "full implies design")
	rec = s.do(http.MethodGet, "/api/v1/security/users", full.Token, nil, nil)
	assert.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	// Review finding: full is not the drop (spec 2.3).
	rec = s.do(http.MethodDelete, "/api/v1/databases/"+s.aliceDB, full.Token, nil, nil)
	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())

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

// Review finding: reading a layout needs no design grant, changing one does.
func TestServerAccessEnforcement_LayoutsNeedDesignToChange(t *testing.T) {
	s := newServerToolsHarness(t, true)
	table := notesTable(t, s)
	var layout struct {
		ID string `json:"id"`
	}
	rec := s.do(http.MethodPost, "/api/v1/schemas/layouts", s.aliceToken, map[string]interface{}{
		"name": "Notes Form", "table_occurrence_id": table, "definition": map[string]string{"theme": "default"},
	}, &layout)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	path := "/api/v1/schemas/layouts/" + layout.ID
	change := map[string]interface{}{"name": "Changed", "definition": map[string]string{"theme": "default"}}

	ro := grantedSession(t, s, "reader", client("read_only"))
	rec = s.do(http.MethodGet, path, ro.Token, nil, nil)
	assert.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	rw := grantedSession(t, s, "writer", client("read_write"))
	rec = s.do(http.MethodPut, path, rw.Token, change, nil)
	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())

	designer := client("read_write")
	designer["design"] = true
	ds := grantedSession(t, s, "designer", designer)
	rec = s.do(http.MethodPut, path, ds.Token, change, nil)
	assert.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
}

// Review finding: a transfer's ends check export and import against the
// grant, not against the privilege set of the role the grant maps to.
func TestServerAccessEnforcement_TransfersUseTheGrant(t *testing.T) {
	s := newServerToolsHarness(t, true)
	notesTable(t, s)
	var archive struct {
		ID string `json:"id"`
	}
	rec := s.do(http.MethodPost, "/api/v1/schemas/tables", s.aliceToken, map[string]string{"display_name": "Archive", "custom_name": "archive"}, &archive)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	rec = s.do(http.MethodPost, "/api/v1/schemas/tables/"+archive.ID+"/columns", s.aliceToken, map[string]interface{}{
		"name": "body", "display_name": "body", "field_type": "TEXT", "is_nullable": true,
	}, nil)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	var saved struct {
		ID string `json:"id"`
	}
	rec = s.do(http.MethodPost, "/api/v1/transfers", s.aliceToken, map[string]interface{}{
		"name": "Archive notes", "source": map[string]string{"table": "notes"}, "destination": map[string]string{"table": "archive"},
		"mappings": []map[string]string{{"source_field": "body", "destination_field": "body"}},
		"mode":     schema.TransferModeAdd,
	}, &saved)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	run := "/api/v1/transfers/" + saved.ID + "/run"

	// The database's role "user" holds bulk_export and bulk_import by
	// default; the grant without them refuses the run.
	plain := grantedSession(t, s, "plain", client("read_write"))
	rec = s.do(http.MethodPost, run, plain.Token, nil, nil)
	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())

	both := client("read_write")
	both["export"], both["import"] = true, true
	mover := grantedSession(t, s, "mover", both)
	rec = s.do(http.MethodPost, run, mover.Token, nil, nil)
	assert.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
}

// Review finding: full on the server administration database would let a
// server account make a database owner there, who is a server
// administrator. Without administer_server it applies as read_write with
// design, so the database accounts stay out of reach.
func TestServerAccessEnforcement_AdminDatabaseFullIsNotServerAdministration(t *testing.T) {
	s := newServerToolsHarness(t, true)
	createServerAccount(t, s, map[string]interface{}{"name": "everywhere", "password": "everywhere-pass-1", "role": "owner", "all_databases": true})
	createServerAccount(t, s, map[string]interface{}{"name": "operator", "password": "operator-pass-1", "role": "owner", "all_databases": true, "super_owner": true})
	login := func(name string) grantSignIn {
		var reply grantSignIn
		rec := s.do(http.MethodPost, "/api/v1/auth/login", "", map[string]string{
			"database": s.adminDB, "username": name, "password": name + "-pass-1",
		}, &reply)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		return reply
	}

	plain := login("everywhere")
	assert.Equal(t, "admin", plain.User.Role)
	assert.Equal(t, "read_write", plain.Access.Level)
	rec := s.do(http.MethodPost, "/api/v1/security/users", plain.Token,
		map[string]string{"username": "minted", "password": "minted-pass-1", "role": "owner"}, nil)
	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	rec = s.do(http.MethodGet, "/api/v1/server/accounts", plain.Token, nil, nil)
	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())

	// Elsewhere the same grant is full.
	var other grantSignIn
	rec = s.do(http.MethodPost, "/api/v1/auth/login", "", map[string]string{
		"database": s.aliceDB, "username": "everywhere", "password": "everywhere-pass-1",
	}, &other)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, "owner", other.User.Role)

	admin := login("operator")
	assert.Equal(t, "owner", admin.User.Role)
	assert.Equal(t, "full", admin.Access.Level)
}

// A password set to be changed refuses the client sign-in with a reason once
// the password is right, and the reset is audited without the password.
func TestServerAccessEnforcement_PasswordChangeRequired(t *testing.T) {
	s := newServerToolsHarness(t, true)
	id := createServerAccount(t, s, map[string]interface{}{"name": "s.bernard", "password": "first-pass-1"})
	rec := s.do(http.MethodPut, "/api/v1/server/accounts/"+id+"/grants/"+s.aliceDB, s.adminToken, client("read_write"), nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	rec = s.do(http.MethodPut, "/api/v1/server/accounts/"+id+"/password", s.adminToken,
		map[string]interface{}{"password": "temporary-pass-1", "must_change_password": true}, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	var problem struct {
		Code  string `json:"code"`
		Token string `json:"token"`
	}
	rec = s.do(http.MethodPost, "/api/v1/auth/login", "", map[string]string{
		"database": s.aliceDB, "username": "s.bernard", "password": "temporary-pass-1",
	}, &problem)
	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	assert.Equal(t, "password_change_required", problem.Code)
	assert.Empty(t, problem.Token)
	rec = s.do(http.MethodPost, "/api/v1/auth/login", "", map[string]string{
		"database": s.aliceDB, "username": "s.bernard", "password": "wrong-pass-1",
	}, nil)
	assert.Equal(t, http.StatusUnauthorized, rec.Code, "a wrong password tells nothing")

	var audit struct {
		Events []struct {
			Action  string `json:"action"`
			Target  string `json:"target"`
			Details string `json:"details"`
		} `json:"events"`
	}
	rec = s.do(http.MethodGet, "/api/v1/server/audit-logs", s.adminToken, nil, &audit)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	found := false
	for _, ev := range audit.Events {
		if ev.Action == "Set Server Account Password" && ev.Target == "s.bernard" {
			found = true
			assert.Contains(t, ev.Details, `"must_change_password":true`)
		}
		// Not assert.NotContains: its failure message would print the password.
		assert.False(t, strings.Contains(ev.Details, "temporary-pass"), "never a password in the audit")
	}
	assert.True(t, found, "the reset is audited")
}
