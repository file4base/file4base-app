package main

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/file4base/file4base-app/server/internal/api"
	"github.com/file4base/file4base-app/server/internal/auth"
	"github.com/file4base/file4base-app/server/internal/clientip"
	"github.com/file4base/file4base-app/server/internal/control"
	"github.com/file4base/file4base-app/server/internal/data"
	"github.com/file4base/file4base-app/server/internal/dbal"
	"github.com/file4base/file4base-app/server/internal/dbal/postgres"
	"github.com/file4base/file4base-app/server/internal/dbal/sqlite"
	"github.com/file4base/file4base-app/server/internal/fmdapi"
	"github.com/file4base/file4base-app/server/internal/localca"
	"github.com/file4base/file4base-app/server/internal/telemetry"
	"github.com/file4base/file4base-app/server/internal/transfer"
	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
)

const AppVersion = "0.25.0"

func init() {
	dbal.RegisterDialect(dbal.EnginePostgres, func() dbal.Dialect { return postgres.New() })
	dbal.RegisterDialect(dbal.EngineSQLite, func() dbal.Dialect { return sqlite.New() })
}

// corsMiddleware answers CORS preflights and tags responses for the allowed
// origins. Sessions travel in the Authorization header (never in cookies), so
// a browser cannot attach a user's credentials to a cross-site request on its
// own; the allow-list still limits which web origins may call the API at all.
// An empty list (the default) sends no CORS header, so only same-origin pages
// (the bundled Web Client, which reaches the API through its own Nginx) can
// read responses; an entry that is exactly "*" accepts any origin. main
// passes the list through parseCORSOrigins first.
func corsMiddleware(allowed []string) func(http.Handler) http.Handler {
	allowAny := false
	origins := make(map[string]struct{}, len(allowed))
	for _, o := range allowed {
		o = strings.TrimSpace(o)
		if o == "*" {
			allowAny = true
			continue
		}
		if o = strings.TrimRight(o, "/"); o != "" {
			origins[strings.ToLower(o)] = struct{}{}
		}
	}
	// With a specific list the answer depends on Origin, so every response
	// says so; a cache then never serves one origin's answer to another.
	varyOrigin := !allowAny && len(origins) > 0

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// The FileMaker Data API answers as FileMaker Server does, which
			// sends no CORS headers and refuses OPTIONS.
			if fmdapi.IsPath(r.URL.Path) {
				next.ServeHTTP(w, r)
				return
			}
			origin := r.Header.Get("Origin")
			_, listed := origins[strings.ToLower(strings.TrimRight(origin, "/"))]

			if varyOrigin {
				w.Header().Add("Vary", "Origin")
			}
			switch {
			case allowAny:
				w.Header().Set("Access-Control-Allow-Origin", "*")
			case listed:
				w.Header().Set("Access-Control-Allow-Origin", origin)
			}

			if allowAny || listed {
				w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS, HEAD, PATCH")
				w.Header().Set("Access-Control-Allow-Headers", "Accept, Authorization, Content-Type, X-CSRF-Token, X-Requested-With, X-Database-Name, X-File4Base-Encrypted, X-File4Base-Entry, X-File4Base-Validation, Accept-Encryption, traceparent, tracestate, X-Trace-ID")
				w.Header().Set("Access-Control-Expose-Headers", "Link, Content-Length, Content-Disposition, X-File4Base-Encrypted, X-Original-Content-Type, traceparent, X-Trace-ID, Deprecation, Sunset, Retry-After")
				w.Header().Set("Access-Control-Max-Age", "300")
			}

			if r.Method == http.MethodOptions {
				w.WriteHeader(http.StatusNoContent)
				return
			}

			next.ServeHTTP(w, r)
		})
	}
}

// publicDatabaseCreation reads ALLOW_PUBLIC_DATABASE_CREATION. It is off
// unless set: anyone who can reach the server would otherwise be able to
// create a database and become its owner (#202).
func publicDatabaseCreation() bool {
	return envBool("ALLOW_PUBLIC_DATABASE_CREATION", false)
}

