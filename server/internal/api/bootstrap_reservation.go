package api

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base32"
	"encoding/json"
	"log"
	"net/http"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/file4base/file4base-app/server/internal/auth"
	"github.com/file4base/file4base-app/server/internal/clientip"
	"github.com/file4base/file4base-app/server/internal/control"
	"github.com/file4base/file4base-app/server/internal/dbal"
	"github.com/file4base/file4base-app/server/internal/telemetry"
)

// bootstrapReservation keeps the bootstrap database names from being taken
// by just anyone (#236). The first owner of FILE4BASE_ADMIN_DATABASE, or of
// the database of a FILE4BASE_SUPER_OWNER seed, becomes a server
// administrator, so creating, cloning or migrating into such a database is
// reserved to a super-owner, or to the operator, who proves it with the
// setup code the server prints in its log (or reads from
// FILE4BASE_SETUP_CODE). A fresh install bootstraps with that code.
type bootstrapReservation struct {
	adminDatabase string
	// databases maps each reserved database to its seeded usernames.
	databases map[string][]string
	// code is the server's setup code, shared with the first-run setup of
	// the console (spec 6.2).
	code    *setupCode
	printed atomic.Bool
	// cutover lifts the reservation: once the legacy sources are retired
	// (spec section 5), owning these databases confers nothing.
	cutover *legacyCutover
}

// minSetupCodeLength is the length of the random code; a shorter
// FILE4BASE_SETUP_CODE could be guessed through the public creation route.
const minSetupCodeLength = 16

// setupThrottleFactor is how many more wrong FILE4BASE_SETUP_CODE codes the
// whole server takes than one client address before it refuses every code
// for a while.
const setupThrottleFactor = 5

// setupThrottleAllKey is the setup throttle's key for every client at once.
const setupThrottleAllKey = "*"

// setupCode is the server's one-time setup code: the first-run setup of the
// console (spec 6.2) and the reserved bootstrap databases (#236) take the
// same one, and count wrong codes together. It is FILE4BASE_SETUP_CODE when
// that is long enough, never printed then, and a random code otherwise,
// drawn at every start. Wrong codes never change it: anyone could then
// make the code the operator has just read stop working.
type setupCode struct {
	mu      sync.Mutex
	code    string // normalized
	fromEnv bool   // the code is FILE4BASE_SETUP_CODE: never print it

	// byClient counts wrong codes per client address. all counts them for
	// the whole server, for a FILE4BASE_SETUP_CODE code only (nil
	// otherwise). Both are nil until limit is called.
	byClient *auth.LoginThrottle
	all      *auth.LoginThrottle
	clientIP *clientip.Resolver
}

// setupCheck is the outcome of a setup code given by a client.
type setupCheck int

const (
	setupCodeAccepted setupCheck = iota
	setupCodeWrong
	setupCodeLockedOut
)

// newSetupCode reads FILE4BASE_SETUP_CODE. An empty or too short value is
// replaced by a random code.
func newSetupCode(env string) *setupCode {
	c := &setupCode{code: normalizeSetupCode(env)}
	switch {
	case len(c.code) >= minSetupCodeLength:
		c.fromEnv = true
	case c.code != "":
		log.Printf("Bootstrap: FILE4BASE_SETUP_CODE is ignored: it needs at least %d letters or digits; a random setup code is used instead", minSetupCodeLength)
		fallthrough
	default:
		c.code = randomSetupCode()
	}
	return c
}

// matches compares a given code with the current one, in constant time.
func (c *setupCode) matches(given string) bool {
	if c == nil {
		return false
	}
	given = normalizeSetupCode(given)
	c.mu.Lock()
	code := c.code
	c.mu.Unlock()
	return code != "" && given != "" && subtle.ConstantTimeCompare([]byte(given), []byte(code)) == 1
}

// limit throttles wrong codes with the limits of the sign-in throttle.
//
// A random code has 80 bits and each address gets a few guesses per
// lockout, so guessing it is hopeless: the right one is always accepted,
// and a client locked out only has its wrong codes refused. There is no
// server-wide lockout, which anyone could keep tripping; behind a proxy that is not trusted
// (FILE4BASE_TRUSTED_PROXIES), every client has the proxy's address.
//
// FILE4BASE_SETUP_CODE never changes and may be weaker, so a lockout of the
// client, or of the whole server after setupThrottleFactor times as many
// wrong codes, refuses even the right one until it ends.
func (c *setupCode) limit(throttle *auth.LoginThrottle, resolver *clientip.Resolver) {
	c.byClient = throttle.Like(1)
	if c.fromEnv {
		c.all = throttle.Like(setupThrottleFactor)
	}
	c.clientIP = resolver
}

