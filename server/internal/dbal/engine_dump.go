package dbal

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/go-sql-driver/mysql"
)

// An engine dump is the whole server's data as the engine's own tool writes
// it: every database and every role (PostgreSQL's pg_dumpall, MariaDB's
// mariadb-dump over all databases). A solution backup holds one database as
// File4Base reads it, so it cannot hold the roles; the engine dump does.
//
// The dump is written gzipped. Its password is handed to the tool in the
// environment, never on the command line, where another process could read it.

// EngineDump is the command that writes an engine's dump.
type EngineDump struct {
	// Program is the engine's tool, found on the PATH.
	Program string
	// Args are the arguments, without any password.
	Args []string
	// Env carries the password, as NAME=value.
	Env []string
	// Marker is text a complete dump ends with; a dump cut short lacks it.
	Marker string
	// Drop are whole lines the dump is written without. mariadb-dump of
	// MariaDB 10 clients writes a sandbox-mode comment that the MariaDB 11
	// client refuses to restore; it marks no data.
	Drop []string
}

// mariaSandboxLine is the sandbox-mode comment that Drop removes.
const mariaSandboxLine = "/*M!999999\\- enable the sandbox mode */"

// EngineDumpFor returns the command that dumps the server a base DSN names.
// SQLite has no server to dump: its backup is one file per solution.
func EngineDumpFor(engine EngineType, dsn string) (EngineDump, error) {
	switch engine {
	case EnginePostgres:
		u, err := url.Parse(dsn)
		if err != nil || u.Scheme == "" {
			return EngineDump{}, errors.New("invalid PostgreSQL DSN: expected postgres://user:password@host:5432/database")
		}
		if u.Hostname() == "" {
			return EngineDump{}, errors.New("invalid PostgreSQL DSN: the dump needs the host of the server")
		}
		port := u.Port()
		if port == "" {
			port = "5432"
		}
		maintenance := strings.TrimPrefix(u.Path, "/")
		if maintenance == "" {
			maintenance = "postgres"
		}
		d := EngineDump{
			Program: "pg_dumpall",
			Args: []string{"--clean", "--if-exists", "--no-password",
				"-h", u.Hostname(), "-p", port, "-U", u.User.Username(), "-l", maintenance},
			Marker: "-- PostgreSQL database cluster dump complete",
		}
		if pass, ok := u.User.Password(); ok && pass != "" {
			d.Env = append(d.Env, "PGPASSWORD="+pass)
		}
		if mode := u.Query().Get("sslmode"); mode != "" {
			d.Env = append(d.Env, "PGSSLMODE="+mode)
		}
		return d, nil
	case EngineMariaDB:
		cfg, err := mysql.ParseDSN(dsn)
		if err != nil {
			return EngineDump{}, fmt.Errorf("invalid MariaDB DSN: %w; expected user:password@tcp(host:3306)/database", err)
		}
		d := EngineDump{
			Program: "mariadb-dump",
			Args: []string{"--all-databases", "--single-transaction", "--routines", "--events",
				"--triggers", "--no-tablespaces", "-u", cfg.User},
			Marker: "-- Dump completed on",
			Drop:   []string{mariaSandboxLine},
		}
		if cfg.Net == "unix" {
			d.Args = append(d.Args, "-S", cfg.Addr)
		} else {
			host, port, err := net.SplitHostPort(cfg.Addr)
			if err != nil {
				return EngineDump{}, fmt.Errorf("invalid MariaDB DSN address %q: %w", cfg.Addr, err)
			}
			d.Args = append(d.Args, "-h", host, "-P", port)
		}
		if cfg.Passwd != "" {
			d.Env = append(d.Env, "MYSQL_PWD="+cfg.Passwd)
		}
		return d, nil
	case EngineSQLite:
		return EngineDump{}, errors.New("SQLite has no server to dump: its backup is one file per solution")
	default:
		return EngineDump{}, fmt.Errorf("no engine dump for %s", engine)
	}
}

