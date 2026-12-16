package auth

import (
	"sort"
	"strings"
	"sync"
	"time"
)

// LoginThrottleKey identifies who is trying to authenticate: the account
// (database + username) and where from (client address). Keying on both
// means one attacker cannot lock a victim out of their own account from
// elsewhere, while still capping guesses per account and per source. Every
// sign-in path keys the same way, so they share one counter per account.
func LoginThrottleKey(database, username, clientIP string) string {
	return strings.ToLower(strings.TrimSpace(database)) + "\x00" +
		strings.ToLower(strings.TrimSpace(username)) + "\x00" + clientIP
}

// ServerAccountThrottleKey is the throttle key of a server account's sign-in:
// the account and the client address, server wide. A server account's
// password opens every database it reaches, so its failed attempts count
// once for all of them, not once per database: guesses do not multiply with
// the number of databases, which anyone may add while public creation is on.
// No database key can be equal to it, as no database name is empty.
func ServerAccountThrottleKey(username, clientIP string) string {
	return LoginThrottleKey("", username, clientIP)
}

// LoginThrottle slows down password guessing. It counts the failed attempts
// against each key (a database + username + client address) and, once too
// many have failed in a row, refuses further attempts for a lockout window.
// A successful attempt clears the counter.
//
// It is in-memory and per-process: it does not survive a restart and is not
// shared between replicas, which is enough to blunt online guessing without a
// store. Keys are swept once they are usable again, so the map cannot grow
// without bound.
const defaultMaxThrottleEntries = 10000

type LoginThrottle struct {
	max        int
	window     time.Duration
	lockout    time.Duration
	maxEntries int
	nowFn      func() time.Time
	// freshAfterLockout makes the first failure after an expired lockout
	// start a new count. The sign-in throttle keeps the count, so one more
	// failure locks the key out again.
	freshAfterLockout bool
	mu                sync.Mutex
	attempts          map[string]*attemptRecord
}

type attemptRecord struct {
	count       int
	firstFailed time.Time
	lockedUntil time.Time
}

// NewLoginThrottle allows max failures in a row before locking a key out for
// lockout; a gap of window with no failure forgets the earlier ones. max <= 0
// disables it (every attempt is allowed).
func NewLoginThrottle(max int, window, lockout time.Duration) *LoginThrottle {
	return &LoginThrottle{
		max:        max,
		window:     window,
		lockout:    lockout,
		maxEntries: defaultMaxThrottleEntries,
		nowFn:      time.Now,
		attempts:   make(map[string]*attemptRecord),
	}
}

// Like returns an empty throttle with the limits of t, its number of failures
// multiplied by factor, for another kind of attempt that must count apart
// (the setup code, #200). Once its lockout has expired, a key starts a new
// count, so a single failure cannot lock it out again. A nil or disabled t
// gives a disabled one.
func (t *LoginThrottle) Like(factor int) *LoginThrottle {
	if t == nil || t.max <= 0 {
		return NewLoginThrottle(0, 0, 0)
	}
	if factor < 1 {
		factor = 1
	}
	like := NewLoginThrottle(t.max*factor, t.window, t.lockout)
	like.nowFn = t.nowFn
	if t.maxEntries > 0 {
		like.maxEntries = t.maxEntries
	}
	like.freshAfterLockout = true
	return like
}

// Allow reports whether an attempt on key may proceed, and for how long it is
// locked out otherwise.
func (t *LoginThrottle) Allow(key string) (allowed bool, retryAfter time.Duration) {
	if t == nil || t.max <= 0 {
		return true, 0
	}
	now := t.nowFn()
	t.mu.Lock()
	defer t.mu.Unlock()
	rec := t.attempts[key]
	if rec == nil {
		return true, 0
	}
	if !rec.lockedUntil.IsZero() && now.Before(rec.lockedUntil) {
		return false, rec.lockedUntil.Sub(now)
	}
	// The window since the first failure has passed with no lockout: forget it.
	if rec.lockedUntil.IsZero() && now.Sub(rec.firstFailed) >= t.window {
		delete(t.attempts, key)
	}
	return true, 0
}

// Fail records a failed attempt on key and returns whether it is now locked
// out and for how long.
func (t *LoginThrottle) Fail(key string) (locked bool, retryAfter time.Duration) {
	if t == nil || t.max <= 0 {
		return false, 0
	}
	now := t.nowFn()
	t.mu.Lock()
	defer t.mu.Unlock()
	rec := t.attempts[key]
	if rec == nil || (rec.lockedUntil.IsZero() && now.Sub(rec.firstFailed) >= t.window) ||
		(t.freshAfterLockout && !rec.lockedUntil.IsZero() && !now.Before(rec.lockedUntil)) {
		if rec == nil {
			t.sweepLocked(now)
		}
		rec = &attemptRecord{firstFailed: now}
		t.attempts[key] = rec
	}
	rec.count++
	if rec.count >= t.max {
		rec.lockedUntil = now.Add(t.lockout)
		return true, t.lockout
	}
	return false, 0
}

// Succeed clears the counter for key after a successful attempt.
func (t *LoginThrottle) Succeed(key string) {
	if t == nil || t.max <= 0 {
		return
	}
	t.mu.Lock()
	delete(t.attempts, key)
	t.mu.Unlock()
}

// sweepLocked prunes expired throttle entries when the map reaches its cap
// and, if still full, evicts the oldest entries so attackers rotating source
// keys cannot grow the map without bound. Caller holds t.mu.
func (t *LoginThrottle) sweepLocked(now time.Time) {
	limit := t.maxEntries
	if limit <= 0 {
		limit = defaultMaxThrottleEntries
	}
	if len(t.attempts) < limit {
		return
	}
	for k, rec := range t.attempts {
		unlockedExpired := rec.lockedUntil.IsZero() && now.Sub(rec.firstFailed) >= t.window
		lockoutExpired := !rec.lockedUntil.IsZero() && !now.Before(rec.lockedUntil) &&
			(t.freshAfterLockout || now.Sub(rec.lockedUntil) >= t.window)
		if unlockedExpired || lockoutExpired {
			delete(t.attempts, k)
		}
	}
	if len(t.attempts) < limit {
		return
	}
	type entryAge struct {
		key  string
		when time.Time
	}
	oldest := make([]entryAge, 0, len(t.attempts))
	for k, rec := range t.attempts {
		oldest = append(oldest, entryAge{key: k, when: rec.firstFailed})
	}
	sort.Slice(oldest, func(i, j int) bool {
		return oldest[i].when.Before(oldest[j].when)
	})
	drop := max(len(t.attempts)-limit+1, limit/10)
	if drop > len(oldest) {
		drop = len(oldest)
	}
	for i := 0; i < drop; i++ {
		delete(t.attempts, oldest[i].key)
	}
}