// check checks a code given by the client of r, at the setup page or for a
// reserved database. A wrong code counts against the client; an empty one
// is no guess and counts for nothing. A counted wrong code that locks the client out is
// setupCodeWrong with the lockout's duration; setupCodeLockedOut is a code
// refused, uncounted, because the client or the server is locked out.
func (c *setupCode) check(r *http.Request, given string) (setupCheck, time.Duration) {
	ip, _, _ := extractClientSessionMeta(r, c.clientIP)
	if c.fromEnv {
		for _, t := range []struct {
			throttle *auth.LoginThrottle
			key      string
		}{{c.byClient, ip}, {c.all, setupThrottleAllKey}} {
			if ok, retryAfter := t.throttle.Allow(t.key); !ok {
				return setupCodeLockedOut, retryAfter
			}
		}
	}
	if c.matches(given) {
		c.byClient.Succeed(ip)
		return setupCodeAccepted, 0
	}
	if normalizeSetupCode(given) == "" {
		return setupCodeWrong, 0
	}
	if ok, retryAfter := c.byClient.Allow(ip); !ok {
		return setupCodeLockedOut, retryAfter
	}
	lockedClient, retryClient := c.byClient.Fail(ip)
	lockedAll, retryAll := c.all.Fail(setupThrottleAllKey)
	if lockedClient || lockedAll {
		return setupCodeWrong, max(retryClient, retryAll)
	}
	return setupCodeWrong, 0
}

// grouped is the current code as printed.
func (c *setupCode) grouped() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return groupedSetupCode(c.code)
}

// logStartup prints the setup code while the server is not set up: the
// control store was read and holds no active administer_server account. A
// store that cannot be read prints no code.
func (c *setupCode) logStartup(store *control.Store) {
	if store == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	n, err := store.CountActiveAdministrators(ctx)
	if err != nil {
		log.Printf("Setup: the server accounts could not be read, so the setup state is unknown: %v", err)
		return
	}
	if n > 0 {
		return
	}
	if c.fromEnv {
		log.Printf("Setup: this server has no administrator yet. Open /admin/ and enter the FILE4BASE_SETUP_CODE setup code to create the first one")
		return
	}
	log.Printf("Setup: this server has no administrator yet. Open /admin/ and enter this setup code to create the first one (it changes at every start): %s", c.grouped())
}

// newBootstrapReservation reserves the admin database and the databases of
// the seeds ("database:username"; malformed entries are ignored, as by
// ConfigureSuperOwner). code is the server's setup code.
func newBootstrapReservation(adminDatabase string, seeds []string, code *setupCode) *bootstrapReservation {
	b := &bootstrapReservation{databases: map[string][]string{}, code: code}
	if db := strings.ToLower(strings.TrimSpace(adminDatabase)); db != "" {
		b.adminDatabase = db
		b.databases[db] = nil
	}
	for _, raw := range seeds {
		db, user, ok := strings.Cut(raw, ":")
		db, user = strings.ToLower(strings.TrimSpace(db)), strings.ToLower(strings.TrimSpace(user))
		if ok && db != "" && user != "" {
			b.databases[db] = append(b.databases[db], user)
		}
	}
	return b
}

// randomSetupCode returns 80 random bits as 16 base32 characters.
func randomSetupCode() string {
	buf := make([]byte, 10)
	if _, err := rand.Read(buf); err != nil {
		panic("file4base: no randomness for the setup code: " + err.Error())
	}
	return base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(buf)
}

// normalizeSetupCode ignores case, spaces and dashes, so the grouped form
// printed in the log can be typed as is.
func normalizeSetupCode(code string) string {
	return strings.Map(func(r rune) rune {
		if r == '-' || r == ' ' || r == '\t' {
			return -1
		}
		return r
	}, strings.ToUpper(strings.TrimSpace(code)))
}

// groupedSetupCode is the code as printed: XXXX-XXXX-XXXX-XXXX.
func groupedSetupCode(code string) string {
	var parts []string
	for len(code) > 4 {
		parts = append(parts, code[:4])
		code = code[4:]
	}
	return strings.Join(append(parts, code), "-")
}

// reserved reports whether database is a legacy name. It stays reserved after
// the legacy cutover, while it is configured: a database owner who created it
// then would become a server administrator again were the cutover's record
// lost (a control store restored from before it).
func (b *bootstrapReservation) reserved(database string) bool {
	if b == nil {
		return false
	}
	_, ok := b.databases[strings.ToLower(strings.TrimSpace(database))]
	return ok
}

// codeMatches checks the setup code given for a reserved database. With
// nothing reserved, no code is accepted here. It counts nothing: allow
// decides, and counts a wrong code.
func (b *bootstrapReservation) codeMatches(code string) bool {
	return b != nil && len(b.databases) > 0 && !b.retired() && b.code.matches(code)
}

