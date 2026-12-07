package control

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/file4base/file4base-app/server/internal/dbal"
)

// ErrControlStoreMissing is returned by OpenExisting when the control database
// or its tables have not been initialized yet.
var ErrControlStoreMissing = errors.New("control database file4base_control does not exist")

var validPrefixPattern = regexp.MustCompile(`^[a-zA-Z0-9_]*$`)

var controlSQLIdentifiers = map[string]struct{}{
	"control_lock":                     {},
	"projects":                         {},
	"project_users":                    {},
	"project_table_permissions":        {},
	"project_layout_permissions":       {},
	"mail_profiles":                    {},
	"mail_server_profile_grants":       {},
	"server_accounts":                  {},
	"server_account_roles":             {},
	"server_grants":                    {},
	"server_grants_database":           {},
	"host_events":                      {},
	"legacy_cutover":                   {},
	"server_schedules":                 {},
	"server_schedule_runs":             {},
	"server_schedule_runs_by_schedule": {},
	"server_scheduler_lease":           {},
}

var controlDropOrder = []string{
	"server_schedule_runs",
	"server_schedules",
	"server_scheduler_lease",
	"server_grants",
	"server_account_roles",
	"host_events",
	"legacy_cutover",
	"server_accounts",
	"mail_server_profile_grants",
	"mail_profiles",
	"project_layout_permissions",
	"project_table_permissions",
	"project_users",
	"projects",
	"control_lock",
}

// queryer is satisfied by *Store and *controlTx so helper reads work inside
// and outside write transactions while applying prefix/placeholder rewriting.
type queryer interface {
	queryRow(ctx context.Context, query string, args ...any) *sql.Row
	queryRows(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

type controlTx struct {
	tx    *sql.Tx
	store *Store
}

func (t *controlTx) exec(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return t.tx.ExecContext(ctx, t.store.prepare(query), args...)
}

func (t *controlTx) queryRows(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	return t.tx.QueryContext(ctx, t.store.prepare(query), args...)
}

func (t *controlTx) queryRow(ctx context.Context, query string, args ...any) *sql.Row {
	return t.tx.QueryRowContext(ctx, t.store.prepare(query), args...)
}

func (s *Store) exec(ctx context.Context, query string, args ...any) (sql.Result, error) {
	if s == nil || s.db == nil {
		return nil, errors.New("no control store")
	}
	return s.db.ExecContext(ctx, s.prepare(query), args...)
}

func (s *Store) queryRows(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	if s == nil || s.db == nil {
		return nil, errors.New("no control store")
	}
	return s.db.QueryContext(ctx, s.prepare(query), args...)
}

func (s *Store) queryRow(ctx context.Context, query string, args ...any) *sql.Row {
	return s.db.QueryRowContext(ctx, s.prepare(query), args...)
}

// inTx runs fn in a serialized write transaction using READ COMMITTED plus a
// row lock on control_lock so concurrent writers wait safely on both
// PostgreSQL and MariaDB while non-transactional reads proceed unlocked.
func (s *Store) inTx(ctx context.Context, fn func(tx *controlTx) error) error {
	if s == nil || s.db == nil {
		return errors.New("no control store")
	}
	rawTx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return err
	}
	defer func() { _ = rawTx.Rollback() }()
	tx := &controlTx{tx: rawTx, store: s}
	var lockID int
	if err := tx.queryRow(ctx, `SELECT id FROM control_lock WHERE id = 1 FOR UPDATE`).Scan(&lockID); err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		return err
	}
	return rawTx.Commit()
}

// Open ensures ControlDatabaseName exists on mgr's server, connects a dedicated
// pool, and initializes all control store tables.
func Open(ctx context.Context, mgr *dbal.MultiDatabaseManager) (*Store, error) {
	return OpenWithPrefix(ctx, mgr, "")
}

// OpenWithPrefix opens the control store with an optional table prefix (used
// to isolate parallel tests inside file4base_control).
func OpenWithPrefix(ctx context.Context, mgr *dbal.MultiDatabaseManager, prefix string) (*Store, error) {
	if mgr == nil {
		return nil, errors.New("database manager is required")
	}
	if !validPrefixPattern.MatchString(prefix) || len(prefix) > 24 {
		return nil, fmt.Errorf("invalid control store prefix %q", prefix)
	}
	dsn, err := mgr.EnsureControlDatabase(ctx)
	if err != nil {
		return nil, err
	}
	return connectStore(ctx, mgr.Engine(), dsn, prefix, true)
}

