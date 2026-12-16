package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/file4base/file4base-app/server/internal/dbal"
)

// runEngineTool runs `engine-backup`, which writes a dump of the whole server
// (every database and role) with the engine's own tool, as an operator's
// command in the API container: `/app/server engine-backup <file>`. It
// reports whether it handled the arguments.
func runEngineTool(args []string) bool {
	if len(args) < 1 || args[0] != "engine-backup" {
		return false
	}
	if err := engineBackupTool(context.Background(), args); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
	return true
}

func engineBackupTool(ctx context.Context, args []string) error {
	if len(args) != 2 {
		return fmt.Errorf("usage: %s engine-backup <backup file>", filepath.Base(os.Args[0]))
	}
	engineStr := os.Getenv("DB_ENGINE")
	if engineStr == "" {
		engineStr = string(dbal.DefaultEngine)
	}
	engine, err := dbal.ParseEngineType(engineStr)
	if err != nil {
		return fmt.Errorf("invalid DB_ENGINE: %w", err)
	}
	dsn := strings.TrimSpace(os.Getenv("DATABASE_URL"))
	if dsn == "" {
		return fmt.Errorf("DATABASE_URL is not set: it names the server to dump")
	}
	size, err := dbal.WriteEngineDump(ctx, engine, dsn, args[1])
	if err != nil {
		return err
	}
	fmt.Printf("dumped every database and role of the %s server to %s (%d bytes)\n", engine, args[1], size)
	return nil
}
