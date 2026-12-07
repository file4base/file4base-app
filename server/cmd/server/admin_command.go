package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"golang.org/x/term"

	"github.com/file4base/file4base-app/server/internal/control"
	"github.com/file4base/file4base-app/server/internal/dbal"
)

// The host's recovery commands (docs/specs/server_access_model.md, 6.2):
//
//	docker exec -it file4base-api /app/server reset-password [flags] <name>
//	docker exec -it file4base-api /app/server create-admin [flags] <name>
//
// They write to the control store directly, so they need access to the host
// and add nothing to the web. They run while the server runs: the store takes
// one writer at a time, and the server reads the account's new revision on
// its next request.

const adminCommandUsage = `Usage:
  /app/server reset-password [--password-stdin | --generate] [--enable] [--grant-admin] <name>
  /app/server create-admin [--password-stdin | --generate] <name>

reset-password sets a server account's password and ends its open sessions.
  --enable        also reactivates the account
  --grant-admin   also gives it the administer_server role
create-admin creates the first server administrator, for a server that has none.

The password is asked twice on a terminal. --password-stdin reads it from the
first line of standard input; --generate prints a new random one, which
reset-password makes the account change at its next sign-in. It is never
taken as an argument. DB_ENGINE and DATABASE_URL locate the control store,
as for the server.
`

// adminCommandIO is what a command reads and writes, so tests can run it.
type adminCommandIO struct {
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
	// ReadPassword reads one line without echo from a terminal; nil when
	// standard input is not a terminal.
	ReadPassword func() (string, error)
	// Audit records what was done in the server's log.
	Audit func(line string)
	// Engine, DatabaseURL, and ControlPrefix identify the control store.
	Engine        string
	DatabaseURL   string
	ControlPrefix string
}

// isAdminCommand reports whether the server was started to run a command.
func isAdminCommand(args []string) bool {
	return len(args) > 0 && (args[0] == "reset-password" || args[0] == "create-admin")
}

// runAdminCommand runs one host command and returns the exit status.
func runAdminCommand(args []string, cio adminCommandIO) int {
	cmd := args[0]
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fromStdin := fs.Bool("password-stdin", false, "")
	generate := fs.Bool("generate", false, "")
	enable := fs.Bool("enable", false, "")
	grantAdmin := fs.Bool("grant-admin", false, "")
	// Flags may come before or after the name.
	var flags, names []string
	for _, a := range args[1:] {
		if strings.HasPrefix(a, "-") {
			flags = append(flags, a)
		} else {
			names = append(names, a)
		}
	}
	fail := func(format string, a ...any) int {
		fmt.Fprintf(cio.Stderr, "%s: "+format+"\n", append([]any{cmd}, a...)...)
		return 1
	}
	if err := fs.Parse(flags); err != nil {
		fmt.Fprint(cio.Stderr, adminCommandUsage)
		return fail("%v", err)
	}
	if len(names) != 1 {
		fmt.Fprint(cio.Stderr, adminCommandUsage)
		return fail("give exactly one account name")
	}
	if cmd == "create-admin" && (*enable || *grantAdmin) {
		return fail("--enable and --grant-admin belong to reset-password")
	}
	if *fromStdin && *generate {
		return fail("choose --password-stdin or --generate, not both")
	}
	name := names[0]

	// Never create a store: one missing here is not the server's, and an
	// account written to it would reach nothing.
	dsn := strings.TrimSpace(cio.DatabaseURL)
	if dsn == "" {
		return fail("DATABASE_URL must name the engine's administrative database")
	}
	engineName := strings.TrimSpace(cio.Engine)
	if engineName == "" {
		engineName = string(dbal.DefaultEngine)
	}
	engineType, err := dbal.ParseEngineType(engineName)
	if err != nil {
		return fail("invalid DB_ENGINE: %v", err)
	}
	mgr, err := dbal.NewMultiDatabaseManager(engineType, dsn)
	if err != nil {
		return fail("invalid DATABASE_URL: %v", err)
	}
	defer mgr.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	store, err := control.OpenExisting(ctx, mgr, cio.ControlPrefix)
	if errors.Is(err, control.ErrControlStoreMissing) {
		return fail("no control store (%s): start the server first or run the command against its database", dbal.ControlDatabaseName)
	}
	if err != nil {
		return fail("cannot open the control store (%s): %v", dbal.ControlDatabaseName, err)
	}
	defer store.Close()

	password, generated, err := adminCommandPassword(*fromStdin, *generate, cio)
	if err != nil {
		return fail("%v", err)
	}

	// A generated password was printed, so it is changed at the first
	// sign-in; one the person at the host chose is not. What changed is
	// audited in the control store with the change itself (host events).
	var acc *control.ServerAccount
	var done []string
	switch cmd {
	case "create-admin":
		done = []string{"created with administer_server"}
		if generated {
			done = append(done, "to be changed at the first sign-in")
		}
		acc, err = store.CreateFirstAdministratorFromHost(ctx, name, password, generated, done)
		switch {
		case errors.Is(err, control.ErrAlreadySetUp):
			return fail("this server already has an active administrator; use reset-password %s --grant-admin to recover an account", name)
		case errors.Is(err, control.ErrServerAccountExists):
			return fail("a server account named %q exists; use reset-password %s --enable --grant-admin", name, name)
		}
	default:
		done = []string{"password set", "open sessions ended"}
		if generated {
			done = append(done, "to be changed at the next sign-in")
		}
		if *enable {
			done = append(done, "enabled")
		}
		if *grantAdmin {
			done = append(done, "holds administer_server")
		}
		acc, err = store.RecoverServerAccount(ctx, name, control.ServerAccountRecovery{
			Password: password, MustChangePassword: generated, Enable: *enable, GrantAdmin: *grantAdmin, HostDetails: done})
		if errors.Is(err, control.ErrServerAccountNotFound) {
			return fail("no server account named %q", name)
		}
	}
	if err != nil {
		return fail("%v", err)
	}

	cio.Audit(fmt.Sprintf("server_access: %s %q (id %s) by host: %s; revision %d",
		cmd, acc.Name, acc.ID, strings.Join(done, ", "), acc.Revision))
	fmt.Fprintf(cio.Stdout, "%s: %s: %s.\n", cmd, acc.Name, strings.Join(done, ", "))
	if generated {
		fmt.Fprintf(cio.Stdout, "Password: %s\n", password)
		if acc.MustChangePassword {
			fmt.Fprintf(cio.Stdout, "It is shown only now, and must be changed at the next sign-in, in the console (/admin/).\n")
		} else {
			fmt.Fprintf(cio.Stdout, "It is shown only now; change it after signing in.\n")
		}
	}
	if !acc.Active {
		fmt.Fprintf(cio.Stdout, "The account is disabled: add --enable to sign in with it.\n")
	}
	return 0
}

