package api

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/file4base/file4base-app/server/internal/auth"
	"github.com/file4base/file4base-app/server/internal/dbal"
	"github.com/file4base/file4base-app/server/internal/fmdapi"
	"github.com/file4base/file4base-app/server/internal/schema"
	"github.com/file4base/file4base-app/server/internal/telemetry"
	"github.com/go-chi/chi/v5"
)

type consoleRuntimeConfig struct {
	allowPublicDatabaseCreation bool
	corsOrigins                 []string
	trustedProxies              []string
	customChannelSecret         bool
	dataAPI                     *fmdapi.Config
}

// ConfigureRuntime records non-secret runtime options so the server console's
// Dashboard, Configuration, and Access paths views can inspect them.
func (h *ServerAdminHandler) ConfigureRuntime(opts Options) {
	proxies := make([]string, 0, len(opts.TrustedProxies))
	for _, n := range opts.TrustedProxies {
		if n != nil {
			proxies = append(proxies, n.String())
		}
	}
	h.runtime = consoleRuntimeConfig{
		allowPublicDatabaseCreation: opts.AllowPublicDatabaseCreation,
		corsOrigins:                 append([]string(nil), opts.CORSOrigins...),
		trustedProxies:              proxies,
		customChannelSecret:         strings.TrimSpace(opts.ChannelSecret) != "",
		dataAPI:                     opts.DataAPI,
	}
}

type serverSolutionSummary struct {
	Database       string `json:"database"`
	SolutionName   string `json:"solution_name"`
	Engine         string `json:"engine"`
	Status         string `json:"status"`
	CatalogOK      bool   `json:"catalog_ok"`
	DesignLocked   bool   `json:"design_locked"`
	ActiveSessions int    `json:"active_sessions"`
	BackupsCount   int    `json:"backups_count"`
	LastBackupAt   string `json:"last_backup_at,omitempty"`
}

// ListServerSolutions enumerates all hosted databases on the engine with their
// catalog status, design-lock flag, connected session count, and backup stats.
func (h *ServerAdminHandler) ListServerSolutions(w http.ResponseWriter, r *http.Request) {
	databases, err := h.dbMgr.ListDatabases(r.Context())
	if err != nil {
		telemetry.WriteInternalError(w, r, err)
		return
	}

	sessionCounts := make(map[string]int)
	if h.sessions != nil {
		for _, s := range h.sessions.ListSessions("") {
			if s.Kind == auth.KindConsole.String() || s.Database == "" {
				continue
			}
			sessionCounts[strings.ToLower(s.Database)]++
		}
	}

	backupCounts, lastBackupAt := h.backupStatsByDatabase()
	engineName := string(h.dbMgr.Engine())
	solutions := make([]serverSolutionSummary, 0, len(databases))
	for _, dbName := range databases {
		summary := serverSolutionSummary{
			Database:       dbName,
			SolutionName:   dbName,
			Engine:         engineName,
			Status:         "uninitialized",
			ActiveSessions: sessionCounts[strings.ToLower(dbName)],
			BackupsCount:   backupCounts[strings.ToLower(dbName)],
			LastBackupAt:   lastBackupAt[strings.ToLower(dbName)],
		}
		if h.controlStore != nil {
			if proj, err := h.controlStore.GetProject(r.Context(), dbName); err == nil && proj != nil {
				if strings.TrimSpace(proj.Name) != "" {
					summary.SolutionName = proj.Name
				}
				summary.DesignLocked = proj.DesignLocked
			}
		}
		if driver, err := h.dbMgr.DriverFor(r.Context(), dbName); err == nil {
			svc := schema.NewService(driver)
			if svc.HasSystemCatalog(r.Context()) {
				summary.CatalogOK = true
				summary.Status = "open"
				if meta, err := svc.GetSolutionMeta(r.Context(), dbName); err == nil {
					if strings.TrimSpace(meta.SolutionName) != "" {
						summary.SolutionName = meta.SolutionName
					}
					summary.DesignLocked = meta.DesignLocked
				}
			}
		}
		solutions = append(solutions, summary)
	}

	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{
		"solutions": solutions,
		"engine":    engineName,
		"total":     len(solutions),
	})
}

func (h *ServerAdminHandler) backupStatsByDatabase() (map[string]int, map[string]string) {
	counts := make(map[string]int)
	latest := make(map[string]string)
	entries, err := os.ReadDir(h.backupsDir)
	if err != nil {
		return counts, latest
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".f4b.json") {
			continue
		}
		hdr, err := readBackupHeader(filepath.Join(h.backupsDir, e.Name()))
		if err != nil || strings.TrimSpace(hdr.Database) == "" {
			continue
		}
		key := strings.ToLower(hdr.Database)
		counts[key]++
		created := hdr.CreatedAt
		if created == "" {
			if info, statErr := e.Info(); statErr == nil {
				created = info.ModTime().UTC().Format(time.RFC3339)
			}
		}
		if created > latest[key] {
			latest[key] = created
		}
	}
	return counts, latest
}