// publicCreationNotice is the startup line that says who can create
// databases, and how a new server gets its first solution.
func publicCreationNotice(allow bool) string {
	if allow {
		return "Warning: ALLOW_PUBLIC_DATABASE_CREATION=true: anyone who can reach this server can create a database and become its owner. A new server does not need it for its first solution (README, \"First solution\"): remove the setting unless that is intended."
	}
	return "Database creation requires an owner session (ALLOW_PUBLIC_DATABASE_CREATION is off). A new server gets its first solution with the setup code of the database FILE4BASE_SUPER_OWNER names; see README, \"First solution\"."
}

// parseCORSOrigins reads a CORS_ALLOWED_ORIGINS value. It keeps an exact
// "*" and the web origins, drops every other entry, and returns the startup
// lines that describe the result (a warning for "*" and for each dropped
// entry). Empty means no cross-origin browser access (#202).
func parseCORSOrigins(raw string) (allowed []string, notices []string) {
	for _, o := range splitList(raw) {
		switch {
		case o == "*":
			notices = append(notices, "Warning: CORS_ALLOWED_ORIGINS contains *: every web site may call this API from a browser. List the origins that need it instead (scheme://host:port).")
			allowed = append(allowed, o)
		case webOrigin(o) != "":
			allowed = append(allowed, webOrigin(o))
		default:
			notices = append(notices, fmt.Sprintf("Warning: ignoring CORS_ALLOWED_ORIGINS entry %q: it is not a web origin (scheme://host[:port], no path).", o))
		}
	}
	if len(allowed) == 0 {
		return nil, append(notices, "CORS: no cross-origin browser access (CORS_ALLOWED_ORIGINS lists no origin). The bundled Web Client calls the API on its own origin and needs none.")
	}
	return allowed, append(notices, fmt.Sprintf("CORS: cross-origin browser access allowed for %s", strings.Join(allowed, ", ")))
}

// webOrigin returns s as a browser writes it in an Origin header
// (scheme://host[:port], lower case, no default port), or "" when s is not
// a web origin: http or https, a host, a valid port, and at most a single
// trailing "/".
func webOrigin(s string) string {
	if strings.ContainsAny(s, "?#*") {
		return ""
	}
	u, err := url.Parse(s)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" ||
		u.User != nil || (u.Path != "" && u.Path != "/") {
		return ""
	}
	host := strings.ToLower(u.Host)
	if port := u.Port(); port != "" {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 {
			return ""
		}
		if (u.Scheme == "http" && n == 80) || (u.Scheme == "https" && n == 443) {
			host = strings.TrimSuffix(host, ":"+port)
		}
	}
	return u.Scheme + "://" + host
}

// dataAPIConfig reads the FileMaker Data API settings. The Data API is off
// unless FILE4BASE_DATA_API_DATABASES lists the databases it serves.
func dataAPIConfig() *fmdapi.Config {
	raw := os.Getenv("FILE4BASE_DATA_API_DATABASES")
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	databases, err := fmdapi.ParseDatabaseAliases(raw)
	if err != nil {
		log.Printf("Warning: FILE4BASE_DATA_API_DATABASES: %v; the FileMaker Data API is off", err)
		return nil
	}
	log.Printf("FileMaker Data API serving %d database(s) at /fmi/data", len(databases))
	return &fmdapi.Config{
		Databases:        databases,
		ProductName:      strings.TrimSpace(os.Getenv("FILE4BASE_DATA_API_PRODUCT_NAME")),
		ProductVersion:   strings.TrimSpace(os.Getenv("FILE4BASE_DATA_API_PRODUCT_VERSION")),
		ProductBuildDate: strings.TrimSpace(os.Getenv("FILE4BASE_DATA_API_PRODUCT_BUILD_DATE")),
	}
}

// envBool reads a boolean environment variable, falling back to def when unset or invalid.
func envBool(name string, def bool) bool {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return def
	}
	val, err := strconv.ParseBool(raw)
	if err != nil {
		log.Printf("Warning: ignoring invalid boolean %s=%q", name, raw)
		return def
	}
	return val
}