// adminCommandPassword gets the new password: generated, from the first
// line of standard input, or asked twice on a terminal.
func adminCommandPassword(fromStdin, generate bool, cio adminCommandIO) (password string, generated bool, err error) {
	switch {
	case generate:
		p, err := generatePassword()
		return p, true, err
	case fromStdin:
		line, err := bufio.NewReader(cio.Stdin).ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return "", false, err
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			return "", false, errors.New("standard input holds no password")
		}
		return line, false, nil
	case cio.ReadPassword == nil:
		return "", false, errors.New("no terminal to ask for the password: run with docker exec -it, or use --password-stdin or --generate")
	}
	fmt.Fprint(cio.Stderr, "New password: ")
	first, err := cio.ReadPassword()
	fmt.Fprintln(cio.Stderr)
	if err != nil {
		return "", false, err
	}
	fmt.Fprint(cio.Stderr, "Again: ")
	second, err := cio.ReadPassword()
	fmt.Fprintln(cio.Stderr)
	if err != nil {
		return "", false, err
	}
	if first == "" {
		return "", false, errors.New("the password is empty")
	}
	if first != second {
		return "", false, errors.New("the passwords differ")
	}
	return first, false, nil
}

// generatedPasswordAlphabet leaves out letters and digits read alike (0/O, 1/l/I).
const generatedPasswordAlphabet = "abcdefghijkmnpqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789"

// generatePassword returns 20 random characters, about 115 bits.
func generatePassword() (string, error) {
	b := make([]byte, 20)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	out := make([]byte, len(b))
	for i, v := range b {
		out[i] = generatedPasswordAlphabet[int(v)%len(generatedPasswordAlphabet)]
	}
	return string(out), nil
}

// mainAdminCommand runs a host command with the process's terminal and
// environment, and exits.
func mainAdminCommand(args []string) {
	cio := adminCommandIO{
		Stdin: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr,
		Audit:       auditToServerLog,
		Engine:      os.Getenv("DB_ENGINE"),
		DatabaseURL: os.Getenv("DATABASE_URL"),
	}
	if fd := int(os.Stdin.Fd()); term.IsTerminal(fd) {
		cio.ReadPassword = func() (string, error) {
			b, err := term.ReadPassword(fd)
			return string(b), err
		}
	}
	os.Exit(runAdminCommand(args, cio))
}

// auditToServerLog writes the line to the server's log: in a container, the
// output of process 1, which docker logs shows; otherwise standard error.
func auditToServerLog(line string) {
	stamped := time.Now().Format("2006/01/02 15:04:05") + " " + line + "\n"
	if os.Getpid() != 1 {
		if f, err := os.OpenFile("/proc/1/fd/1", os.O_WRONLY|os.O_APPEND, 0); err == nil {
			_, werr := f.WriteString(stamped)
			_ = f.Close()
			if werr == nil {
				return
			}
		}
	}
	fmt.Fprint(os.Stderr, stamped)
}