// DeleteServerSolution drops a hosted database from the engine, revokes its
// open sessions, clears its server grants/project row, and audits the deletion.
func (h *ServerAdminHandler) DeleteServerSolution(w http.ResponseWriter, r *http.Request) {
	name := strings.ToLower(strings.TrimSpace(chi.URLParam(r, "database")))
	if err := h.dbMgr.CheckDroppable(name); err != nil {
		telemetry.WriteProblem(w, r, http.StatusBadRequest, "Database Deletion Error", err.Error())
		return
	}
	if h.adminDatabase != "" && strings.EqualFold(name, h.adminDatabase) {
		cutoverDone := h.cutover != nil && h.cutover.done.Load()
		if !cutoverDone {
			telemetry.WriteProblem(w, r, http.StatusForbidden, "Forbidden",
				"the configured admin database cannot be dropped while legacy administration is active")
			return
		}
	}

	canonical, exists, err := h.dbMgr.LookupDatabase(r.Context(), name)
	if err != nil {
		telemetry.WriteInternalError(w, r, err)
		return
	}
	if !exists {
		telemetry.WriteProblem(w, r, http.StatusNotFound, "Database Not Found",
			"database '"+name+"' does not exist on this server")
		return
	}

	if h.controlStore != nil {
		if err := h.controlStore.RemoveDatabaseGrants(r.Context(), canonical); err != nil {
			if dbal.IsTooManyConnections(err) {
				w.Header().Set("Retry-After", telemetry.DatabaseBusyRetryAfter)
			}
			writeServerAccountsUnavailable(w, r)
			return
		}
	}

	if err := h.dbMgr.DropDatabase(r.Context(), canonical); err != nil {
		if dbal.IsTooManyConnections(err) {
			telemetry.WriteDatabaseBusy(w, r)
			return
		}
		telemetry.WriteProblem(w, r, http.StatusBadRequest, "Database Deletion Error", err.Error())
		return
	}

	h.sessions.RevokeDatabase(canonical)
	if h.controlStore != nil {
		_ = h.controlStore.DeleteProject(context.Background(), canonical)
	}
	h.recordAudit("server_access", "Delete Solution", currentSession(r).Username, canonical, canonical, "success", "")
	w.WriteHeader(http.StatusNoContent)
}

type dataAPIAliasView struct {
	Name     string `json:"name"`
	Database string `json:"database"`
}

// GetServerSettings returns non-secret server configuration, scheduler status,
// connection pool budget, and access paths for the console UI (#200).
func (h *ServerAdminHandler) GetServerSettings(w http.ResponseWriter, r *http.Request) {
	cutoverDone := false
	if h.cutover != nil {
		if retired, err := h.cutover.retired(r.Context()); err == nil {
			cutoverDone = retired
		}
	}

	var dataAPIAliases []dataAPIAliasView
	dataAPIEnabled := false
	dataAPIProduct := fmdapi.DefaultProductName
	if h.runtime.dataAPI != nil {
		dataAPIEnabled = len(h.runtime.dataAPI.Databases) > 0
		if strings.TrimSpace(h.runtime.dataAPI.ProductName) != "" {
			dataAPIProduct = h.runtime.dataAPI.ProductName
		}
		dataAPIAliases = make([]dataAPIAliasView, 0, len(h.runtime.dataAPI.Databases))
		for _, a := range h.runtime.dataAPI.Databases {
			dataAPIAliases = append(dataAPIAliases, dataAPIAliasView{Name: a.Name, Database: a.Database})
		}
	} else {
		dataAPIAliases = []dataAPIAliasView{}
	}

	cors := h.runtime.corsOrigins
	if cors == nil {
		cors = []string{}
	}
	proxies := h.runtime.trustedProxies
	if proxies == nil {
		proxies = []string{}
	}

	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{
		"version":                 h.currentVersion,
		"started_at":              h.startTime.UTC().Format(time.RFC3339),
		"uptime_seconds":          int64(time.Since(h.startTime).Seconds()),
		"time_zone":               TimeZoneName(time.Local),
		"db_engine":               string(h.dbMgr.Engine()),
		"db_open_connections":     h.dbMgr.OpenConnections(),
		"db_connection_limit":     h.dbMgr.ConnectionLimit(),
		"backups_dir":             h.backupsDir,
		"tls_dir":                 h.tlsDirPath(),
		"scheduler_running":       h.scheduler != nil,
		"legacy_cutover_retired":  cutoverDone,
		"access_paths": map[string]any{
			"rest_api": map[string]any{
				"enabled":                        true,
				"session_ttl_seconds":            int64(h.sessions.TTL().Seconds()),
				"custom_channel_secret":          h.runtime.customChannelSecret,
				"allow_public_database_creation": h.runtime.allowPublicDatabaseCreation,
			},
			"web_client": map[string]any{
				"enabled":              true,
				"cors_allowed_origins": cors,
				"trusted_proxies":      proxies,
			},
			"data_api": map[string]any{
				"enabled":             dataAPIEnabled,
				"product_name":        dataAPIProduct,
				"session_ttl_seconds": int64(h.sessions.DataAPITTL().Seconds()),
				"databases":           dataAPIAliases,
				"env_var":             "FILE4BASE_DATA_API_DATABASES",
			},
			"odata": map[string]any{
				"enabled":   dataAPIEnabled,
				"status":    map[bool]string{true: "active", false: "disabled"}[dataAPIEnabled],
				"databases": dataAPIAliases,
				"env_var":   "FILE4BASE_DATA_API_DATABASES",
			},
		},
	})
}

func (h *ServerAdminHandler) tlsDirPath() string {
	if h.tlsStore == nil {
		return ""
	}
	return h.tlsStore.Dir()
}
