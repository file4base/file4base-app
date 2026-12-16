package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

type agentConfig struct {
	ServerURL string `json:"server_url"`
	Database  string `json:"database"`
}

type planChange struct {
	Kind        string `json:"kind"`
	Action      string `json:"action"`
	Target      string `json:"target"`
	Detail      string `json:"detail,omitempty"`
	Destructive bool   `json:"destructive,omitempty"`
}

type planSummary struct {
	Creates     int `json:"creates"`
	Updates     int `json:"updates"`
	Deletes     int `json:"deletes"`
	Destructive int `json:"destructive"`
}

type designPlan struct {
	Changes []planChange `json:"changes"`
	Summary planSummary  `json:"summary"`
}

type testSuiteFile struct {
	Name  string     `json:"name"`
	Tests []testCase `json:"tests"`
}

type testCase struct {
	Name           string            `json:"name"`
	Method         string            `json:"method"`
	Path           string            `json:"path"`
	Headers        map[string]string `json:"headers,omitempty"`
	Body           json.RawMessage   `json:"body,omitempty"`
	ExpectStatus   int               `json:"expect_status"`
	ExpectContains string            `json:"expect_contains,omitempty"`
}

func main() {
	if err := run(os.Args[1:], os.Stdout, os.Stderr, &http.Client{Timeout: 30 * time.Second}); err != nil {
		fmt.Fprintf(os.Stderr, "f4b-agent: %v\n", err)
		os.Exit(1)
	}
}

func run(args []string, stdout, stderr io.Writer, client *http.Client) error {
	if len(args) == 0 {
		printUsage(stderr)
		return errors.New("subcommand required (init, pull, plan, apply, test)")
	}
	sub := args[0]
	rest := args[1:]

	switch sub {
	case "help", "-h", "--help":
		printUsage(stdout)
		return nil
	case "init":
		return runInit(rest, stdout, client)
	case "pull":
		return runPull(rest, stdout, client)
	case "plan":
		return runPlan(rest, stdout, client)
	case "apply":
		return runApply(rest, stdout, client)
	case "test":
		return runTests(rest, stdout, client)
	default:
		printUsage(stderr)
		return fmt.Errorf("unknown subcommand %q", sub)
	}
}

func printUsage(w io.Writer) {
	fmt.Fprintln(w, "Usage: f4b-agent <init|pull|plan|apply|test> [flags]")
	fmt.Fprintln(w, "Environment: F4B_URL, F4B_DB, F4B_USER, F4B_PASSWORD, F4B_TOKEN")
}

type commonFlags struct {
	url  string
	db   string
	dir  string
	file string
	json bool
}

func bindCommonFlags(fs *flag.FlagSet) *commonFlags {
	c := &commonFlags{}
	fs.StringVar(&c.url, "url", "", "File4Base server URL (or F4B_URL)")
	fs.StringVar(&c.db, "db", "", "Database name (or F4B_DB)")
	fs.StringVar(&c.dir, "dir", ".", "Solution workspace directory")
	fs.StringVar(&c.file, "file", "", "Path to design.json (default <dir>/design.json)")
	fs.BoolVar(&c.json, "json", false, "Emit machine-readable JSON output")
	return c
}

func resolveConnection(c *commonFlags) (serverURL, db string) {
	cfg := agentConfig{}
	if raw, err := os.ReadFile(filepath.Join(c.dir, "f4b-agent.json")); err == nil {
		_ = json.Unmarshal(raw, &cfg)
	}
	serverURL = firstNonEmpty(c.url, os.Getenv("F4B_URL"), cfg.ServerURL)
	db = firstNonEmpty(c.db, os.Getenv("F4B_DB"), cfg.Database)
	serverURL = strings.TrimRight(strings.TrimSpace(serverURL), "/")
	db = strings.TrimSpace(db)
	return serverURL, db
}

func (c *commonFlags) designPath() string {
	if c.file != "" {
		return c.file
	}
	return filepath.Join(c.dir, "design.json")
}

