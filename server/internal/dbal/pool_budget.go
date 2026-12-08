package dbal

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/go-sql-driver/mysql"
	"github.com/jackc/pgx/v5/pgconn"
)

// Default connection pool and server-wide budget settings (#291).
const (
	DefaultMaxOpenConnsPerDatabase = 10
	DefaultMaxIdleConnsPerDatabase = 2
	DefaultConnMaxIdleTime         = 5 * time.Minute
	shortConnMaxIdleTime           = 30 * time.Second
	DefaultAcquireTimeout          = 5 * time.Second
	defaultFallbackTotalOpenConns  = 80
	maxAutoServerOpenConns         = 500
	evictPollInterval              = 10 * time.Millisecond
)

// ErrTooManyConnections is returned when all server-wide database connections
// in the manager's budget are in use past the wait timeout, or when the
// database engine itself refuses new client connections.
var ErrTooManyConnections = errors.New("database connection limit reached")

// IsTooManyConnections reports whether err indicates that either File4Base's
// server-wide connection budget or the SQL engine's client connection limit is
// full (PostgreSQL 53300/53400, MariaDB 1040/1203, PgBouncer, or startup fatal).
func IsTooManyConnections(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, ErrTooManyConnections) {
		return true
	}
	var pg *pgconn.PgError
	if errors.As(err, &pg) {
		if pg.Code == "53300" || pg.Code == "53400" {
			return true
		}
	}
	var my *mysql.MySQLError
	if errors.As(err, &my) {
		if my.Number == 1040 || my.Number == 1203 {
			return true
		}
	}
	msg := strings.ToLower(err.Error())
	for _, needle := range []string{
		"too many clients already",
		"too many connections",
		"remaining connection slots are reserved",
		"no more connections allowed",
		"sqlstate 53300",
	} {
		if strings.Contains(msg, needle) {
			return true
		}
	}
	return false
}

// PoolConfig configures how MultiDatabaseManager shares connections across all
// hosted databases on the SQL server. Zero fields keep their defaults.
type PoolConfig struct {
	MaxTotalOpen       int
	MaxOpenPerDatabase int
	MaxIdlePerDatabase int
	ConnMaxIdleTime    time.Duration
	AcquireTimeout     time.Duration
}

func (c PoolConfig) withDefaults() PoolConfig {
	if c.MaxOpenPerDatabase <= 0 {
		c.MaxOpenPerDatabase = DefaultMaxOpenConnsPerDatabase
	}
	if c.MaxIdlePerDatabase <= 0 {
		c.MaxIdlePerDatabase = DefaultMaxIdleConnsPerDatabase
	}
	if c.ConnMaxIdleTime <= 0 {
		c.ConnMaxIdleTime = DefaultConnMaxIdleTime
	}
	if c.AcquireTimeout <= 0 {
		c.AcquireTimeout = DefaultAcquireTimeout
	}
	return c
}

// DeriveServerConnectionLimit computes the server-wide open-connection budget
// for solution pools from the engine's usable connection limit
// (max_connections - superuser_reserved_connections on PostgreSQL,
// @@max_connections on MariaDB), leaving headroom for the control store,
// host tools (create-admin, reset-password, engine-backup), and maintenance.
func DeriveServerConnectionLimit(usableEngineMax int) int {
	if usableEngineMax <= 0 {
		return defaultFallbackTotalOpenConns
	}
	if usableEngineMax <= 10 {
		if usableEngineMax-2 < 2 {
			return 2
		}
		return usableEngineMax - 2
	}
	var reserved int
	if usableEngineMax < 40 {
		reserved = max(4, usableEngineMax/4)
	} else {
		reserved = max(15, usableEngineMax/6)
	}
	limit := usableEngineMax - reserved
	if limit < 2 {
		return 2
	}
	if limit > maxAutoServerOpenConns {
		return maxAutoServerOpenConns
	}
	return limit
}

// connBudget coordinates a server-wide cap on open physical SQL connections
// shared across every database pool in a MultiDatabaseManager.
type connBudget struct {
	mu             sync.Mutex
	open           int
	limit          int
	acquireTimeout time.Duration
	notify         chan struct{}
}

func newConnBudget(limit int, timeout time.Duration) *connBudget {
	if limit <= 0 {
		limit = defaultFallbackTotalOpenConns
	}
	if timeout <= 0 {
		timeout = DefaultAcquireTimeout
	}
	return &connBudget{
		limit:          limit,
		acquireTimeout: timeout,
		notify:         make(chan struct{}),
	}
}

