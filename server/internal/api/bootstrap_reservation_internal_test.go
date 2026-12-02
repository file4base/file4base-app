package api

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/file4base/file4base-app/server/internal/auth"
)

func TestBootstrapReservation_SetupCode(t *testing.T) {
	// The server always has a setup code, for its first run (#200), but a
	// reservation of nothing takes none.
	none := newBootstrapReservation("", []string{"malformed", ":root", "db:"}, newSetupCode(""))
	assert.False(t, none.reserved("db"))
	assert.Len(t, none.code.code, 16, "a code for the first run")
	assert.False(t, none.codeMatches(""))
	assert.False(t, none.codeMatches(groupedSetupCode(none.code.code)), "nothing reserved, no code accepted here")

	b := newBootstrapReservation(" Admin ", []string{"Ops:root"}, newSetupCode(""))
	assert.True(t, b.reserved("admin"))
	assert.True(t, b.reserved("OPS"))
	assert.False(t, b.reserved("root"))
	assert.Len(t, b.code.code, 16, "80 random bits")
	assert.NotEqual(t, b.code.code, newSetupCode("").code)
	grouped := groupedSetupCode(b.code.code)
	assert.Len(t, grouped, 19)
	assert.True(t, b.codeMatches(grouped))
	assert.False(t, b.codeMatches(""))
	assert.False(t, b.codeMatches(grouped[:18]))

	assert.False(t, b.code.fromEnv)

	fixed := newBootstrapReservation("admin", nil, newSetupCode("abcd-efgh-ijkl-mnop"))
	assert.True(t, fixed.code.fromEnv)
	assert.True(t, fixed.codeMatches("ABCDEFGHIJKLMNOP"))

	// Too short to resist guessing, or nothing but separators: a random code,
	// which is then printed.
	for _, weak := range []string{"1234", "- -"} {
		c := newSetupCode(weak)
		assert.False(t, c.fromEnv, weak)
		assert.Len(t, c.code, 16, weak)
		assert.False(t, c.matches(weak), weak)
	}

	// A seeded-only database keeps its seeded usernames; the admin database
	// takes any first owner.
	s := newBootstrapReservation("admin", []string{"ops:Root", "ops:deputy"}, newSetupCode(""))
	assert.Equal(t, []string{"root", "deputy"}, s.databases["ops"])
	assert.Equal(t, "admin", s.adminDatabase)
}

// Wrong codes never change the setup code (spec 6.2): a random one lasts
// until restart, FILE4BASE_SETUP_CODE always.
func TestSetupCode_WrongCodesNeverChangeIt(t *testing.T) {
	for _, env := range []string{"", "abcd-efgh-ijkl-mnop"} {
		c := newSetupCode(env)
		c.limit(auth.NewLoginThrottle(0, 0, 0), nil)
		first := c.grouped()
		for i := 0; i < 50; i++ {
			res, _ := c.check(codeRequest("198.51.100.1"), "AAAA-AAAA-AAAA-AAAA")
			assert.Equal(t, setupCodeWrong, res)
		}
		assert.Equal(t, first, c.grouped(), "env %q", env)
		res, _ := c.check(codeRequest("198.51.100.1"), first)
		assert.Equal(t, setupCodeAccepted, res)
	}
}

func codeRequest(ip string) *http.Request {
	r := httptest.NewRequest(http.MethodPost, "/api/v1/server/setup", nil)
	r.RemoteAddr = ip + ":40000"
	return r
}

// A setup lockout that has ended starts a fresh count: one more wrong code
// does not lock the address again, unlike the sign-in throttle.
func TestSetupCode_LockoutExpiryStartsAFreshCount(t *testing.T) {
	const lockout = 50 * time.Millisecond
	const wrong = "AAAA-AAAA-AAAA-AAAA"
	c := newSetupCode("abcd-efgh-ijkl-mnop")
	c.limit(auth.NewLoginThrottle(2, time.Hour, lockout), nil)
	r := codeRequest("198.51.100.1")

	res, _ := c.check(r, wrong)
	assert.Equal(t, setupCodeWrong, res)
	res, retry := c.check(r, wrong)
	assert.Equal(t, setupCodeWrong, res, "counted, and it locks the address")
	assert.Positive(t, retry)
	res, _ = c.check(r, "ABCD-EFGH-IJKL-MNOP")
	assert.Equal(t, setupCodeLockedOut, res, "FILE4BASE_SETUP_CODE: refused while locked out")

	time.Sleep(2 * lockout)
	res, _ = c.check(r, wrong)
	assert.Equal(t, setupCodeWrong, res, "a fresh count after the lockout")
	res, _ = c.check(r, "ABCD-EFGH-IJKL-MNOP")
	assert.Equal(t, setupCodeAccepted, res)
}

// A random code: accepted from a locked-out address; wrong codes from there
// are refused without counting; an empty code counts for nothing.
func TestSetupCode_RandomCodeIsNeverLockedOut(t *testing.T) {
	c := newSetupCode("")
	c.limit(auth.NewLoginThrottle(2, time.Hour, time.Hour), nil)
	assert.Nil(t, c.all, "no server-wide throttle for a random code")
	r := codeRequest("198.51.100.1")

	for i := 0; i < 5; i++ {
		res, retry := c.check(r, "")
		assert.Equal(t, setupCodeWrong, res)
		assert.Zero(t, retry, "an empty code is no guess")
	}
	c.check(r, "AAAA-AAAA-AAAA-AAAA")
	res, retry := c.check(r, "AAAA-AAAA-AAAA-AAAA")
	assert.Equal(t, setupCodeWrong, res)
	assert.Positive(t, retry, "the second locks the address")
	for i := 0; i < 30; i++ {
		res, _ = c.check(r, "AAAA-AAAA-AAAA-AAAA")
		assert.Equal(t, setupCodeLockedOut, res)
	}
	res, _ = c.check(r, c.grouped())
	assert.Equal(t, setupCodeAccepted, res)
}
