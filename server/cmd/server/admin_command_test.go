package main

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/file4base/file4base-app/server/internal/control"
	"github.com/file4base/file4base-app/server/internal/dbal"
	"github.com/file4base/file4base-app/server/internal/testdb"
)

// adminRun runs a host command against the control store identified by prefix
// and dsn and returns its exit status, standard output and error, and audit lines.
func adminRun(t *testing.T, dsn, prefix, stdin string, terminal []string, args ...string) (int, string, string, []string) {
	t.Helper()
	var out, errOut bytes.Buffer
	var audit []string
	cio := adminCommandIO{
		Stdin: strings.NewReader(stdin), Stdout: &out, Stderr: &errOut,
		Audit:         func(line string) { audit = append(audit, line) },
		Engine:        string(testdb.Engine()),
		DatabaseURL:   dsn,
		ControlPrefix: prefix,
	}
	if terminal != nil {
		cio.ReadPassword = func() (string, error) {
			if len(terminal) == 0 {
				return "", errors.New("no more input")
			}
			p := terminal[0]
			terminal = terminal[1:]
			return p, nil
		}
	}
	code := runAdminCommand(args, cio)
	return code, out.String(), errOut.String(), audit
}

func newTestControlStore(t *testing.T) (string, string, *control.Store) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	dsn := testdb.AdminDSN()
	mgr, err := dbal.NewMultiDatabaseManager(testdb.Engine(), dsn)
	if err != nil {
		testdb.Unavailable(t, "admin_command test manager:", err)
	}
	drv, err := mgr.GetDriver(ctx, mgr.DefaultDatabase())
	if err != nil {
		_ = mgr.Close()
		testdb.Unavailable(t, "admin_command test database unavailable:", err)
	}
	if err := drv.Ping(ctx); err != nil {
		_ = mgr.Close()
		testdb.Unavailable(t, "admin_command test database ping failed:", err)
	}
	prefix := control.RandomTestPrefix()
	store, err := control.OpenWithPrefix(ctx, mgr, prefix)
	if err != nil {
		_ = mgr.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cleanCtx, cleanCancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cleanCancel()
		_ = store.DropTables(cleanCtx)
		_ = store.Close()
		_ = mgr.Close()
	})
	return dsn, prefix, store
}

// create-admin makes the first administrator once; reset-password then
// recovers it, and the running server's store sees the new revision.
func TestAdminCommands(t *testing.T) {
	ctx := context.Background()
	dsn, prefix, store := newTestControlStore(t)

	code, out, errOut, audit := adminRun(t, dsn, prefix, "", []string{"first-pass-1", "first-pass-1"}, "create-admin", "Boss")
	if code != 0 || !strings.Contains(out, "created with administer_server") || len(audit) != 1 || !strings.Contains(audit[0], "by host") {
		t.Fatalf("create-admin: code %d out %q err %q audit %v", code, out, errOut, audit)
	}
	if strings.Contains(audit[0], "first-pass-1") || strings.Contains(out, "first-pass-1") {
		t.Fatalf("the password was written: %q %v", out, audit)
	}
	acc, err := store.AuthenticateServerAccount(ctx, "boss", "first-pass-1")
	if err != nil {
		t.Fatalf("the first administrator does not sign in: %v", err)
	}

	code, _, errOut, _ = adminRun(t, dsn, prefix, "", nil, "create-admin", "--generate", "Other")
	if code == 0 || !strings.Contains(errOut, "already has an active administrator") {
		t.Fatalf("second create-admin: code %d err %q", code, errOut)
	}

	// The account is disabled from the API meanwhile; recovery enables it.
	if _, err := store.CreateServerAccount(ctx, control.NewServerAccount{Name: "Spare", Password: "spare-pass-1", Roles: []string{control.RoleAdministerServer}}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.UpdateServerAccount(ctx, acc.ID, control.AnyRevision, control.ServerAccountChanges{Active: ptr(false)}); err != nil {
		t.Fatal(err)
	}
	code, out, errOut, audit = adminRun(t, dsn, prefix, "piped-pass-1\n", nil, "reset-password", "boss", "--password-stdin", "--enable")
	if code != 0 || !strings.Contains(out, "enabled") || len(audit) != 1 {
		t.Fatalf("reset-password: code %d out %q err %q audit %v", code, out, errOut, audit)
	}
	after, err := store.AuthenticateServerAccount(ctx, "boss", "piped-pass-1")
	if err != nil {
		t.Fatalf("the new password does not sign in: %v", err)
	}
	if after.Revision <= acc.Revision {
		t.Errorf("revision %d after recovery, was %d: open sessions would survive", after.Revision, acc.Revision)
	}
	if after.MustChangePassword {
		t.Error("a password chosen at the host is not to be changed")
	}

	// The output holds the generated password: failures never print it.
	code, out, _, audit = adminRun(t, dsn, prefix, "", nil, "reset-password", "--generate", "spare")
	if code != 0 || !strings.Contains(out, "Password: ") {
		t.Fatalf("--generate: code %d", code)
	}
	generated := strings.TrimSpace(strings.SplitN(strings.SplitN(out, "Password: ", 2)[1], "\n", 2)[0])
	if len(generated) != 20 {
		t.Fatalf("generated password of %d characters, want 20", len(generated))
	}
	spare, err := store.AuthenticateServerAccount(ctx, "spare", generated)
	if err != nil {
		t.Fatalf("the generated password does not sign in: %v", err)
	}
	if !spare.MustChangePassword || !strings.Contains(out, "must be changed at the next sign-in") {
		t.Error("a generated password is to be changed at the next sign-in")
	}
	if len(audit) != 1 || !strings.Contains(audit[0], "to be changed at the next sign-in") || strings.Contains(audit[0], generated) {
		t.Error("the log line says the password is to be changed, without the password")
	}

	// Each command is in the control store's audit, newest first, without
	// a password.
	events, err := store.ListHostEvents(ctx)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"reset-password Spare", "reset-password Boss", "create-admin Boss"}
	if len(events) != len(want) {
		t.Fatalf("%d host events, want %d", len(events), len(want))
	}
	for i, ev := range events {
		if ev.Action+" "+ev.AccountName != want[i] {
			t.Errorf("host event %d is %q %q, want %q", i, ev.Action, ev.AccountName, want[i])
		}
		if strings.Contains(ev.Details, generated) || strings.Contains(ev.Details, "pass-1") {
			t.Errorf("host event %d holds a password", i)
		}
	}
	if !strings.Contains(events[0].Details, "to be changed at the next sign-in") || !strings.Contains(events[1].Details, "enabled") {
		t.Errorf("host events do not say what changed: %+v", events)
	}
}