func (b *connBudget) openCount() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.open
}

func (b *connBudget) currentLimit() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.limit
}

func (b *connBudget) hasFreeSlot() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.open < b.limit
}

func (b *connBudget) setLimit(limit int) {
	if limit <= 0 {
		return
	}
	b.mu.Lock()
	b.limit = limit
	prev := b.notify
	b.notify = make(chan struct{})
	b.mu.Unlock()
	close(prev)
}

func (b *connBudget) setAcquireTimeout(d time.Duration) {
	if d <= 0 {
		return
	}
	b.mu.Lock()
	b.acquireTimeout = d
	b.mu.Unlock()
}

func (b *connBudget) acquire(ctx context.Context, dbName string, evict func(excludeDB string)) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	b.mu.Lock()
	if b.open < b.limit {
		b.open++
		b.mu.Unlock()
		return nil
	}
	timeout := b.acquireTimeout
	b.mu.Unlock()

	if evict != nil {
		evict(dbName)
	}

	timer := time.NewTimer(timeout)
	defer timer.Stop()
	ticker := time.NewTicker(evictPollInterval)
	defer ticker.Stop()

	for {
		b.mu.Lock()
		if b.open < b.limit {
			b.open++
			b.mu.Unlock()
			return nil
		}
		waitCh := b.notify
		limit := b.limit
		b.mu.Unlock()

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
			return fmt.Errorf("%w: all %d server database connections are busy", ErrTooManyConnections, limit)
		case <-waitCh:
		case <-ticker.C:
			if evict != nil {
				evict(dbName)
			}
		}
	}
}

func (b *connBudget) release() {
	b.mu.Lock()
	if b.open > 0 {
		b.open--
	}
	prev := b.notify
	b.notify = make(chan struct{})
	b.mu.Unlock()
	close(prev)
}

// managedPool tracks a database pool's driver and last active timestamp for
// adaptive idle limits and LRU eviction across solutions.
type managedPool struct {
	name     string
	driver   DatabaseDriver
	lastUsed atomic.Int64
	evictMu  sync.Mutex
}

func (p *managedPool) touch() {
	p.lastUsed.Store(time.Now().UnixNano())
}

// openBaseConnector builds the underlying database/sql/driver.Connector for a
// specific normalized DSN without creating a long-lived sql.DB wrapper.
func openBaseConnector(engine EngineType, rawDSN string) (driver.Connector, Dialect, error) {
	dialect, err := NewDialect(engine)
	if err != nil {
		return nil, nil, err
	}
	var driverName string
	switch engine {
	case EnginePostgres:
		driverName = "pgx"
	case EngineMariaDB:
		driverName = "mysql"
	default:
		return nil, nil, fmt.Errorf("no standard SQL driver available for engine: %s", engine)
	}
	dsn, err := NormalizeDSN(engine, rawDSN)
	if err != nil {
		return nil, nil, err
	}
	probe, err := sql.Open(driverName, dsn)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to open database connection: %w", err)
	}
	dc, ok := probe.Driver().(driver.DriverContext)
	if !ok {
		_ = probe.Close()
		return nil, nil, fmt.Errorf("the %s driver does not implement DriverContext", driverName)
	}
	connector, err := dc.OpenConnector(dsn)
	_ = probe.Close()
	if err != nil {
		return nil, nil, fmt.Errorf("failed creating connector: %w", err)
	}
	return connector, dialect, nil
}

// managedConnector acquires a slot in the manager's server-wide connBudget on
// Connect and returns a managedConn that frees the slot when closed.
type managedConnector struct {
	dbName     string
	inner      driver.Connector
	budget     *connBudget
	evict      func(excludeDB string)
	evictForce func(excludeDB string, maxPools int)
	onTouch    func()
}

func (c *managedConnector) Connect(ctx context.Context) (driver.Conn, error) {
	if err := c.budget.acquire(ctx, c.dbName, c.evict); err != nil {
		return nil, err
	}
	raw, err := c.inner.Connect(ctx)
	if err != nil && IsTooManyConnections(err) && c.evictForce != nil {
		// External processes may consume engine slots not tracked by this
		// budget; shed idle connections from other pools and retry once.
		c.evictForce(c.dbName, 4)
		raw, err = c.inner.Connect(ctx)
	}
	if err != nil {
		c.budget.release()
		return nil, err
	}
	if c.onTouch != nil {
		c.onTouch()
	}
	return &managedConn{
		Conn:    raw,
		release: c.budget.release,
	}, nil
}

