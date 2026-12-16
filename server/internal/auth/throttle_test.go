package auth

import (
	"fmt"
	"testing"
	"time"
)

func TestLoginThrottle(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	th := NewLoginThrottle(3, time.Minute, 5*time.Minute)
	th.nowFn = func() time.Time { return now }

	// Two failures: still allowed.
	for i := 0; i < 2; i++ {
		if ok, _ := th.Allow("k"); !ok {
			t.Fatalf("attempt %d should be allowed", i)
		}
		th.Fail("k")
	}
	// Third failure trips the lockout.
	if ok, _ := th.Allow("k"); !ok {
		t.Fatal("third attempt should still be allowed before the failure")
	}
	if locked, retry := th.Fail("k"); !locked || retry != 5*time.Minute {
		t.Fatalf("expected lockout for 5m, got locked=%v retry=%v", locked, retry)
	}
	if ok, retry := th.Allow("k"); ok || retry <= 0 {
		t.Fatalf("should be locked out, got ok=%v retry=%v", ok, retry)
	}
	// A different key is unaffected.
	if ok, _ := th.Allow("other"); !ok {
		t.Fatal("another key must not be locked out")
	}
	// After the lockout passes, attempts are allowed again.
	now = now.Add(5*time.Minute + time.Second)
	if ok, _ := th.Allow("k"); !ok {
		t.Fatal("lockout should have expired")
	}

	// A success clears the counter.
	th2 := NewLoginThrottle(3, time.Minute, time.Minute)
	th2.Fail("a")
	th2.Fail("a")
	th2.Succeed("a")
	if locked, _ := th2.Fail("a"); locked {
		t.Fatal("success should have reset the counter")
	}

	// max <= 0 disables it.
	off := NewLoginThrottle(0, time.Minute, time.Minute)
	for i := 0; i < 100; i++ {
		off.Fail("x")
	}
	if ok, _ := off.Allow("x"); !ok {
		t.Fatal("a disabled throttle allows everything")
	}
}

// After an expired lockout, the sign-in throttle keeps its count (one more
// failure locks the key again); a throttle made by Like starts a new one.
func TestLoginThrottle_AfterLockout(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	signIn := NewLoginThrottle(3, time.Minute, 5*time.Minute)
	signIn.nowFn = func() time.Time { return now }
	setup := signIn.Like(1)
	for _, th := range []*LoginThrottle{signIn, setup} {
		for i := 0; i < 3; i++ {
			th.Fail("k")
		}
		if ok, _ := th.Allow("k"); ok {
			t.Fatal("locked out after 3 failures")
		}
	}
	now = now.Add(5*time.Minute + time.Second)
	if locked, _ := signIn.Fail("k"); !locked {
		t.Fatal("the sign-in throttle locks again at the first failure after a lockout")
	}
	for i := 0; i < 2; i++ {
		if locked, _ := setup.Fail("k"); locked {
			t.Fatalf("failure %d after the lockout: a Like throttle starts a new count", i+1)
		}
	}
	if locked, _ := setup.Fail("k"); !locked {
		t.Fatal("a new count locks out at the maximum again")
	}
}

func TestLoginThrottle_BoundedMap(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	th := NewLoginThrottle(3, time.Minute, 5*time.Minute)
	th.nowFn = func() time.Time { return now }
	th.maxEntries = 10

	// Insert 10 unlocked keys; once the window expires they are swept on insert.
	for i := 0; i < 10; i++ {
		th.Fail(fmt.Sprintf("old-%d", i))
	}
	if got := len(th.attempts); got != 10 {
		t.Fatalf("len(attempts) = %d, want 10", got)
	}

	now = now.Add(2 * time.Minute)
	th.Fail("fresh-0")
	if got := len(th.attempts); got != 1 {
		t.Fatalf("expired entries should be swept, got len=%d", got)
	}

	// Fill beyond maxEntries with active entries; older ones are evicted.
	for i := 1; i < 25; i++ {
		now = now.Add(time.Millisecond)
		th.Fail(fmt.Sprintf("fresh-%d", i))
		if len(th.attempts) > 10 {
			t.Fatalf("attempts grew to %d (> maxEntries=10)", len(th.attempts))
		}
	}
	if _, exists := th.attempts["fresh-24"]; !exists {
		t.Fatal("most recent key should be retained")
	}
}