// A first administrator created with a generated password changes it at the
// first sign-in; one the person at the host typed does not.
func TestAdminCommandCreateAdminGeneratedMustBeChanged(t *testing.T) {
	dsn, prefix, store := newTestControlStore(t)
	code, out, errOut, _ := adminRun(t, dsn, prefix, "", nil, "create-admin", "--generate", "Boss")
	if code != 0 || !strings.Contains(out, "Password: ") {
		t.Fatalf("create-admin --generate: code %d err %q", code, errOut)
	}
	generated := strings.TrimSpace(strings.SplitN(strings.SplitN(out, "Password: ", 2)[1], "\n", 2)[0])
	acc, err := store.AuthenticateServerAccount(context.Background(), "boss", generated)
	if err != nil {
		t.Fatalf("the generated password does not sign in: %v", err)
	}
	if !acc.MustChangePassword || !strings.Contains(out, "must be changed at the next sign-in") {
		t.Error("a generated first password is to be changed at the first sign-in")
	}
}

// The commands refuse what they cannot do safely: a missing store (never
// created), missing DATABASE_URL, a password as an argument or with no way to
// ask for it, mismatched passwords, an unknown account.
func TestAdminCommandRefusals(t *testing.T) {
	dsn, prefix, _ := newTestControlStore(t)
	missingPrefix := control.RandomTestPrefix()
	for _, tc := range []struct {
		name, dsn, prefix, stdin, want string
		terminal                       []string
		args                           []string
	}{
		{"missing store", dsn, missingPrefix, "", "no control store", nil, []string{"create-admin", "--generate", "Boss"}},
		{"missing dsn", "", prefix, "", "DATABASE_URL must name", nil, []string{"create-admin", "--generate", "Boss"}},
		{"password as argument", dsn, prefix, "", "exactly one account name", nil, []string{"reset-password", "boss", "secret-pass"}},
		{"no terminal", dsn, prefix, "", "no terminal", nil, []string{"reset-password", "boss"}},
		{"passwords differ", dsn, prefix, "", "differ", []string{"one-pass-123", "two-pass-123"}, []string{"create-admin", "Boss"}},
		{"empty stdin", dsn, prefix, "\n", "no password", nil, []string{"reset-password", "--password-stdin", "boss"}},
		{"both sources", dsn, prefix, "", "not both", nil, []string{"reset-password", "--password-stdin", "--generate", "boss"}},
		{"unknown account", dsn, prefix, "", "no server account named", nil, []string{"reset-password", "--generate", "nobody"}},
		{"reset flags on create", dsn, prefix, "", "belong to reset-password", nil, []string{"create-admin", "--grant-admin", "--generate", "Boss"}},
		{"unknown flag", dsn, prefix, "", "flag provided but not defined", nil, []string{"reset-password", "--force", "boss"}},
	} {
		code, out, errOut, audit := adminRun(t, tc.dsn, tc.prefix, tc.stdin, tc.terminal, tc.args...)
		if code == 0 || !strings.Contains(errOut, tc.want) || len(audit) != 0 || out != "" {
			t.Errorf("%s: code %d out %q err %q audit %v, want a refusal saying %q", tc.name, code, out, errOut, audit, tc.want)
		}
	}
}

func TestIsAdminCommand(t *testing.T) {
	for args, want := range map[string]bool{"reset-password boss": true, "create-admin x": true, "": false, "serve": false} {
		if got := isAdminCommand(strings.Fields(args)); got != want {
			t.Errorf("isAdminCommand(%q) = %v", args, got)
		}
	}
}

func ptr[T any](v T) *T { return &v }