func authenticate(client *http.Client, serverURL, db string) (string, error) {
	if tok := strings.TrimSpace(os.Getenv("F4B_TOKEN")); tok != "" {
		return tok, nil
	}
	user := strings.TrimSpace(os.Getenv("F4B_USER"))
	pass := os.Getenv("F4B_PASSWORD")
	if user == "" || pass == "" {
		return "", errors.New("set F4B_TOKEN or F4B_USER and F4B_PASSWORD")
	}
	if serverURL == "" || db == "" {
		return "", errors.New("server URL (--url or F4B_URL) and database (--db or F4B_DB) are required")
	}
	payload, _ := json.Marshal(map[string]string{
		"database": db,
		"username": user,
		"password": pass,
	})
	resp, err := doHTTP(client, http.MethodPost, serverURL+"/api/v1/security/login", "", payload, nil)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("login failed (%d): %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var res struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(body, &res); err != nil || res.Token == "" {
		return "", errors.New("login response missing token")
	}
	return res.Token, nil
}

func doHTTP(client *http.Client, method, targetURL, token string, body []byte, extraHeaders map[string]string) (*http.Response, error) {
	var bodyReader io.Reader
	if body != nil {
		bodyReader = bytes.NewReader(body)
	}
	req, err := http.NewRequest(method, targetURL, bodyReader)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for k, v := range extraHeaders {
		req.Header.Set(k, v)
	}
	return client.Do(req)
}

func runInit(args []string, stdout io.Writer, client *http.Client) error {
	fs := flag.NewFlagSet("init", flag.ContinueOnError)
	cf := bindCommonFlags(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Join(cf.dir, "tests"), 0o755); err != nil {
		return err
	}

	serverURL, db := resolveConnection(cf)
	if serverURL == "" {
		serverURL = "https://localhost"
	}
	if db == "" {
		db = "solution_db"
	}

	cfgBytes, _ := json.MarshalIndent(agentConfig{ServerURL: serverURL, Database: db}, "", "  ")
	cfgPath := filepath.Join(cf.dir, "f4b-agent.json")
	if err := os.WriteFile(cfgPath, append(cfgBytes, '\n'), 0o644); err != nil {
		return err
	}

	agentsMD := `# Solution Agent Workspace

This directory tracks a File4Base solution declaratively in Git (#257).

## Rules
- Never store passwords or session tokens inside ` + "`f4b-agent.json`" + ` or any committed file; pass credentials only via ` + "`F4B_TOKEN`" + ` or ` + "`F4B_USER`" + `/` + "`F4B_PASSWORD`" + `.
- Always inspect changes with ` + "`f4b-agent plan`" + ` or validate against a staging clone (` + "`f4b-agent apply --clone staging`" + `) before applying to production.
- Add regression assertions in ` + "`tests/*.json`" + ` and run ` + "`f4b-agent test`" + ` after every apply.
`
	if err := os.WriteFile(filepath.Join(cf.dir, "AGENTS.md"), []byte(agentsMD), 0o644); err != nil {
		return err
	}

	smoke := testSuiteFile{
		Name: "solution smoke tests",
		Tests: []testCase{
			{
				Name:           "solution meta reachable",
				Method:         http.MethodGet,
				Path:           "/api/v1/solutions/meta",
				ExpectStatus:   http.StatusOK,
				ExpectContains: `"solution_name"`,
			},
		},
	}
	smokeBytes, _ := json.MarshalIndent(smoke, "", "  ")
	if err := os.WriteFile(filepath.Join(cf.dir, "tests", "smoke.json"), append(smokeBytes, '\n'), 0o644); err != nil {
		return err
	}

	// Pull initial design.json automatically if credentials are already configured.
	if os.Getenv("F4B_TOKEN") != "" || (os.Getenv("F4B_USER") != "" && os.Getenv("F4B_PASSWORD") != "") {
		if err := pullDesignTo(client, serverURL, db, cf.designPath()); err != nil {
			return err
		}
	}

	fmt.Fprintf(stdout, "Initialized agent workspace in %s\n", cf.dir)
	return nil
}

