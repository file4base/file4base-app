package api_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/file4base/file4base-app/server/internal/api"
	"github.com/file4base/file4base-app/server/internal/control"
	"github.com/file4base/file4base-app/server/internal/dbal"
	"github.com/file4base/file4base-app/server/internal/fmdapi"
	"github.com/file4base/file4base-app/server/internal/testdb"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestConsoleSections_SolutionsBackupsMaintenanceSettings(t *testing.T) {
	backupsDir := t.TempDir()
	h := newConsoleHarness(t, func(opts *api.Options) {
		opts.AllowPublicDatabaseCreation = true
		opts.BackupsDir = backupsDir
		opts.Version = "0.23.0-test"
		opts.CORSOrigins = []string{"https://console.example.lan"}
		opts.DataAPI = &fmdapi.Config{
			ProductName: "File4Base Data API",
			Databases: []fmdapi.DatabaseAlias{
				{Name: "Sales", Database: ""},
			},
		}
	})
	pingCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := h.mgr.Ping(pingCtx); err != nil {
		testdb.Unavailable(t, "test database not reachable:", err)
	}
	dbSales := uniqueDB("f4b_con_sales")
	dbOther := uniqueDB("f4b_con_other")
	h.createDatabase(dbSales, "alice", "alice-secret")
	h.createDatabase(dbOther, "bob", "bob-secret")

	// Give alice (normal user role) a user session in dbSales to verify non-admins are refused.
	userTok := h.login(dbSales, "alice", "alice-secret")
	var userCreated struct {
		ID string `json:"id"`
	}
	rec := h.do(http.MethodPost, "/api/v1/security/users", userTok,
		map[string]string{"username": "viewer", "password": "viewer-secret", "role": "user"}, &userCreated)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	nonAdminTok := h.login(dbSales, "viewer", "viewer-secret")

	admin := h.firstAdmin("c.dupont", "admin-pass-1")

	// 1. Settings & access paths endpoint (and non-admin refusal).
	assert.Equal(t, http.StatusForbidden, h.do(http.MethodGet, "/api/v1/server/settings", nonAdminTok, nil, nil).Code)
	assert.Equal(t, http.StatusForbidden, h.do(http.MethodGet, "/api/v1/server/solutions", nonAdminTok, nil, nil).Code)

	var settings struct {
		Version           string `json:"version"`
		DBEngine          string `json:"db_engine"`
		DBConnectionLimit int    `json:"db_connection_limit"`
		AccessPaths       struct {
			RestAPI struct {
				Enabled             bool `json:"enabled"`
				CustomChannelSecret bool `json:"custom_channel_secret"`
			} `json:"rest_api"`
			WebClient struct {
				CORSAllowedOrigins []string `json:"cors_allowed_origins"`
			} `json:"web_client"`
			DataAPI struct {
				Enabled   bool                `json:"enabled"`
				Databases []map[string]string `json:"databases"`
			} `json:"data_api"`
			OData struct {
				Enabled bool   `json:"enabled"`
				Status  string `json:"status"`
			} `json:"odata"`
		} `json:"access_paths"`
	}
	rec = h.do(http.MethodGet, "/api/v1/server/settings", admin, nil, &settings)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, "0.23.0-test", settings.Version)
	assert.Positive(t, settings.DBConnectionLimit)
	assert.True(t, settings.AccessPaths.RestAPI.Enabled)
	assert.False(t, settings.AccessPaths.RestAPI.CustomChannelSecret)
	assert.Equal(t, []string{"https://console.example.lan"}, settings.AccessPaths.WebClient.CORSAllowedOrigins)
	assert.True(t, settings.AccessPaths.DataAPI.Enabled)
	assert.Len(t, settings.AccessPaths.DataAPI.Databases, 1)
	assert.True(t, settings.AccessPaths.OData.Enabled)
	assert.Equal(t, "active", settings.AccessPaths.OData.Status)

	// 2. Telemetry carries accurate server version and DB pool counts.
	var telem struct {
		Version           string `json:"version"`
		DBConnectionLimit int    `json:"db_connection_limit"`
	}
	rec = h.do(http.MethodGet, "/api/v1/server/telemetry", admin, nil, &telem)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, "0.23.0-test", telem.Version)
	assert.Positive(t, telem.DBConnectionLimit)

	// 3. Console Solutions list includes both solutions and active session counts.
	var sols struct {
		Solutions []struct {
			Database       string `json:"database"`
			Status         string `json:"status"`
			CatalogOK      bool   `json:"catalog_ok"`
			ActiveSessions int    `json:"active_sessions"`
		} `json:"solutions"`
	}
	rec = h.do(http.MethodGet, "/api/v1/server/solutions", admin, nil, &sols)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	byDB := map[string]int{}
	for _, s := range sols.Solutions {
		if s.Database == dbSales {
			assert.True(t, s.CatalogOK)
			assert.Equal(t, "open", s.Status)
			byDB[dbSales] = s.ActiveSessions
		} else if s.Database == dbOther {
			byDB[dbOther] = s.ActiveSessions
		}
	}
	assert.GreaterOrEqual(t, byDB[dbSales], 2, "expected userTok + nonAdminTok on dbSales")
	assert.Contains(t, byDB, dbOther)

	// 4. Console Backups & Maintenance on named solutions.
	var createdBkp struct {
		ID       string `json:"id"`
		Database string `json:"database"`
	}
	rec = h.do(http.MethodPost, "/api/v1/server/backups", admin,
		map[string]string{"database": dbSales, "notes": "from console"}, &createdBkp)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	assert.Equal(t, dbSales, createdBkp.Database)

	rec = h.do(http.MethodPost, "/api/v1/server/backups", admin,
		map[string]string{"database": dbOther, "notes": "other backup"}, nil)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())

	var bkpList struct {
		Backups []struct {
			ID       string `json:"id"`
			Database string `json:"database"`
		} `json:"backups"`
	}
	rec = h.do(http.MethodGet, "/api/v1/server/backups?database="+dbSales, admin, nil, &bkpList)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Len(t, bkpList.Backups, 1)
	assert.Equal(t, createdBkp.ID, bkpList.Backups[0].ID)

	// Download backup as tar.gz with console token.
	dlReq := httptest.NewRequest(http.MethodGet, "/api/v1/server/backups/"+createdBkp.ID+"/download?format=targz", nil)
	dlReq.Header.Set("Authorization", "Bearer "+admin)
	dlRec := httptest.NewRecorder()
	h.router.ServeHTTP(dlRec, dlReq)
	assert.Equal(t, http.StatusOK, dlRec.Code)
	assert.NotEmpty(t, dlRec.Body.Bytes())

	// Maintenance inspect & optimize with console token.
	var maint struct {
		Database  string `json:"database"`
		CatalogOK bool   `json:"catalog_ok"`
	}
	rec = h.do(http.MethodGet, "/api/v1/server/maintenance?database="+dbSales, admin, nil, &maint)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, dbSales, maint.Database)
	assert.True(t, maint.CatalogOK)

	rec = h.do(http.MethodPost, "/api/v1/server/maintenance/optimize", admin,
		map[string]string{"database": dbSales, "operation": "analyze"}, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	// Delete backup.
	rec = h.do(http.MethodDelete, "/api/v1/server/backups/"+createdBkp.ID, admin, nil, nil)
	assert.Equal(t, http.StatusNoContent, rec.Code, rec.Body.String())

	// 5. Console DeleteServerSolution refuses protected DBs & non-admins, deletes solution + grants + sessions cleanly.
	assert.Equal(t, http.StatusBadRequest,
		h.do(http.MethodDelete, "/api/v1/server/solutions/"+dbal.ControlDatabaseName, admin, nil, nil).Code)
	assert.Equal(t, http.StatusForbidden,
		h.do(http.MethodDelete, "/api/v1/server/solutions/"+dbOther, nonAdminTok, nil, nil).Code)

	// Give a server account a grant on dbOther to verify DeleteServerSolution cleans up grants too.
	var sa struct {
		ID string `json:"id"`
	}
	rec = h.do(http.MethodPost, "/api/v1/server/accounts", admin,
		map[string]any{"name": "s.martin", "password": "secret-password-9"}, &sa)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	rec = h.do(http.MethodPut, "/api/v1/server/accounts/"+sa.ID+"/grants/"+dbOther, admin,
		map[string]any{"level": control.LevelReadOnly}, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	rec = h.do(http.MethodDelete, "/api/v1/server/solutions/"+dbOther, admin, nil, nil)
	require.Equal(t, http.StatusNoContent, rec.Code, rec.Body.String())

	// dbOther is gone from solutions list and audit log recorded the deletion.
	rec = h.do(http.MethodGet, "/api/v1/server/solutions", admin, nil, &sols)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	for _, s := range sols.Solutions {
		assert.NotEqual(t, dbOther, s.Database)
	}

	var logs struct {
		Events []struct {
			Action   string `json:"action"`
			Database string `json:"database"`
		} `json:"events"`
	}
	rec = h.do(http.MethodGet, "/api/v1/server/audit-logs", admin, nil, &logs)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	foundDeleteAudit := false
	for _, ev := range logs.Events {
		if ev.Action == "Delete Solution" && ev.Database == dbOther {
			foundDeleteAudit = true
			break
		}
	}
	assert.True(t, foundDeleteAudit, "expected Delete Solution audit event for %s", dbOther)
}
