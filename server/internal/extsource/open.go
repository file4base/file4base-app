package extsource

import (
	"context"
	"database/sql"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/go-sql-driver/mysql"
	_ "github.com/jackc/pgx/v5/stdlib"  // PostgreSQL, the engine File4Base itself speaks
	_ "github.com/microsoft/go-mssqldb" // Microsoft SQL Server, pure Go
)

var (
	awsIPv6MetadataIP   = net.ParseIP("fd00:ec2::254")
	alibabaMetadataIP   = net.ParseIP("100.100.100.200")
	ipv4LinkLocalNet    = net.IPNet{IP: net.IPv4(169, 254, 0, 0), Mask: net.CIDRMask(16, 32)}
	ipv6LinkLocalPrefix = net.IPNet{IP: net.ParseIP("fe80::"), Mask: net.CIDRMask(10, 128)}
)

func normalizeHost(host string) string {
	h := strings.TrimSpace(host)
	h = strings.TrimPrefix(h, "[")
	h = strings.TrimSuffix(h, "]")
	if zone := strings.IndexByte(h, '%'); zone >= 0 {
		h = h[:zone]
	}
	return strings.TrimSuffix(strings.ToLower(h), ".")
}

func isBlockedMetadataIP(ip net.IP) bool {
	if ip == nil {
		return false
	}
	if v4 := ip.To4(); v4 != nil {
		return ipv4LinkLocalNet.Contains(v4) || v4.Equal(alibabaMetadataIP)
	}
	return ipv6LinkLocalPrefix.Contains(ip) || ip.Equal(awsIPv6MetadataIP)
}

func isBlockedMetadataHost(host string) bool {
	h := normalizeHost(host)
	if h == "" {
		return false
	}
	if h == "metadata.google.internal" || strings.HasSuffix(h, ".metadata.google.internal") ||
		h == "metadata.goog" || strings.HasSuffix(h, ".metadata.goog") {
		return true
	}
	if ip := net.ParseIP(h); ip != nil {
		return isBlockedMetadataIP(ip)
	}
	return false
}

// open dials the external database. The handle is short-lived: it is opened
// for one read and closed again, so a stored connection holds no socket and
// no credential between imports.
func open(conn Connection, password string) (*sql.DB, error) {
	if err := checkConnection(conn); err != nil {
		return nil, err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	if addrs, err := net.DefaultResolver.LookupIPAddr(ctx, normalizeHost(conn.Host)); err == nil {
		for _, addr := range addrs {
			if isBlockedMetadataIP(addr.IP) {
				cancel()
				return nil, fmt.Errorf("%w: host resolves to a restricted link-local or metadata address", ErrConnection)
			}
		}
	}
	cancel()

	driver, dsn, err := dataSourceName(conn, password)
	if err != nil {
		return nil, err
	}
	db, err := sql.Open(driver, dsn)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrConnection, err)
	}
	db.SetMaxOpenConns(2)
	db.SetConnMaxLifetime(5 * time.Minute)
	return db, nil
}

// dataSourceName builds the driver's connection string. It is never logged
// and never stored: the password is given per read.
func dataSourceName(conn Connection, password string) (driver, dsn string, err error) {
	port := conn.Port
	if port <= 0 {
		port = conn.Engine.DefaultPort()
	}
	address := net.JoinHostPort(conn.Host, strconv.Itoa(port))

	switch conn.Engine {
	case EnginePostgres:
		sslMode := "disable"
		if conn.TLS {
			sslMode = "require"
		}
		u := url.URL{
			Scheme: "postgres",
			User:   url.UserPassword(conn.Username, password),
			Host:   address,
			Path:   "/" + conn.Database,
		}
		q := u.Query()
		q.Set("sslmode", sslMode)
		u.RawQuery = q.Encode()
		return "pgx", u.String(), nil

	case EngineMySQL:
		cfg := mysql.NewConfig()
		cfg.Net = "tcp"
		cfg.Addr = address
		cfg.User = conn.Username
		cfg.Passwd = password
		cfg.DBName = conn.Database
		cfg.ParseTime = false // every value is read as text
		if conn.TLS {
			cfg.TLSConfig = "true"
		}
		return "mysql", cfg.FormatDSN(), nil

	case EngineSQLServer:
		u := url.URL{
			Scheme: "sqlserver",
			User:   url.UserPassword(conn.Username, password),
			Host:   address,
		}
		q := u.Query()
		if conn.Database != "" {
			q.Set("database", conn.Database)
		}
		q.Set("encrypt", map[bool]string{true: "true", false: "disable"}[conn.TLS])
		u.RawQuery = q.Encode()
		return "sqlserver", u.String(), nil

	default:
		return "", "", fmt.Errorf("%w: %s", ErrUnsupportedEngine, conn.Engine)
	}
}