// logStartup prints the setup code when a reserved database does not exist
// yet, so that the operator can create it.
func (b *bootstrapReservation) logStartup(dbMgr *dbal.MultiDatabaseManager) {
	if b == nil || len(b.databases) == 0 || dbMgr == nil || b.retired() {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var missing []string
	for db := range b.databases {
		if _, exists, err := dbMgr.LookupDatabase(ctx, db); err != nil || !exists {
			missing = append(missing, db)
		}
	}
	if len(missing) == 0 {
		return
	}
	sort.Strings(missing)
	b.printCode("database(s) " + strings.Join(missing, ", ") + " reserved for server administrators do not exist yet")
}

// retired reports whether the legacy cutover happened in this process or was
// read at start. After it the server is set up, so the setup code creates no
// reserved database: a server administrator does.
func (b *bootstrapReservation) retired() bool {
	return b.cutover != nil && b.cutover.done.Load()
}

// printCode logs the setup code once (never a FILE4BASE_SETUP_CODE one).
func (b *bootstrapReservation) printCode(why string) {
	if b.code.fromEnv {
		log.Printf("Bootstrap: %s; create them with the FILE4BASE_SETUP_CODE setup code", why)
		b.printed.Store(true)
		return
	}
	if b.printed.Swap(true) {
		return
	}
	log.Printf("Bootstrap: %s. To create one without a super-owner, enter this setup code (valid until restart): %s", why, b.code.grouped())
}

// allow reports whether the caller may create the database with ownerUser as
// its first owner (ownerField names that request field). A super-owner always
// may; with acceptsCode, so may whoever gives the setup code, but then the
// first owner of a seeded database must be one of its seeded accounts, or
// nobody could create them later. It writes the problem otherwise.
func (b *bootstrapReservation) allow(w http.ResponseWriter, r *http.Request, database, ownerUser, ownerField, code string, acceptsCode bool) bool {
	if !b.reserved(database) {
		return true
	}
	database = strings.ToLower(strings.TrimSpace(database))
	if sess, ok := auth.FromContext(r.Context()); ok && sess.SuperOwner {
		return true
	}
	// After the legacy cutover the server is set up: no setup code is taken.
	acceptsCode = acceptsCode && !b.retired()
	result := setupCodeWrong
	if acceptsCode && len(b.databases) > 0 {
		var retryAfter time.Duration
		result, retryAfter = b.code.check(r, code)
		if result == setupCodeLockedOut || retryAfter > 0 {
			writeLockedOut(w, r, retryAfter)
			return false
		}
	}
	if result == setupCodeAccepted {
		seeded := b.databases[database]
		owner := strings.ToLower(strings.TrimSpace(ownerUser))
		if database != b.adminDatabase && len(seeded) > 0 && !slices.Contains(seeded, owner) {
			telemetry.WriteValidationProblem(w, r, "The first owner of a reserved database must be its super-owner", []telemetry.InvalidParam{
				{Name: ownerField, Reason: "FILE4BASE_SUPER_OWNER seeds " + strings.Join(seeded, ", ") + " for database '" + database + "'; create it with that owner"},
			})
			return false
		}
		log.Printf("Bootstrap: setup code accepted for reserved database %q", database)
		return true
	}
	if acceptsCode && !b.printed.Load() {
		b.printCode("database " + database + " reserved for server administrators was requested")
	}
	detail := "database '" + database + "' is reserved: its owners become server administrators " +
		"(FILE4BASE_ADMIN_DATABASE / FILE4BASE_SUPER_OWNER), so only a super-owner can create it"
	switch {
	case b.retired():
		detail = "database '" + database + "' is reserved while FILE4BASE_ADMIN_DATABASE or FILE4BASE_SUPER_OWNER names it, " +
			"so only a server administrator can create it; remove the variable to release the name"
	case acceptsCode && strings.TrimSpace(code) != "":
		detail = "the setup code is not valid; it is printed in the server log"
	case acceptsCode:
		detail += ", or enter the setup code printed in the server log"
	}
	w.Header().Set("Content-Type", "application/problem+json; charset=utf-8")
	w.WriteHeader(http.StatusForbidden)
	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"type":                telemetry.DefaultTypeForStatus(http.StatusForbidden),
		"title":               "Reserved Database",
		"status":              http.StatusForbidden,
		"detail":              detail,
		"instance":            r.URL.Path,
		"trace_id":            telemetry.TraceIDFromContext(r.Context()),
		"reserved_database":   database,
		"setup_code_required": acceptsCode,
	})
	return false
}
