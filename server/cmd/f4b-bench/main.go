// Command f4b-bench runs the same solution workload on PostgreSQL and MariaDB
// through File4Base's own services, and reports latencies, throughput, sizes,
// and result fingerprints. Every value it writes is synthetic.
//
//	f4b-bench -engine postgres -admin postgres://.../postgres  -container f4b-pg -run all
//	f4b-bench report postgres.json mariadb.json
//
// The database it creates (bench_<rows>) is dropped first and kept at the
// end, so a scenario can be run again on it with -reuse.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"slices"
	"strings"
	"time"

	"github.com/file4base/file4base-app/server/internal/dbal"
	"github.com/file4base/file4base-app/server/internal/dbal/mariadb"
	"github.com/file4base/file4base-app/server/internal/dbal/postgres"
)

func init() {
	dbal.RegisterDialect(dbal.EnginePostgres, func() dbal.Dialect { return postgres.New() })
	dbal.RegisterDialect(dbal.EngineMariaDB, func() dbal.Dialect { return mariadb.New() })
}

var scenarioOrder = []string{
	"fingerprint", "editors", "combined", "find", "import", "typechange", "storage",
	"backup",
}

func main() {
	if len(os.Args) > 1 && os.Args[1] == "report" {
		if err := report(os.Stdout, os.Args[2:]); err != nil {
			log.Fatal(err)
		}
		return
	}

	engine := flag.String("engine", string(dbal.DefaultEngine), "postgres or mariadb")
	admin := flag.String("admin", "", "admin DSN (PostgreSQL or MariaDB)")
	rows := flag.Int("rows", 1_000_000, "records in the members table")
	noteBytes := flag.Int("note-bytes", 60, "length of each record's notes")
	run := flag.String("run", "all", "comma-separated scenarios: "+strings.Join(scenarioOrder, ","))
	duration := flag.Duration("duration", 15*time.Second, "length of each timed load")
	container := flag.String("container", "", "docker container of the server, for dumps and sizes (PostgreSQL, MariaDB)")
	out := flag.String("out", "", "write the results as JSON to this file")
	reuse := flag.Bool("reuse", false, "use the existing bench database instead of seeding a new one")
	backupDir := flag.String("backup-dir", "", "where backups are written")
	noRestore := flag.Bool("no-restore", false, "backup: do not restore (when the disk cannot hold a second copy)")
	flag.Parse()

	et, err := dbal.ParseEngineType(*engine)
	if err != nil {
		log.Fatal(err)
	}
	wanted := scenarioOrder
	if *run != "all" {
		wanted = strings.Split(*run, ",")
		for _, s := range wanted {
			if !slices.Contains(scenarioOrder, s) {
				log.Fatalf("unknown scenario %q", s)
			}
		}
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	b, err := open(ctx, et, *admin, *rows, *noteBytes, *reuse)
	if err != nil {
		log.Fatal(err)
	}
	defer b.close()
	b.duration = *duration
	b.container = *container
	b.backupDir = *backupDir
	b.noRestore = *noRestore
	b.results["meta"] = map[string]any{
		"engine": string(et), "rows": *rows, "note_bytes": *noteBytes, "duration": duration.String(),
		"server": b.serverVersion(ctx), "started": time.Now().UTC().Format(time.RFC3339),
	}

	for _, name := range wanted {
		if ctx.Err() != nil {
			break
		}
		log.Printf("== %s", name)
		start := time.Now()
		res, err := b.scenario(ctx, name)
		if err != nil {
			log.Printf("%s failed: %v", name, err)
			res = map[string]any{"error": err.Error()}
		}
		res["elapsed_s"] = round(time.Since(start).Seconds(), 1)
		b.results[name] = res
		line, _ := json.Marshal(res)
		log.Printf("%s: %s", name, line)
		if *out != "" {
			if err := writeJSON(*out, b.results); err != nil {
				log.Fatal(err)
			}
		}
	}
}

func (b *bench) scenario(ctx context.Context, name string) (map[string]any, error) {
	switch name {
	case "fingerprint":
		return b.fingerprints(ctx)
	case "editors":
		return b.editorsScenario(ctx)
	case "combined":
		return b.combined(ctx)
	case "find":
		return b.finds(ctx)
	case "import":
		return b.importThroughput(ctx)
	case "typechange":
		return b.typeChange(ctx)
	case "storage":
		return b.storage(ctx)
	case "backup":
		return b.backupRestore(ctx)
	}
	return nil, fmt.Errorf("unknown scenario %q", name)
}

func writeJSON(path string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