// WriteEngineDump writes the dump of the server a base DSN names to path, gzipped
// and readable by its owner only. It writes to path.partial and renames it to path
// only once the tool has finished and the dump ends with its marker, so a dump
// cut short is never taken for a backup. path must not exist. It returns the
// size of the file.
func WriteEngineDump(ctx context.Context, engine EngineType, dsn, path string) (int64, error) {
	if _, err := os.Lstat(path); err == nil {
		return 0, fmt.Errorf("%s already exists; a dump is not written over a file", path)
	}
	d, err := EngineDumpFor(engine, dsn)
	if err != nil {
		return 0, err
	}
	if _, err := exec.LookPath(d.Program); err != nil {
		return 0, fmt.Errorf("%s is not installed in this image: %w", d.Program, err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return 0, err
	}
	partial := path + ".partial"
	f, err := os.OpenFile(partial, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return 0, err
	}
	done := false
	defer func() {
		if !done {
			_ = f.Close()
			_ = os.Remove(partial)
		}
	}()

	gz := gzip.NewWriter(f)
	stdout := &tailBuffer{max: 4096}
	stderr := &tailBuffer{max: 2048}
	filter := &lineFilter{next: gz, drop: d.Drop}
	cmd := exec.CommandContext(ctx, d.Program, d.Args...)
	// The tool's environment is its own: the password it needs and the PATH,
	// not the server's other settings.
	cmd.Env = append([]string{"PATH=" + os.Getenv("PATH")}, d.Env...)
	// The marker is looked for in the tool's output as written, before Drop.
	cmd.Stdout = io.MultiWriter(filter, stdout)
	cmd.Stderr = stderr
	if err := cmd.Run(); err != nil {
		return 0, fmt.Errorf("%s failed: %w: %s", d.Program, err, strings.TrimSpace(stderr.String()))
	}
	if err := filter.flush(); err != nil {
		return 0, err
	}
	if err := gz.Close(); err != nil {
		return 0, err
	}
	if !strings.Contains(stdout.String(), d.Marker) {
		return 0, fmt.Errorf("%s ended before the dump was complete (no %q)", d.Program, d.Marker)
	}
	if err := f.Sync(); err != nil {
		return 0, err
	}
	info, err := f.Stat()
	if err != nil {
		return 0, err
	}
	if err := f.Close(); err != nil {
		return 0, err
	}
	done = true
	if err := os.Rename(partial, path); err != nil {
		_ = os.Remove(partial)
		return 0, err
	}
	return info.Size(), nil
}

// tailBuffer keeps the last max bytes written to it.
type tailBuffer struct {
	b   []byte
	max int
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.b = append(t.b, p...)
	if len(t.b) > t.max {
		t.b = t.b[len(t.b)-t.max:]
	}
	return len(p), nil
}

func (t *tailBuffer) String() string { return string(t.b) }

// lineFilter writes its input to next without the whole lines in drop. A line
// is held until its newline arrives, so a line cut across two writes is judged
// whole.
type lineFilter struct {
	next io.Writer
	drop []string
	part []byte
}

func (l *lineFilter) Write(p []byte) (int, error) {
	l.part = append(l.part, p...)
	for {
		i := bytes.IndexByte(l.part, '\n')
		if i < 0 {
			return len(p), nil
		}
		if err := l.emit(l.part[:i+1]); err != nil {
			return 0, err
		}
		l.part = l.part[i+1:]
	}
}

func (l *lineFilter) emit(line []byte) error {
	// The tool pads some of its comment lines with trailing blanks.
	text := strings.TrimRight(string(line), " \t\r\n")
	for _, d := range l.drop {
		if text == d {
			return nil
		}
	}
	_, err := l.next.Write(line)
	return err
}

// flush writes the last line, which has no newline.
func (l *lineFilter) flush() error {
	if len(l.part) == 0 {
		return nil
	}
	err := l.emit(l.part)
	l.part = nil
	return err
}