// splitList splits a comma-separated environment value into trimmed,
// non-empty entries. An empty or blank value yields a nil slice.
func splitList(raw string) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// envInt reads a positive whole-number environment variable.
func envInt(name string, def int) int {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return def
	}
	val, err := strconv.Atoi(raw)
	if err != nil || val <= 0 {
		log.Printf("Warning: ignoring invalid number %s=%q", name, raw)
		return def
	}
	return val
}

// envDuration reads a duration environment variable (e.g. "12h", "30m").
func envDuration(name string, def time.Duration) time.Duration {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return def
	}
	val, err := time.ParseDuration(raw)
	if err != nil || val <= 0 {
		log.Printf("Warning: ignoring invalid duration %s=%q", name, raw)
		return def
	}
	return val
}

// envBytes reads a size environment variable: a byte count, optionally with
// a KiB, MiB or GiB suffix (e.g. "2GiB", "512MiB").
func envBytes(name string, def int64) int64 {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return def
	}
	val, err := api.ParseByteSize(raw)
	if err != nil {
		log.Printf("Warning: ignoring invalid size %s=%q: %v", name, raw, err)
		return def
	}
	return val
}

func main() {
	if runEngineTool(os.Args[1:]) || runSQLiteTool(os.Args[1:]) {
		return
	}
	// The host's recovery commands (reset-password, create-admin) run and
	// exit without starting the server.
	if isAdminCommand(os.Args[1:]) {
		mainAdminCommand(os.Args[1:])
	}

	engineStr, err := resolveEngine()
	if err != nil {
		log.Fatal(err)
	}

	engineType, err := dbal.ParseEngineType(engineStr)
	if err != nil {
		log.Fatalf("Invalid DB_ENGINE: %v", err)
	}

	// There is no built-in DSN: it would carry a known password (#202).
	dbal.AllowUnsafeSQLiteStorage = envBool("SQLITE_ALLOW_UNSAFE_STORAGE", false)
	dsn := strings.TrimSpace(os.Getenv("DATABASE_URL"))
	if engineType == dbal.EngineSQLite {
		// DATABASE_URL is the data directory, one file per solution database.
		if dsn == "" {
			dsn = "./data/solutions"
		}
		dbal.SetSQLiteBusyTimeout(envDuration("SQLITE_BUSY_TIMEOUT", dbal.DefaultSQLiteBusyTimeout))
		dbal.SetSQLiteWriterWait(envDuration("SQLITE_WRITER_WAIT", dbal.DefaultSQLiteWriterWait))
		dir, err := dbal.SQLiteDataDir(dsn)
		if err != nil {
			log.Fatalf("Invalid DATABASE_URL: %v", err)
		}
		if err := os.MkdirAll(dir, 0o700); err != nil {
			log.Fatalf("Failed creating the SQLite data directory: %v", err)
		}
		if err := dbal.CheckSQLiteStorage(dir); err != nil {
			log.Fatalf("Refusing the SQLite data directory: %v", err)
		}
		log.Printf("SQLite solution databases in %s (writer wait %s, busy timeout %s)", dir, dbal.SQLiteWriterWait(), dbal.SQLiteBusyTimeout())
	} else if dsn == "" {
		log.Fatal("DATABASE_URL is not set. Set it to the engine's administrative database, e.g. postgres://file4base:<password>@localhost:5432/postgres?sslmode=disable (docker compose sets it from POSTGRES_PASSWORD in .env).")
	}

	port := os.Getenv("SERVER_PORT")
	if port == "" {
		port = ":8080"
	}

	log.Printf("Starting File4Base Server v%s [Engine: %s, Port: %s]", AppVersion, engineType, port)

	// Initialize MultiDatabaseManager
	dbMgr, err := dbal.NewMultiDatabaseManager(engineType, dsn)
	if err != nil {
		log.Fatalf("Failed initializing multi-database manager: %v", err)
	}
	defer dbMgr.Close()

	maxTotalConns := envInt("FILE4BASE_DB_MAX_OPEN_CONNS", 0)
	maxPerDBConns := envInt("FILE4BASE_DB_MAX_OPEN_PER_DB", 0)
	if (maxTotalConns > 0 || maxPerDBConns > 0) && engineType == dbal.EngineSQLite {
		log.Printf("FILE4BASE_DB_MAX_OPEN_CONNS and FILE4BASE_DB_MAX_OPEN_PER_DB are ignored on SQLite: its connections are files, not server connections")
	} else if maxTotalConns > 0 || maxPerDBConns > 0 {
		dbMgr.SetPoolConfig(dbal.PoolConfig{
			MaxTotalOpen:       maxTotalConns,
			MaxOpenPerDatabase: maxPerDBConns,
		})
		log.Printf("Configured DB connection pool limits (server max open: %d, per-DB max open: %d)",
			dbMgr.ConnectionLimit(), max(maxPerDBConns, dbal.DefaultMaxOpenConnsPerDatabase))
	}

	// Initialize embedded SQLite Control Store for project-to-database mapping,
	// project options, and user table/layout permissions.
	controlDBPath := strings.TrimSpace(os.Getenv("CONTROL_DB_PATH"))
	if controlDBPath == "" {
		controlDBPath = "./data/file4base_control.db"
	}
	if file, create, err := control.FilePath(controlDBPath); err != nil {
		log.Fatalf("Invalid CONTROL_DB_PATH %q: %v", controlDBPath, err)
	} else if file != "" {
		dir := filepath.Dir(file)
		if create {
			if err := os.MkdirAll(dir, 0o700); err != nil {
				log.Fatalf("Failed creating the SQLite control store directory: %v", err)
			}
		}
		if err := dbal.CheckSQLiteStorage(dir); err != nil {
			log.Fatalf("Refusing the SQLite control store directory: %v", err)
		}
	}
	controlStore, controlPersistent, err := openControlStore(controlDBPath)
	if err != nil {
		log.Fatalf("Failed opening the control store at %s: %v. It holds the server's accounts, grants and schedules, "+
			"so the server does not start without it; check the volume behind CONTROL_DB_PATH (CONTROL_DB_PATH=:memory: runs with a throwaway one, for tests)", controlDBPath, err)
	}
	if controlPersistent {
		log.Printf("SQLite control store ready at %s", controlDBPath)
	} else {
		log.Printf("Warning: CONTROL_DB_PATH=:memory:: the control store is held in memory, and every server account, grant and schedule is lost when the server stops")
	}
	defer controlStore.Close()
	if controlPersistent && engineType != dbal.EngineSQLite {
		importCtx, cancelImport := context.WithTimeout(context.Background(), 2*time.Minute)
		err := importControlDatabase(importCtx, dbMgr, controlStore, os.Getenv("FILE4BASE_CONTROL_REIMPORT") == "1")
		cancelImport()
		if err != nil {
			log.Fatalf("Failed carrying over the control store of 0.23.0/0.24.0 (database %s): %v. "+
				"The server does not start without it: its accounts, grants and schedules would be lost", dbal.ControlDatabaseName, err)
		}
	}

	// Session store: every signed-in client holds a bearer token bound to
	// exactly one database. There is no server-wide "active database".
	sessions := auth.NewStore(envDuration("SESSION_TTL", auth.DefaultSessionTTL))
	sessions.SetDataAPITTL(envDuration("FILE4BASE_DATA_API_SESSION_TTL", auth.DefaultDataAPISessionTTL))
	dataAPI := dataAPIConfig()

	// A find, sort or summary on an unstored calculation computes it for
	// every candidate record (#149); past these it is refused.
	data.SetUnstoredFindLimits(data.UnstoredFindLimits{
		Records:  envInt("FILE4BASE_UNSTORED_FIND_MAX_RECORDS", data.DefaultUnstoredFindLimits.Records),
		Duration: envDuration("FILE4BASE_UNSTORED_FIND_TIMEOUT", data.DefaultUnstoredFindLimits.Duration),
		Bytes:    int(envBytes("FILE4BASE_UNSTORED_FIND_MAX_BYTES", int64(data.DefaultUnstoredFindLimits.Bytes))),
	})

	// Secure defaults (#202): no cross-origin browser access unless origins
	// are listed, and no database creation without an owner session.
	corsOrigins, corsLines := parseCORSOrigins(os.Getenv("CORS_ALLOWED_ORIGINS"))
	for _, line := range corsLines {
		log.Println(line)
	}
	allowPublicCreate := publicDatabaseCreation()
	log.Println(publicCreationNotice(allowPublicCreate))
	if adminDB := strings.TrimSpace(os.Getenv("FILE4BASE_ADMIN_DATABASE")); adminDB != "" {
		log.Printf("Deprecated: FILE4BASE_ADMIN_DATABASE=%s makes the owners of one solution's database the server administrators. It keeps working for now; it will be replaced by server accounts (#185) and removed then.", adminDB)
	}

	// FileMaker migrations upload a native database copy of up to several
	// hundred megabytes and may run for minutes (#126).
	maxMigrationUpload := envBytes("MIGRATION_MAX_UPLOAD_BYTES", api.DefaultMaxMigrationUploadBytes)
	migrationTimeout := envDuration("MIGRATION_REQUEST_TIMEOUT", api.DefaultMigrationRequestTimeout)
	migrationUploadDir := strings.TrimSpace(os.Getenv("MIGRATION_UPLOAD_DIR"))

	// Reverse proxies whose X-Forwarded-For / X-Real-IP may be trusted when
	// recording a caller's address (audit log, session metadata, login
	// throttle). Empty means no proxy is trusted and the direct TCP peer is
	// used, so a client cannot forge the address attributed to it.
	trustedProxies, tpErr := clientip.ParseTrustedProxies(os.Getenv("FILE4BASE_TRUSTED_PROXIES"))
	if tpErr != nil {
		log.Printf("Warning: FILE4BASE_TRUSTED_PROXIES: %v", tpErr)
	}
	ipResolver := clientip.NewResolver(trustedProxies)
	if len(trustedProxies) > 0 {
		log.Printf("Trusting X-Forwarded-For / X-Real-IP from %d configured proxy network(s)", len(trustedProxies))
	}

	// Cloud-Native Lifecycle State Flags
	var isReady atomic.Bool
	var isStarted atomic.Bool
	isReady.Store(true)

	// Wait for the database engine to accept connections. The administrative
	// database is only used for server-level operations (listing, creating and
	// dropping databases); the sys_* catalog lives in each solution database.
	go func() {
		for i := 0; i < 60; i++ {
			ctxInit, cancelInit := context.WithTimeout(context.Background(), 2*time.Second)
			err := dbMgr.Ping(ctxInit)
			cancelInit()
			if err == nil {
				if engineType == dbal.EngineSQLite {
					log.Printf("SQLite data directory ready")
				} else {
					log.Printf("Database engine reachable through administrative database: %s", dbMgr.DefaultDatabase())
				}
				isStarted.Store(true)
				return
			}
			time.Sleep(1 * time.Second)
		}
		log.Println("Warning: database engine did not become reachable during startup")
	}()

	// The middlewares every request goes through. They wrap the handler
	// api.Mount returns rather than being chi middlewares, so that the
	// requests the Data API answers in front of the router (methods chi does
	// not know) go through them too.
	middlewares := chi.Chain(
		corsMiddleware(corsOrigins),
		telemetry.Middleware("file4base-api", AppVersion, ipResolver.ClientIP),
		// Note: chi's middleware.RealIP is deliberately not used. It overwrites
		// RemoteAddr from client-supplied X-Forwarded-For / X-Real-IP headers
		// unconditionally; the client address is instead resolved per request
		// through the trusted-proxy aware resolver (ipResolver / FILE4BASE_TRUSTED_PROXIES).
		middleware.Recoverer,
		// Every request is bounded to 60 seconds, except the FileMaker migration
		// routes (upload/import of a whole database, #126) and the WebSocket
		// realtime stream (#300).
		func() func(http.Handler) http.Handler {
			longTimeouts := api.MigrationTimeouts(migrationTimeout)
			longTimeouts["/api/v1/realtime"] = 0
			return api.RequestTimeout(60*time.Second, longTimeouts)
		}(),
	)
	r := chi.NewRouter()

	// Cloud-Native Probes & Diagnostic Health (/healthz, /healthz/liveness, /healthz/readiness, etc.)
	healthHandler := api.NewHealthHandler(dbMgr, AppVersion, &isReady, &isStarted)
	healthHandler.RegisterRoutes(r)

	// Server discovery manifest (/.well-known/file4base.json)
	publicURL, pubErr := api.ParsePublicURL(os.Getenv("FILE4BASE_PUBLIC_URL"))
	if pubErr != nil {
		log.Printf("Warning: ignoring invalid FILE4BASE_PUBLIC_URL: %v", pubErr)
	}
	discoveryHandler := api.NewDiscoveryHandler(api.DiscoveryConfig{
		PublicURL:  publicURL,
		ServerName: os.Getenv("FILE4BASE_DISCOVERY_NAME"),
		Version:    AppVersion,
		IPResolver: ipResolver,
	})
	discoveryHandler.RegisterRoutes(r)

	// Swagger UI & OpenAPI Specification (/swagger/, /swagger/openapi.json, /openapi.json, /docs)
	if swaggerHandler, err := api.NewSwaggerHandler(); err == nil {
		swaggerHandler.RegisterRoutes(r)
		log.Println("Swagger UI mounted at /swagger/ and OpenAPI spec at /swagger/openapi.json")
	} else {
		log.Printf("Warning: failed to initialize SwaggerHandler: %v", err)
	}

	// The payload-encryption channel falls back to a built-in default key when
	// no secret is configured. That default is public (it is in the source), so
	// it offers no confidentiality on its own — transport security then rests on
	// TLS. Warn so the fallback is never silent on a real deployment.
	channelSecret := strings.TrimSpace(os.Getenv("FILE4BASE_CHANNEL_SECRET"))
	if channelSecret == "" {
		log.Println("Warning: FILE4BASE_CHANNEL_SECRET is not set; the payload-encryption channel uses a built-in default key that provides no confidentiality on its own. Set FILE4BASE_CHANNEL_SECRET and serve over TLS on any non-local deployment.")
	}

	// API domain routes: public sign-in/database selector, and the protected
	// routes that run against the database of the caller's session.
	// The local certificate authority and the leaf it signs are persisted
	// here; FILE4BASE_TLS_CA_KEY_DIR isolates ca.key from the shared TLS volume
	// mounted read-only by Nginx.
	tlsStore := localca.DefaultStore()

	// Server schedules (#188, #204): backups and maintenance, run by one
	// goroutine of the process holding the scheduler lease in the control
	// store; another process over the same store waits to take it over.
	// FILE4BASE_SERVER_SCHEDULER=false keeps a process from ever running
	// them.
	var serverSchedules *api.ScheduleOptions
	serverSchedulesCtx, stopServerSchedules := context.WithCancel(context.Background())
	defer stopServerSchedules()
	serverSchedulesDone := make(chan struct{})
	switch {
	case !controlPersistent:
		close(serverSchedulesDone)
		log.Println("Server schedules disabled: the control store is in memory, so schedules and their history would be lost at the next start")
	case envBool("FILE4BASE_SERVER_SCHEDULER", true):
		serverSchedules = &api.ScheduleOptions{
			Context: serverSchedulesCtx, Stopped: serverSchedulesDone,
			RunTimeout:  envDuration("FILE4BASE_SERVER_SCHEDULE_TIMEOUT", api.DefaultScheduleRunTimeout),
			LockTimeout: envDuration("FILE4BASE_SERVER_SCHEDULE_LOCK_TIMEOUT", api.DefaultScheduleLockTimeout),
		}
		log.Printf("Server schedules enabled (time zone %s; each run bounded to %s)",
			api.TimeZoneName(time.Local), serverSchedules.RunTimeout)
	default:
		close(serverSchedulesDone)
		log.Println("Server schedules disabled (FILE4BASE_SERVER_SCHEDULER=false): backup and maintenance schedules do not run in this process")
	}

	handler := api.Mount(r, dbMgr, sessions, api.Options{
		AllowPublicDatabaseCreation: allowPublicCreate,
		ControlStore:                controlStore,
		ChannelSecret:               channelSecret,
		Version:                     AppVersion,
		AdminDatabase:               os.Getenv("FILE4BASE_ADMIN_DATABASE"),
		SuperOwnerSeed:              splitList(os.Getenv("FILE4BASE_SUPER_OWNER")),
		SetupCode:                   os.Getenv("FILE4BASE_SETUP_CODE"),
		TrustedProxies:              trustedProxies,
		TLSDir:                      tlsStore.Dir(),
		MaxMigrationUploadBytes:     maxMigrationUpload,
		MigrationUploadDir:          migrationUploadDir,
		CORSOrigins:                 corsOrigins,
		DataAPI:                     dataAPI,
		Schedules:                   serverSchedules,
	})

	srv := &http.Server{
		Addr:              port,
		Handler:           middlewares.Handler(handler),
		ReadHeaderTimeout: 10 * time.Second,
	}

	tlsEnabled := envBool("TLS_ENABLED", false)
	tlsCert := strings.TrimSpace(os.Getenv("TLS_CERT_FILE"))
	tlsKey := strings.TrimSpace(os.Getenv("TLS_KEY_FILE"))

	go func() {
		if tlsEnabled || (tlsCert != "" && tlsKey != "") {
			if tlsCert != "" && tlsKey != "" {
				log.Printf("Starting HTTPS listener with certificate %s", tlsCert)
				if err := srv.ListenAndServeTLS(tlsCert, tlsKey); err != nil && err != http.ErrServerClosed {
					log.Fatalf("Server ListenAndServeTLS error: %v", err)
				}
				return
			}
			// No explicit files: serve the persisted certificate the local
			// authority signed, the same one Server Tools reports and
			// exports. Only a first start on an empty volume creates it.
			mat, err := tlsStore.Ensure(localca.SubjectFromEnv())
			if err != nil {
				log.Fatalf("Failed preparing the File4Base Local CA in %s: %v", tlsStore.Dir(), err)
			}
			log.Printf("Starting HTTPS listener with the certificate issued by the File4Base Local CA (%s)", mat.CertPath)
			if err := srv.ListenAndServeTLS(mat.CertPath, mat.KeyPath); err != nil && err != http.ErrServerClosed {
				log.Fatalf("Server ListenAndServeTLS error: %v", err)
			}
			return
		}
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("Server ListenAndServe error: %v", err)
		}
	}()

	log.Println("Server is ready and listening for requests.")

	// Scheduled transfers (#108). Each due schedule is claimed in its
	// solution's catalog before it runs, so several server processes over the
	// same databases never run the same occurrence twice; one process can
	// still be told not to run any with FILE4BASE_TRANSFER_SCHEDULER=false.
	schedulerCtx, stopScheduler := context.WithCancel(context.Background())
	schedulerDone := make(chan struct{})
	if envBool("FILE4BASE_TRANSFER_SCHEDULER", true) {
		scheduler := transfer.NewScheduler(dbMgr)
		go func() {
			defer close(schedulerDone)
			scheduler.Run(schedulerCtx)
		}()
		log.Printf("Transfer scheduler running (every %s)", scheduler.Interval)
	} else {
		close(schedulerDone)
		log.Println("Transfer scheduler disabled (FILE4BASE_TRANSFER_SCHEDULER=false): scheduled transfers do not run in this process")
	}

	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	sig := <-quit

	log.Printf("Received signal %v: initiating graceful shutdown...", sig)

	// 1. Immediately fail readiness probe so orchestrator / load balancer stops routing traffic
	isReady.Store(false)

	// 2. Short drain buffer for reverse-proxies (Nginx/Envoy) to discover unready state
	time.Sleep(1 * time.Second)

	// 3. Gracefully shutdown HTTP server with timeout
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	if err := srv.Shutdown(ctx); err != nil {
		log.Printf("Server forced shutdown with error: %v", err)
	}

	// 4. Stop starting scheduled transfers and let the running ones finish
	// their transaction, within the same shutdown deadline. A server
	// schedule running now is stopped and its run recorded as failed.
	stopServerSchedules()
	stopScheduler()
	select {
	case <-schedulerDone:
	case <-ctx.Done():
		log.Println("Warning: shutdown deadline reached while a scheduled transfer was still running")
	}
	select {
	case <-serverSchedulesDone:
	case <-ctx.Done():
		log.Println("Warning: shutdown deadline reached while a server schedule was still running")
	}

	// 5. Close database pool connections
	dbMgr.Close()
	log.Println("Server and database connections exited cleanly.")
}