func pullDesignTo(client *http.Client, serverURL, db, outPath string) error {
	tok, err := authenticate(client, serverURL, db)
	if err != nil {
		return err
	}
	resp, err := doHTTP(client, http.MethodGet, serverURL+"/api/v1/solutions/design-report?format=json", tok, nil, nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("design-report failed (%d): %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var pretty bytes.Buffer
	if json.Indent(&pretty, body, "", "  ") == nil {
		pretty.WriteByte('\n')
		body = pretty.Bytes()
	}
	return os.WriteFile(outPath, body, 0o644)
}

func runPull(args []string, stdout io.Writer, client *http.Client) error {
	fs := flag.NewFlagSet("pull", flag.ContinueOnError)
	cf := bindCommonFlags(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}
	serverURL, db := resolveConnection(cf)
	outPath := cf.designPath()
	if err := pullDesignTo(client, serverURL, db, outPath); err != nil {
		return err
	}
	fmt.Fprintf(stdout, "Wrote %s\n", outPath)
	return nil
}

func runPlan(args []string, stdout io.Writer, client *http.Client) error {
	fs := flag.NewFlagSet("plan", flag.ContinueOnError)
	cf := bindCommonFlags(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}
	serverURL, db := resolveConnection(cf)
	tok, err := authenticate(client, serverURL, db)
	if err != nil {
		return err
	}
	designBytes, err := os.ReadFile(cf.designPath())
	if err != nil {
		return err
	}
	resp, err := doHTTP(client, http.MethodPost, serverURL+"/api/v1/solutions/design-plan", tok, designBytes, nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("design-plan failed (%d): %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	if cf.json {
		_, err := stdout.Write(body)
		return err
	}
	var out struct {
		Plan designPlan `json:"plan"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return err
	}
	printPlan(stdout, out.Plan)
	return nil
}

func runApply(args []string, stdout io.Writer, client *http.Client) error {
	fs := flag.NewFlagSet("apply", flag.ContinueOnError)
	cf := bindCommonFlags(fs)
	dryRun := fs.Bool("dry-run", false, "Plan without applying changes")
	allowDelete := fs.Bool("allow-delete", false, "Allow destructive deletions")
	cloneDB := fs.String("clone", "", "Clone the target database first and apply to the clone")
	if err := fs.Parse(args); err != nil {
		return err
	}
	serverURL, db := resolveConnection(cf)
	tok, err := authenticate(client, serverURL, db)
	if err != nil {
		return err
	}

	targetTok := tok
	targetDB := db
	if strings.TrimSpace(*cloneDB) != "" {
		cloneName := strings.TrimSpace(*cloneDB)
		cloneBody, _ := json.Marshal(map[string]string{"target_database": cloneName})
		cResp, cerr := doHTTP(client, http.MethodPost, serverURL+"/api/v1/solutions/clone", tok, cloneBody, nil)
		if cerr != nil {
			return cerr
		}
		cRaw, _ := io.ReadAll(cResp.Body)
		_ = cResp.Body.Close()
		if cResp.StatusCode != http.StatusCreated && cResp.StatusCode != http.StatusOK {
			return fmt.Errorf("clone %q failed (%d): %s", cloneName, cResp.StatusCode, strings.TrimSpace(string(cRaw)))
		}
		targetDB = cloneName
		targetTok, err = authenticate(client, serverURL, targetDB)
		if err != nil {
			return fmt.Errorf("login to cloned database %q: %w", targetDB, err)
		}
		fmt.Fprintf(stdout, "Created staging clone %s\n", targetDB)
	}

	designRaw, err := os.ReadFile(cf.designPath())
	if err != nil {
		return err
	}
	envelope, _ := json.Marshal(struct {
		Design      json.RawMessage `json:"design"`
		DryRun      bool            `json:"dry_run"`
		AllowDelete bool            `json:"allow_delete"`
	}{
		Design:      json.RawMessage(designRaw),
		DryRun:      *dryRun,
		AllowDelete: *allowDelete,
	})
	resp, err := doHTTP(client, http.MethodPost, serverURL+"/api/v1/solutions/design-apply", targetTok, envelope, nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if cf.json {
		_, _ = stdout.Write(body)
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("design-apply failed (%d): %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	if !cf.json {
		var res struct {
			Applied bool       `json:"applied"`
			Plan    designPlan `json:"plan"`
		}
		if err := json.Unmarshal(body, &res); err == nil {
			printPlan(stdout, res.Plan)
			fmt.Fprintf(stdout, "Applied to %s: %v\n", targetDB, res.Applied)
		}
	}
	return nil
}

func runTests(args []string, stdout io.Writer, client *http.Client) error {
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	cf := bindCommonFlags(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}
	serverURL, db := resolveConnection(cf)
	tok, err := authenticate(client, serverURL, db)
	if err != nil {
		return err
	}

	files, err := filepath.Glob(filepath.Join(cf.dir, "tests", "*.json"))
	if err != nil {
		return err
	}
	sort.Strings(files)
	if len(files) == 0 {
		return errors.New("no test files found under tests/*.json")
	}

	passed, failed := 0, 0
	for _, f := range files {
		raw, rerr := os.ReadFile(f)
		if rerr != nil {
			return rerr
		}
		var suite testSuiteFile
		if uerr := json.Unmarshal(raw, &suite); uerr != nil {
			return fmt.Errorf("%s: %w", f, uerr)
		}
		for _, tc := range suite.Tests {
			method := tc.Method
			if method == "" {
				method = http.MethodGet
			}
			var reqBody []byte
			if len(tc.Body) > 0 && string(tc.Body) != "null" {
				reqBody = tc.Body
			}
			targetURL := serverURL + tc.Path
			if strings.HasPrefix(tc.Path, "http://") || strings.HasPrefix(tc.Path, "https://") {
				targetURL = tc.Path
			}
			resp, derr := doHTTP(client, method, targetURL, tok, reqBody, tc.Headers)
			if derr != nil {
				failed++
				fmt.Fprintf(stdout, "FAIL %s (%s): %v\n", tc.Name, filepath.Base(f), derr)
				continue
			}
			respBody, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()

			ok := true
			if tc.ExpectStatus != 0 && resp.StatusCode != tc.ExpectStatus {
				ok = false
				fmt.Fprintf(stdout, "FAIL %s (%s): status %d want %d (body: %s)\n",
					tc.Name, filepath.Base(f), resp.StatusCode, tc.ExpectStatus, strings.TrimSpace(string(respBody)))
			} else if tc.ExpectContains != "" && !strings.Contains(string(respBody), tc.ExpectContains) {
				ok = false
				fmt.Fprintf(stdout, "FAIL %s (%s): response missing %q\n", tc.Name, filepath.Base(f), tc.ExpectContains)
			}
			if ok {
				passed++
				fmt.Fprintf(stdout, "PASS %s (%s)\n", tc.Name, filepath.Base(f))
			} else {
				failed++
			}
		}
	}
	fmt.Fprintf(stdout, "Summary: %d passed, %d failed\n", passed, failed)
	if failed > 0 {
		return fmt.Errorf("%d solution test(s) failed", failed)
	}
	return nil
}

func printPlan(w io.Writer, p designPlan) {
	if len(p.Changes) == 0 {
		fmt.Fprintln(w, "No design changes.")
		return
	}
	for _, c := range p.Changes {
		sym := "~"
		switch c.Action {
		case "create":
			sym = "+"
		case "delete":
			sym = "-"
		}
		if c.Detail != "" {
			fmt.Fprintf(w, "  %s [%s] %s (%s)\n", sym, c.Kind, c.Target, c.Detail)
		} else {
			fmt.Fprintf(w, "  %s [%s] %s\n", sym, c.Kind, c.Target)
		}
	}
	fmt.Fprintf(w, "Plan: %d to create, %d to update, %d to delete (%d destructive)\n",
		p.Summary.Creates, p.Summary.Updates, p.Summary.Deletes, p.Summary.Destructive)
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}
