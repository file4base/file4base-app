package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestAgentCLIWorkflow(t *testing.T) {
	var clonedDB string
	var appliedDBs []string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/security/login":
			var req struct {
				Database string `json:"database"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			_ = json.NewEncoder(w).Encode(map[string]string{"token": "tok-" + req.Database})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/solutions/design-report":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"format":"file4base_design","version":"1.0","solution":"Demo","tables":[]}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/solutions/design-plan":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"valid": true,
				"plan": map[string]any{
					"changes": []map[string]any{
						{"kind": "table", "action": "create", "target": "notes"},
					},
					"summary": map[string]int{"creates": 1},
				},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/solutions/clone":
			var req struct {
				TargetDatabase string `json:"target_database"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			clonedDB = req.TargetDatabase
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]string{"database": clonedDB})
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/solutions/design-apply":
			tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer tok-")
			appliedDBs = append(appliedDBs, tok)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"applied": true,
				"plan": map[string]any{
					"changes": []map[string]any{},
					"summary": map[string]int{},
				},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/solutions/meta":
			_ = json.NewEncoder(w).Encode(map[string]string{"solution_name": "Demo"})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	dir := t.TempDir()
	t.Setenv("F4B_URL", srv.URL)
	t.Setenv("F4B_DB", "demo_db")
	t.Setenv("F4B_USER", "owner")
	t.Setenv("F4B_PASSWORD", "secret")

	var out, errOut bytes.Buffer
	client := srv.Client()

	// 1. init scaffolds AGENTS.md, f4b-agent.json (no secrets), tests/smoke.json, and design.json
	require.NoError(t, run([]string{"init", "--dir", dir}, &out, &errOut, client))
	cfgRaw, err := os.ReadFile(filepath.Join(dir, "f4b-agent.json"))
	require.NoError(t, err)
	require.NotContains(t, string(cfgRaw), "secret")
	require.FileExists(t, filepath.Join(dir, "AGENTS.md"))
	require.FileExists(t, filepath.Join(dir, "design.json"))
	require.FileExists(t, filepath.Join(dir, "tests", "smoke.json"))

	// 2. pull refreshes design.json
	out.Reset()
	require.NoError(t, run([]string{"pull", "--dir", dir}, &out, &errOut, client))
	require.Contains(t, out.String(), "Wrote ")

	// 3. plan displays human diff
	out.Reset()
	require.NoError(t, run([]string{"plan", "--dir", dir}, &out, &errOut, client))
	require.Contains(t, out.String(), "+ [table] notes")

	// 4. apply with --clone creates staging DB and applies there without touching prod
	out.Reset()
	require.NoError(t, run([]string{"apply", "--dir", dir, "--clone", "demo_staging"}, &out, &errOut, client))
	require.Equal(t, "demo_staging", clonedDB)
	require.Equal(t, []string{"demo_staging"}, appliedDBs)

	// 5. test runs tests/smoke.json
	out.Reset()
	require.NoError(t, run([]string{"test", "--dir", dir}, &out, &errOut, client))
	require.Contains(t, out.String(), "1 passed, 0 failed")
}
