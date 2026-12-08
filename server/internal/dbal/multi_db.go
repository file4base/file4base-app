package dbal

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

var validDatabaseName = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_]*$`)

// ControlDatabaseName is the engine database in which 0.23.0 kept the
// server's control store on PostgreSQL and MariaDB. The control store is an
// embedded SQLite file again (#296), but an install upgraded from 0.23.0 may
// still have that database: it stays protected, so it never shows up, opens
// or is dropped as a solution.
const ControlDatabaseName = "file4base_control"

// ErrDatabaseExists is returned by CreateDatabase when the database is already present.
var ErrDatabaseExists = errors.New("database already exists")

// Per-database connection pool limits. Replaced defaults live in pool_budget.go;
// these constants are preserved here as thin aliases for clarity.
const (
	maxOpenConnsPerDatabase = DefaultMaxOpenConnsPerDatabase
	maxIdleConnsPerDatabase = DefaultMaxIdleConnsPerDatabase
	connMaxIdleTime         = DefaultConnMaxIdleTime
	// A SQLite write waiting for its turn holds its connection (the turn
	// is taken when a transaction begins), so a database's pool must have
	// room for its waiting writers and its readers: SQLite connections are
	// file handles, cheap to keep, and they count against no server limit.
	maxOpenSQLiteConnsPerDatabase = 128
)

// protectedDatabases are engine-internal databases that must never be used as
// a File4Base solution database nor dropped through the API.
var protectedDatabases = map[string]struct{}{
	"postgres":           {},
	"template0":          {},
	"template1":          {},
	"mysql":              {},
	"information_schema": {},
	"performance_schema": {},
	"sys":                {},
	ControlDatabaseName:  {},
}

// IsProtectedDatabase reports whether name is an engine-internal database.
func IsProtectedDatabase(name string) bool {
	_, ok := protectedDatabases[strings.ToLower(strings.TrimSpace(name))]
	return ok
}

// IsValidDatabaseName reports whether name is a syntactically safe database identifier.
func IsValidDatabaseName(name string) bool {
	return validDatabaseName.MatchString(name)
}

type connectCall struct {
	done   chan struct{}
	driver DatabaseDriver
	err    error
}

// MultiDatabaseManager manages connection pools across multiple databases on a server.
//
// The manager is stateless with respect to callers: it has a fixed default
// (administrative) database taken from the base DSN, used for server-level
// operations such as listing, creating and dropping databases. Which solution
// database a request works on is decided per request by the API layer (see
// WithDriver), never by mutating the manager.
type MultiDatabaseManager struct {
	mu            sync.RWMutex
	baseEngine    EngineType
	baseDSN       string
	defaultDBName string
	drivers       map[string]*managedPool
	inFlight      map[string]*connectCall
	dsn           dsnTemplate
	onClose       []func()
	budget        *connBudget
	poolCfg       PoolConfig
	autoSizeLimit bool
	probeOnce     sync.Once
	// files holds, per SQLite database name being opened, created or
	// dropped, the turn of its file, taken before mu (never the other way
	// round), so a slow file operation holds up that database only. A turn
	// no one holds or waits for is removed.
	filesMu sync.Mutex
	files   map[string]*fileTurn
}

type fileTurn struct {
	sync.Mutex
	users int
}

// lockFile takes the turn of a SQLite database's file (see files).
func (m *MultiDatabaseManager) lockFile(dbName string) func() {
	m.filesMu.Lock()
	if m.files == nil {
		m.files = map[string]*fileTurn{}
	}
	turn := m.files[dbName]
	if turn == nil {
		turn = &fileTurn{}
		m.files[dbName] = turn
	}
	turn.users++
	m.filesMu.Unlock()
	turn.Lock()
	return func() {
		turn.Unlock()
		m.filesMu.Lock()
		if turn.users--; turn.users == 0 {
			delete(m.files, dbName)
		}
		m.filesMu.Unlock()
	}
}

// NewMultiDatabaseManager initializes a MultiDatabaseManager with a base DSN
func NewMultiDatabaseManager(engine EngineType, baseDSN string) (*MultiDatabaseManager, error) {
	parsed, err := parseDSN(engine, baseDSN)
	if err != nil {
		return nil, err
	}

	// The administrative database carries server-level operations (listing,
	// creating and dropping databases). It is an engine-internal database, so
	// it can never be used as a solution database nor dropped.
	initialDB := parsed.database()
	if initialDB == "" && engine != EngineSQLite {
		initialDB = defaultAdminDatabase(engine)
	}

	return &MultiDatabaseManager{
		baseEngine:    engine,
		baseDSN:       baseDSN,
		defaultDBName: initialDB,
		drivers:       make(map[string]*managedPool),
		inFlight:      make(map[string]*connectCall),
		dsn:           parsed,
		budget:        newConnBudget(defaultFallbackTotalOpenConns, DefaultAcquireTimeout),
		poolCfg:       PoolConfig{}.withDefaults(),
		autoSizeLimit: engine != EngineSQLite,
	}, nil
}

// defaultAdminDatabase is the administrative database of an engine, used when
// the base DSN names none.
func defaultAdminDatabase(engine EngineType) string {
	if engine == EngineMariaDB {
		return "mysql"
	}
	return "postgres"
}

// BuildDSN constructs a connection string for a specific database name
func (m *MultiDatabaseManager) BuildDSN(dbName string) string {
	m.mu.RLock()
	defer m.mu.RUnlock()

	return m.buildDSNLocked(dbName)
}

// DefaultDatabase returns the administrative database named in the base DSN.
// It never changes for the lifetime of the manager.
func (m *MultiDatabaseManager) DefaultDatabase() string {
	return m.defaultDBName
}

// Engine returns the database engine this manager talks to.
func (m *MultiDatabaseManager) Engine() EngineType {
	return m.baseEngine
}

// sqliteDir is the data directory of a SQLite manager, nil on a server.
func (m *MultiDatabaseManager) sqliteDir() *sqliteDir {
	dir, _ := m.dsn.(*sqliteDir)
	return dir
}

// Dialect returns the dialect of the default (administrative) database engine
func (m *MultiDatabaseManager) Dialect() Dialect {
	active := m.defaultDBName
	if m.sqliteDir() != nil {
		d, _ := NewDialect(m.baseEngine)
		return d
	}

	driver, _ := m.GetDriver(context.Background(), active)
	if driver != nil {
		return driver.Dialect()
	}
	d, _ := NewDialect(m.baseEngine)
	return d
}

// DB returns the *sql.DB connection pool of the default (administrative) database
// SQLite has no administrative database, so it is nil there.
func (m *MultiDatabaseManager) DB() *sql.DB {
	active := m.defaultDBName
	if m.sqliteDir() != nil {
		return nil
	}

	driver, err := m.GetDriver(context.Background(), active)
	if err != nil {
		return nil
	}
	return driver.DB()
}

// Ping checks connectivity to the default (administrative) database
// On SQLite it checks the data directory instead (see checkSQLiteDir).
func (m *MultiDatabaseManager) Ping(ctx context.Context) error {
	active := m.defaultDBName
	if dir := m.sqliteDir(); dir != nil {
		return checkSQLiteDir(dir.dir)
	}

	driver, err := m.GetDriver(ctx, active)
	if err != nil {
		return err
	}
	return driver.Ping(ctx)
}

// SetPoolConfig overrides the server-wide and per-database pool sizing.
// Passing MaxTotalOpen > 0 disables automatic sizing from engine max_connections.
func (m *MultiDatabaseManager) SetPoolConfig(cfg PoolConfig) {
	resolved := cfg.withDefaults()
	m.mu.Lock()
	m.poolCfg = resolved
	if cfg.MaxTotalOpen > 0 {
		m.autoSizeLimit = false
		m.budget.setLimit(cfg.MaxTotalOpen)
	}
	m.budget.setAcquireTimeout(resolved.AcquireTimeout)
	pools, maxOpen, maxIdle, idleTime := m.rebalanceSnapshotLocked()
	m.mu.Unlock()
	applyPoolLimits(pools, maxOpen, maxIdle, idleTime)
	if m.budget.openCount() > m.budget.currentLimit() {
		m.evictIdleConnections("")
	}
}

// OpenConnections returns the number of physical connections currently held open
// across all pools managed by this manager.
func (m *MultiDatabaseManager) OpenConnections() int {
	return m.budget.openCount()
}

// ConnectionLimit returns the active server-wide open-connection cap.
func (m *MultiDatabaseManager) ConnectionLimit() int {
	return m.budget.currentLimit()
}

// GetDriver returns or establishes a DatabaseDriver for the specified database
func (m *MultiDatabaseManager) GetDriver(ctx context.Context, dbName string) (DatabaseDriver, error) {
	if dbName == "" {
		dbName = m.defaultDBName
	}
	if m.sqliteDir() != nil {
		if !validDatabaseName.MatchString(dbName) {
			// A name is a file name there: nothing but a valid name may reach it.
			return nil, fmt.Errorf("invalid database name: %q", dbName)
		}
		// Names are lower case, as CreateDatabase and DropDatabase make
		// them: on a case-sensitive file system "Sales" would otherwise be
		// another file than the "sales" a drop removes.
		dbName = strings.ToLower(dbName)
		return m.getSQLiteDriver(ctx, dbName)
	}

	for {
		m.mu.RLock()
		entry := m.drivers[dbName]
		m.mu.RUnlock()

		var broken *managedPool
		if entry != nil {
			entry.touch()
			if err := entry.driver.Ping(ctx); err == nil {
				return entry.driver, nil
			} else if ctxErr := ctx.Err(); ctxErr != nil {
				return nil, ctxErr
			} else if IsTooManyConnections(err) {
				// Shed idle connections from older pools rather than tearing
				// down a cached pool under transient saturation.
				m.evictIdleForce(dbName, 4)
				if retryErr := entry.driver.Ping(ctx); retryErr == nil {
					return entry.driver, nil
				} else if ctxErr := ctx.Err(); ctxErr != nil {
					return nil, ctxErr
				} else {
					return nil, retryErr
				}
			}
			broken = entry
		}

		m.mu.Lock()
		current := m.drivers[dbName]
		if current != nil && current != broken {
			m.mu.Unlock()
			current.touch()
			if err := current.driver.Ping(ctx); err == nil {
				return current.driver, nil
			} else if ctxErr := ctx.Err(); ctxErr != nil {
				return nil, ctxErr
			} else if IsTooManyConnections(err) {
				return nil, err
			}
			broken = current
			m.mu.Lock()
		}

		if call, waiting := m.inFlight[dbName]; waiting {
			m.mu.Unlock()
			select {
			case <-call.done:
				if call.err == nil {
					return call.driver, nil
				}
				if errors.Is(call.err, context.Canceled) && ctx.Err() == nil {
					continue
				}
				return nil, call.err
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}

		call := &connectCall{done: make(chan struct{})}
		m.inFlight[dbName] = call
		if broken != nil && m.drivers[dbName] == broken {
			delete(m.drivers, dbName)
		} else {
			broken = nil
		}
		dsn := m.buildDSNLocked(dbName)
		m.mu.Unlock()

		if broken != nil {
			_ = broken.driver.Close()
		}

		newDriver, err := m.openManagedDriver(ctx, dbName, dsn)

		m.mu.Lock()
		delete(m.inFlight, dbName)
		var (
			pools    []*managedPool
			maxOpen  int
			maxIdle  int
			idleTime time.Duration
			autoSize bool
		)
		if err == nil {
			newEntry := &managedPool{name: dbName, driver: newDriver}
			newEntry.touch()
			m.drivers[dbName] = newEntry
			pools, maxOpen, maxIdle, idleTime = m.rebalanceSnapshotLocked()
			autoSize = m.autoSizeLimit
		}
		call.driver = newDriver
		call.err = err
		close(call.done)
		m.mu.Unlock()

		if err != nil {
			return nil, err
		}

		applyPoolLimits(pools, maxOpen, maxIdle, idleTime)
		if autoSize {
			m.probeOnce.Do(func() {
				m.detectEngineLimit(newDriver)
			})
		}
		return newDriver, nil
	}
}

// getSQLiteDriver returns the pool of a SQLite solution database, opening
// it if need be. Its connections are file handles, not server connections, so
// they go through no connection budget: the pool keeps its own limits.
func (m *MultiDatabaseManager) getSQLiteDriver(ctx context.Context, dbName string) (DatabaseDriver, error) {
	m.mu.RLock()
	entry := m.drivers[dbName]
	m.mu.RUnlock()
	if entry != nil {
		if err := entry.driver.Ping(ctx); err == nil {
			entry.touch()
			return entry.driver, nil
		}
		// A ping cut short by the caller says nothing of the pool.
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}

	// The file's turn keeps others from opening, creating or dropping this
	// database meanwhile; mu is held only while the map is read or written,
	// so a slow opening holds up no other database.
	defer m.lockFile(dbName)()
	m.mu.Lock()
	stale := m.drivers[dbName]
	if stale != nil {
		if err := stale.driver.Ping(ctx); err == nil {
			m.mu.Unlock()
			stale.touch()
			return stale.driver, nil
		}
		if err := ctx.Err(); err != nil {
			m.mu.Unlock()
			return nil, err
		}
		delete(m.drivers, dbName)
	}
	dsn := m.buildDSNLocked(dbName)
	m.mu.Unlock()
	if stale != nil {
		_ = stale.driver.Close()
	}

	newDriver, err := Connect(DriverConfig{EngineType: m.baseEngine, DSN: dsn})
	if err != nil {
		return nil, fmt.Errorf("failed connecting to database %s: %w", dbName, err)
	}
	if err := newDriver.Ping(ctx); err != nil {
		_ = newDriver.Close()
		return nil, fmt.Errorf("ping failed for database %s: %w", dbName, err)
	}
	if pool := newDriver.DB(); pool != nil {
		pool.SetMaxOpenConns(maxOpenSQLiteConnsPerDatabase)
		pool.SetMaxIdleConns(maxIdleConnsPerDatabase)
		pool.SetConnMaxIdleTime(connMaxIdleTime)
	}
	fresh := &managedPool{name: dbName, driver: newDriver}
	fresh.touch()
	m.mu.Lock()
	m.drivers[dbName] = fresh
	m.mu.Unlock()
	return newDriver, nil
}

func (m *MultiDatabaseManager) openManagedConnector(dbName, rawDSN string) (driver.Connector, Dialect, error) {
	baseConn, dialect, err := openBaseConnector(m.baseEngine, rawDSN)
	if err != nil {
		return nil, nil, err
	}
	return &managedConnector{
		dbName:     dbName,
		inner:      baseConn,
		budget:     m.budget,
		evict:      m.evictIdleConnections,
		evictForce: m.evictIdleForce,
		onTouch:    func() { m.touchPool(dbName) },
	}, dialect, nil
}

func (m *MultiDatabaseManager) openManagedDriver(ctx context.Context, dbName, rawDSN string) (DatabaseDriver, error) {
	connector, dialect, err := m.openManagedConnector(dbName, rawDSN)
	if err != nil {
		return nil, fmt.Errorf("failed connecting to database %s: %w", dbName, err)
	}
	sqlDB := sql.OpenDB(connector)
	m.mu.RLock()
	cfg := m.poolCfg
	targetIdle, idleTime := m.idleLimitsLocked(len(m.drivers) + 1)
	m.mu.RUnlock()
	sqlDB.SetMaxOpenConns(min(cfg.MaxOpenPerDatabase, m.budget.currentLimit()))
	sqlDB.SetMaxIdleConns(min(targetIdle, cfg.MaxOpenPerDatabase))
	sqlDB.SetConnMaxIdleTime(idleTime)

	newDriver := NewGenericDriver(dialect, sqlDB)
	if err := newDriver.Ping(ctx); err != nil {
		_ = newDriver.Close()
		return nil, fmt.Errorf("ping failed for database %s: %w", dbName, err)
	}
	return newDriver, nil
}

func (m *MultiDatabaseManager) touchPool(dbName string) {
	m.mu.RLock()
	entry := m.drivers[dbName]
	m.mu.RUnlock()
	if entry != nil {
		entry.touch()
	}
}

func (m *MultiDatabaseManager) detectEngineLimit(driver DatabaseDriver) {
	if driver == nil {
		return
	}
	usable, ok := queryUsableEngineConnections(context.Background(), m.baseEngine, driver.DB())
	if !ok {
		return
	}
	derived := DeriveServerConnectionLimit(usable)
	m.mu.Lock()
	if !m.autoSizeLimit {
		m.mu.Unlock()
		return
	}
	m.budget.setLimit(derived)
	pools, maxOpen, maxIdle, idleTime := m.rebalanceSnapshotLocked()
	m.mu.Unlock()
	applyPoolLimits(pools, maxOpen, maxIdle, idleTime)
	if m.budget.openCount() > m.budget.currentLimit() {
		m.evictIdleConnections("")
	}
}

func (m *MultiDatabaseManager) idleLimitsLocked(poolCount int) (int, time.Duration) {
	totalLimit := m.budget.currentLimit()
	idleBudget := max(2, totalLimit/2)
	targetIdle := m.poolCfg.MaxIdlePerDatabase
	targetIdleTime := m.poolCfg.ConnMaxIdleTime
	if poolCount*targetIdle > idleBudget {
		targetIdle = min(1, targetIdle)
		targetIdleTime = min(targetIdleTime, shortConnMaxIdleTime)
	}
	return targetIdle, targetIdleTime
}

func (m *MultiDatabaseManager) rebalanceSnapshotLocked() ([]*managedPool, int, int, time.Duration) {
	if m.sqliteDir() != nil {
		// SQLite pools keep the limits getSQLiteDriver gives them.
		return nil, 0, 0, 0
	}
	pools := make([]*managedPool, 0, len(m.drivers))
	for _, p := range m.drivers {
		pools = append(pools, p)
	}
	maxOpen := min(m.poolCfg.MaxOpenPerDatabase, m.budget.currentLimit())
	maxIdle, idleTime := m.idleLimitsLocked(len(pools))
	maxIdle = min(maxIdle, maxOpen)
	return pools, maxOpen, maxIdle, idleTime
}

func applyPoolLimits(pools []*managedPool, maxOpen, maxIdle int, idleTime time.Duration) {
	for _, p := range pools {
		db := p.driver.DB()
		if db == nil {
			continue
		}
		p.evictMu.Lock()
		db.SetMaxOpenConns(maxOpen)
		db.SetMaxIdleConns(maxIdle)
		db.SetConnMaxIdleTime(idleTime)
		p.evictMu.Unlock()
	}
}

func (m *MultiDatabaseManager) evictCandidatePools(excludeDB string) ([]*managedPool, int) {
	m.mu.RLock()
	targetIdle, _ := m.idleLimitsLocked(len(m.drivers))
	candidates := make([]*managedPool, 0, len(m.drivers))
	var adminPool *managedPool
	for _, p := range m.drivers {
		if strings.EqualFold(p.name, excludeDB) {
			continue
		}
		if strings.EqualFold(p.name, m.defaultDBName) {
			adminPool = p
			continue
		}
		candidates = append(candidates, p)
	}
	m.mu.RUnlock()

	sort.Slice(candidates, func(i, j int) bool {
		return candidates[i].lastUsed.Load() < candidates[j].lastUsed.Load()
	})
	if adminPool != nil {
		candidates = append(candidates, adminPool)
	}
	return candidates, targetIdle
}

func (m *MultiDatabaseManager) evictIdleConnections(excludeDB string) {
	candidates, targetIdle := m.evictCandidatePools(excludeDB)
	for _, p := range candidates {
		if m.budget.hasFreeSlot() {
			return
		}
		db := p.driver.DB()
		if db == nil || db.Stats().Idle == 0 {
			continue
		}
		p.evictMu.Lock()
		db.SetMaxIdleConns(0)
		db.SetMaxIdleConns(targetIdle)
		p.evictMu.Unlock()
	}
}

func (m *MultiDatabaseManager) evictIdleForce(excludeDB string, maxPools int) {
	candidates, targetIdle := m.evictCandidatePools(excludeDB)
	evicted := 0
	for _, p := range candidates {
		if maxPools > 0 && evicted >= maxPools {
			return
		}
		db := p.driver.DB()
		if db == nil || db.Stats().Idle == 0 {
			continue
		}
		p.evictMu.Lock()
		db.SetMaxIdleConns(0)
		db.SetMaxIdleConns(targetIdle)
		p.evictMu.Unlock()
		evicted++
	}
}

func (m *MultiDatabaseManager) buildDSNLocked(dbName string) string {
	if m.dsn == nil {
		return m.baseDSN
	}
	return m.dsn.forDatabase(dbName)
}

// DriverFor returns the DatabaseDriver of a solution database after validating
// its name. It does not change any shared state: callers keep the returned
// driver for the duration of their request.
func (m *MultiDatabaseManager) DriverFor(ctx context.Context, dbName string) (DatabaseDriver, error) {
	dbName = strings.TrimSpace(dbName)
	if !validDatabaseName.MatchString(dbName) {
		return nil, fmt.Errorf("invalid database name: %s", dbName)
	}
	if IsProtectedDatabase(dbName) {
		return nil, fmt.Errorf("database '%s' is a protected system database", dbName)
	}
	return m.GetDriver(ctx, dbName)
}

// ControlDatabaseExists reports whether the server holds ControlDatabaseName,
// the control store 0.23.0 kept on PostgreSQL and MariaDB. SQLite has none.
func (m *MultiDatabaseManager) ControlDatabaseExists(ctx context.Context) (bool, error) {
	if m.sqliteDir() != nil {
		return false, nil
	}
	driver, err := m.GetDriver(ctx, m.defaultDBName)
	if err != nil {
		return false, fmt.Errorf("unable to connect to database server: %w", err)
	}
	query := `SELECT EXISTS(SELECT 1 FROM information_schema.SCHEMATA WHERE SCHEMA_NAME = ?);`
	if m.baseEngine == EnginePostgres {
		query = `SELECT EXISTS(SELECT 1 FROM pg_database WHERE datname = $1);`
	}
	var exists bool
	if err := driver.DB().QueryRowContext(ctx, query, ControlDatabaseName).Scan(&exists); err != nil {
		return false, fmt.Errorf("failed checking control database existence: %w", err)
	}
	return exists, nil
}

// LookupDatabase finds a solution database by name (case-insensitively) and
// returns its canonical name as stored by the engine.
func (m *MultiDatabaseManager) LookupDatabase(ctx context.Context, dbName string) (string, bool, error) {
	dbName = strings.TrimSpace(dbName)
	if !validDatabaseName.MatchString(dbName) || IsProtectedDatabase(dbName) {
		return "", false, nil
	}
	names, err := m.ListDatabases(ctx)
	if err != nil {
		return "", false, err
	}
	for _, name := range names {
		if name == dbName {
			return name, true, nil
		}
	}
	for _, name := range names {
		if strings.EqualFold(name, dbName) {
			return name, true, nil
		}
	}
	return "", false, nil
}

// ListDatabases returns all non-template databases available on the PostgreSQL server
func (m *MultiDatabaseManager) ListDatabases(ctx context.Context) ([]string, error) {
	if dir := m.sqliteDir(); dir != nil {
		return listSQLiteDatabases(dir.dir)
	}
	driver, err := m.GetDriver(ctx, m.defaultDBName)
	if err != nil {
		return nil, fmt.Errorf("unable to reach database server to list databases: %w", err)
	}

	db := driver.DB()
	var rows *sql.Rows
	if m.baseEngine == EnginePostgres {
		query := `SELECT datname FROM pg_database WHERE datistemplate = false AND datname NOT IN ('postgres', 'template0', 'template1') ORDER BY datname ASC;`
		rows, err = db.QueryContext(ctx, query)
	} else {
		query := `SELECT SCHEMA_NAME FROM information_schema.SCHEMATA WHERE SCHEMA_NAME NOT IN ('information_schema', 'mysql', 'performance_schema', 'sys') ORDER BY SCHEMA_NAME ASC;`
		rows, err = db.QueryContext(ctx, query)
	}

	if err != nil {
		return nil, fmt.Errorf("failed querying databases: %w", err)
	}
	defer rows.Close()

	result := []string{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		if IsProtectedDatabase(name) || !validDatabaseName.MatchString(name) {
			continue
		}
		result = append(result, name)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	return result, nil
}

// CreateDatabase creates a new physical database on the server.
// It returns ErrDatabaseExists when a database with that name is already present.
func (m *MultiDatabaseManager) CreateDatabase(ctx context.Context, dbName string) error {
	dbName = strings.ToLower(strings.TrimSpace(dbName))
	if !validDatabaseName.MatchString(dbName) {
		return fmt.Errorf("invalid database name '%s'; must start with a letter and contain only alphanumeric/underscore characters", dbName)
	}

	if IsProtectedDatabase(dbName) {
		return fmt.Errorf("'%s' is a protected system database name", dbName)
	}

	if dir := m.sqliteDir(); dir != nil {
		if err := checkSQLiteDir(dir.dir); err != nil {
			return err
		}
		// Creating, dropping and opening a file take turns (DropDatabase).
		defer m.lockFile(dbName)()
		return CreateSQLiteDatabase(ctx, dir.forDatabase(dbName))
	}

	// CREATE DATABASE runs through the administrative connection
	driver, err := m.GetDriver(ctx, m.defaultDBName)
	if err != nil {
		return fmt.Errorf("unable to connect to database server: %w", err)
	}

	db := driver.DB()

	// Check if already exists
	var exists bool
	if m.baseEngine == EnginePostgres {
		checkQuery := `SELECT EXISTS(SELECT 1 FROM pg_database WHERE datname = $1);`
		if err := db.QueryRowContext(ctx, checkQuery, dbName).Scan(&exists); err != nil {
			return fmt.Errorf("failed checking database existence: %w", err)
		}
	} else {
		checkQuery := `SELECT EXISTS(SELECT 1 FROM information_schema.SCHEMATA WHERE SCHEMA_NAME = ?);`
		if err := db.QueryRowContext(ctx, checkQuery, dbName).Scan(&exists); err != nil {
			return fmt.Errorf("failed checking database existence: %w", err)
		}
	}

	if exists {
		return ErrDatabaseExists
	}

	// CREATE DATABASE cannot run in a transaction block
	createSQL := fmt.Sprintf(`CREATE DATABASE "%s"`, dbName)
	if m.baseEngine == EngineMariaDB {
		createSQL = fmt.Sprintf("CREATE DATABASE `%s`", dbName)
	}

	if _, err := db.ExecContext(ctx, createSQL); err != nil {
		return fmt.Errorf("failed creating database %s: %w", dbName, err)
	}

	return nil
}

// CheckDroppable answers the error DropDatabase would refuse dbName with
// before touching the server, so a caller can stop before its own cleanup.
func (m *MultiDatabaseManager) CheckDroppable(dbName string) error {
	dbName = strings.ToLower(strings.TrimSpace(dbName))
	if !validDatabaseName.MatchString(dbName) {
		return fmt.Errorf("invalid database name '%s'", dbName)
	}

	if IsProtectedDatabase(dbName) {
		return fmt.Errorf("cannot drop protected system database '%s'", dbName)
	}

	// The administrative database carries the connection used to run DROP DATABASE
	if strings.EqualFold(dbName, m.defaultDBName) {
		return fmt.Errorf("cannot drop '%s': it is the server's administrative database", dbName)
	}
	return nil
}

// DropDatabase terminates existing connections and drops a database on the server
func (m *MultiDatabaseManager) DropDatabase(ctx context.Context, dbName string) error {
	if err := m.CheckDroppable(dbName); err != nil {
		return err
	}
	dbName = strings.ToLower(strings.TrimSpace(dbName))

	if dir := m.sqliteDir(); dir != nil {
		// Like DROP DATABASE IF EXISTS. The file's turn is held until the
		// files are gone, so this manager neither opens the database again
		// nor creates one of the same name meanwhile. A connection still in
		// use (a transaction under way when the pool was closed, or one of
		// another process) keeps the open files of the deleted database
		// until it is closed, never the new database's.
		defer m.lockFile(dbName)()
		m.mu.Lock()
		d, ok := m.drivers[dbName]
		delete(m.drivers, dbName)
		m.mu.Unlock()
		if ok {
			_ = d.driver.Close()
		}
		if err := removeSQLiteFiles(dir.forDatabase(dbName)); err != nil {
			return fmt.Errorf("failed dropping database %s: %w", dbName, err)
		}
		return syncDir(dir.dir)
	}

	// Close driver connection to target db if open in pool
	var dropped []DatabaseDriver
	m.mu.Lock()
	for k, p := range m.drivers {
		if strings.EqualFold(k, dbName) {
			dropped = append(dropped, p.driver)
			delete(m.drivers, k)
		}
	}
	pools, maxOpen, maxIdle, idleTime := m.rebalanceSnapshotLocked()
	m.mu.Unlock()
	for _, d := range dropped {
		_ = d.Close()
	}
	applyPoolLimits(pools, maxOpen, maxIdle, idleTime)

	// Connect through the administrative database to execute DROP DATABASE
	adminDriver, err := m.GetDriver(ctx, m.defaultDBName)
	if err != nil {
		return fmt.Errorf("unable to connect to admin database to drop: %w", err)
	}
	adminDB := adminDriver.DB()

	if m.baseEngine == EnginePostgres {
		// Terminate any active sessions connected to this database
		terminateSQL := `SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = $1 AND pid <> pg_backend_pid();`
		_, _ = adminDB.ExecContext(ctx, terminateSQL, dbName)

		dropSQL := fmt.Sprintf(`DROP DATABASE IF EXISTS "%s";`, dbName)
		if _, err := adminDB.ExecContext(ctx, dropSQL); err != nil {
			return fmt.Errorf("failed dropping database %s: %w", dbName, err)
		}
	} else {
		dropSQL := fmt.Sprintf("DROP DATABASE IF EXISTS `%s`;", dbName)
		if _, err := adminDB.ExecContext(ctx, dropSQL); err != nil {
			return fmt.Errorf("failed dropping database %s: %w", dbName, err)
		}
	}

	return nil
}

// DiagnoseSQLite reads the connection contract of a solution database on
// SQLite (see DiagnoseSQLite); it is nil on a server engine.
func (m *MultiDatabaseManager) DiagnoseSQLite(ctx context.Context, dbName string) (*SQLiteDiagnostics, error) {
	dir := m.sqliteDir()
	if dir == nil {
		return nil, nil
	}
	driver, err := m.DriverFor(ctx, dbName)
	if err != nil {
		return nil, err
	}
	diag, err := DiagnoseSQLite(ctx, driver.DB(), dir.forDatabase(dbName))
	if err != nil {
		return nil, err
	}
	return &diag, nil
}

// Close closes all open database connection pools
func (m *MultiDatabaseManager) Close() error {
	m.mu.Lock()
	callbacks := m.onClose
	m.onClose = nil
	m.mu.Unlock()
	for i := len(callbacks) - 1; i >= 0; i-- {
		callbacks[i]()
	}

	m.mu.Lock()
	closing := make([]DatabaseDriver, 0, len(m.drivers))
	for name, p := range m.drivers {
		closing = append(closing, p.driver)
		delete(m.drivers, name)
	}
	m.mu.Unlock()

	var firstErr error
	for _, d := range closing {
		if err := d.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}