func (c *managedConnector) Driver() driver.Driver {
	return c.inner.Driver()
}

// managedConn forwards every optional database/sql/driver interface to the
// underlying connection and releases its budget slot once on Close.
type managedConn struct {
	driver.Conn
	once    sync.Once
	release func()
}

var (
	_ driver.ExecerContext      = (*managedConn)(nil)
	_ driver.QueryerContext     = (*managedConn)(nil)
	_ driver.ConnPrepareContext = (*managedConn)(nil)
	_ driver.ConnBeginTx        = (*managedConn)(nil)
	_ driver.NamedValueChecker  = (*managedConn)(nil)
	_ driver.SessionResetter    = (*managedConn)(nil)
	_ driver.Validator          = (*managedConn)(nil)
	_ driver.Pinger             = (*managedConn)(nil)
)

func (c *managedConn) Close() error {
	err := c.Conn.Close()
	if c.release != nil {
		c.once.Do(c.release)
	}
	return err
}

func (c *managedConn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	if ex, ok := c.Conn.(driver.ExecerContext); ok {
		return ex.ExecContext(ctx, query, args)
	}
	return nil, driver.ErrSkip
}

func (c *managedConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	if q, ok := c.Conn.(driver.QueryerContext); ok {
		return q.QueryContext(ctx, query, args)
	}
	return nil, driver.ErrSkip
}

func (c *managedConn) PrepareContext(ctx context.Context, query string) (driver.Stmt, error) {
	if p, ok := c.Conn.(driver.ConnPrepareContext); ok {
		return p.PrepareContext(ctx, query)
	}
	return c.Conn.Prepare(query)
}

func (c *managedConn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	if b, ok := c.Conn.(driver.ConnBeginTx); ok {
		return b.BeginTx(ctx, opts)
	}
	if opts == (driver.TxOptions{}) {
		return c.Conn.Begin()
	}
	return nil, errors.New("the driver does not support transactional options")
}

func (c *managedConn) CheckNamedValue(nv *driver.NamedValue) error {
	if ch, ok := c.Conn.(driver.NamedValueChecker); ok {
		return ch.CheckNamedValue(nv)
	}
	return driver.ErrSkip
}

func (c *managedConn) ResetSession(ctx context.Context) error {
	if r, ok := c.Conn.(driver.SessionResetter); ok {
		return r.ResetSession(ctx)
	}
	if !c.IsValid() {
		return driver.ErrBadConn
	}
	return nil
}

func (c *managedConn) IsValid() bool {
	if v, ok := c.Conn.(driver.Validator); ok {
		return v.IsValid()
	}
	return true
}

func (c *managedConn) Ping(ctx context.Context) error {
	if p, ok := c.Conn.(driver.Pinger); ok {
		return p.Ping(ctx)
	}
	return nil
}

// queryUsableEngineConnections reads the active engine's configured connection
// headroom minus PostgreSQL's superuser_reserved_connections.
func queryUsableEngineConnections(ctx context.Context, engine EngineType, db *sql.DB) (int, bool) {
	if db == nil {
		return 0, false
	}
	qCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()

	switch engine {
	case EnginePostgres:
		var rawMax string
		if err := db.QueryRowContext(qCtx, `SHOW max_connections`).Scan(&rawMax); err != nil {
			return 0, false
		}
		maxConns, err := strconv.Atoi(strings.TrimSpace(rawMax))
		if err != nil || maxConns <= 0 {
			return 0, false
		}
		reservedSuper := 3
		var rawSuper string
		if err := db.QueryRowContext(qCtx, `SHOW superuser_reserved_connections`).Scan(&rawSuper); err == nil {
			if n, err := strconv.Atoi(strings.TrimSpace(rawSuper)); err == nil && n >= 0 {
				reservedSuper = n
			}
		}
		usable := maxConns - reservedSuper
		if usable <= 0 {
			usable = 1
		}
		return usable, true

	case EngineMariaDB:
		var maxConns int
		if err := db.QueryRowContext(qCtx, `SELECT @@max_connections`).Scan(&maxConns); err != nil || maxConns <= 0 {
			return 0, false
		}
		return maxConns, true
	default:
		return 0, false
	}
}