// OpenExisting connects to an already-initialized control database (and prefix)
// without creating the database or missing tables. Used by host recovery tools.
func OpenExisting(ctx context.Context, mgr *dbal.MultiDatabaseManager, prefix string) (*Store, error) {
	if mgr == nil {
		return nil, errors.New("database manager is required")
	}
	if !validPrefixPattern.MatchString(prefix) || len(prefix) > 24 {
		return nil, fmt.Errorf("invalid control store prefix %q", prefix)
	}
	exists, err := mgr.ControlDatabaseExists(ctx)
	if err != nil {
		return nil, err
	}
	if !exists {
		return nil, ErrControlStoreMissing
	}
	dsn := mgr.BuildDSN(dbal.ControlDatabaseName)
	return connectStore(ctx, mgr.Engine(), dsn, prefix, false)
}

func connectStore(ctx context.Context, engine dbal.EngineType, dsn, prefix string, initialize bool) (*Store, error) {
	drv, err := dbal.Connect(dbal.DriverConfig{
		EngineType: engine,
		DSN:        dsn,
	})
	if err != nil {
		return nil, fmt.Errorf("failed opening control store: %w", err)
	}
	db := drv.DB()
	if db == nil {
		_ = drv.Close()
		return nil, errors.New("control store driver has no sql.DB")
	}
	if err := drv.Ping(ctx); err != nil {
		_ = drv.Close()
		return nil, fmt.Errorf("failed reaching control store: %w", err)
	}
	db.SetMaxOpenConns(5)
	db.SetMaxIdleConns(1)
	db.SetConnMaxIdleTime(2 * time.Minute)

	s := &Store{
		engine: engine,
		db:     db,
		driver: drv,
		prefix: prefix,
	}
	if !initialize {
		var count int
		var checkQ string
		if engine == dbal.EngineMariaDB {
			checkQ = `SELECT COUNT(*) FROM information_schema.tables WHERE table_schema = DATABASE() AND table_name = ?`
		} else {
			checkQ = `SELECT COUNT(*) FROM information_schema.tables WHERE table_schema = current_schema() AND table_name = $1`
		}
		if err := db.QueryRowContext(ctx, checkQ, prefix+"server_accounts").Scan(&count); err != nil {
			_ = drv.Close()
			return nil, err
		}
		if count == 0 {
			_ = drv.Close()
			return nil, ErrControlStoreMissing
		}
		return s, nil
	}
	if err := s.initSchema(ctx); err != nil {
		_ = drv.Close()
		return nil, err
	}
	return s, nil
}

// RandomTestPrefix returns an ASCII identifier prefix suitable for isolating a
// test control store inside file4base_control.
func RandomTestPrefix() string {
	var buf [5]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return fmt.Sprintf("t_%d_", time.Now().UnixNano()%1000000)
	}
	return "t_" + hex.EncodeToString(buf[:]) + "_"
}

// Prefix returns the table prefix used by this Store (empty in production).
func (s *Store) Prefix() string {
	if s == nil {
		return ""
	}
	return s.prefix
}

// DropTables drops every table belonging to a prefixed control store. Refuses
// to run when prefix is empty so the live server control store cannot be dropped.
func (s *Store) DropTables(ctx context.Context) error {
	if s == nil || s.db == nil {
		return nil
	}
	if s.prefix == "" {
		return errors.New("refusing to drop unprefixed control store tables")
	}
	for _, tbl := range controlDropOrder {
		if _, err := s.db.ExecContext(ctx, `DROP TABLE IF EXISTS `+s.prefix+tbl); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) prepare(query string) string {
	rebindPG := s.engine == dbal.EnginePostgres
	if s.prefix == "" && !rebindPG {
		return query
	}
	var out strings.Builder
	out.Grow(len(query) + 16)
	paramIdx := 1
	n := len(query)
	inString := false

	for i := 0; i < n; {
		ch := query[i]
		if ch == '\'' {
			out.WriteByte(ch)
			i++
			if inString {
				if i < n && query[i] == '\'' {
					out.WriteByte('\'')
					i++
				} else {
					inString = false
				}
			} else {
				inString = true
			}
			continue
		}
		if inString {
			out.WriteByte(ch)
			i++
			continue
		}
		if ch == '?' && rebindPG {
			out.WriteByte('$')
			out.WriteString(fmt.Sprintf("%d", paramIdx))
			paramIdx++
			i++
			continue
		}
		if s.prefix != "" && isIdentStart(ch) {
			j := i + 1
			for j < n && isIdentCont(query[j]) {
				j++
			}
			ident := query[i:j]
			if _, ok := controlSQLIdentifiers[ident]; ok {
				out.WriteString(s.prefix)
			}
			out.WriteString(ident)
			i = j
			continue
		}
		out.WriteByte(ch)
		i++
	}
	return out.String()
}

func isIdentStart(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || b == '_'
}

func isIdentCont(b byte) bool {
	return isIdentStart(b) || (b >= '0' && b <= '9')
}

func isUniqueViolation(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "duplicate key") ||
		strings.Contains(msg, "duplicate entry") ||
		strings.Contains(msg, "23505") ||
		strings.Contains(msg, "1062")
}
