package hosted

import (
	"net/http"
	"strings"
	"testing"
)

// The per visitor limit is lifted for a visitor who brings their own token,
// because they spend their own allowance at GitHub and are nobody else's
// problem. That premise is the whole of the exemption, and it does not hold
// for a value GitHub will not accept: it spends nobody's allowance while the
// deployment does all of the work anyway.
//
// The check used to be that the header was not empty, so one character
// lifted the limit from every route here.

// visitorToken is a token of a visitor's own, in a fixture. It is shaped
// like one GitHub issues because the throttle now asks that of it: a
// placeholder like "a-token" is not a credential, and a test that lifts the
// limit with one is testing something the server no longer does.
const visitorToken = "ghp_A1b2C3d4E5f6G7h8I9j0K1l2M3n4O5p6Q7r8"

func withHeader(name, value string) *http.Request {
	r, _ := http.NewRequest(http.MethodGet, "http://example.test/api/scan", nil)
	if name != "" {
		r.Header.Set(name, value)
	}
	return r
}

func TestAFilledInHeaderIsNotACredential(t *testing.T) {
	for _, junk := range []string{
		"x",
		"1",
		" ",
		"token",
		"Bearer",
		"Bearer x",
		"undefined",
		"null",
		"ghp_",
		"ghp_short",
		"github_pat_",
		strings.Repeat("z", 40),  // forty characters, but not hex
		strings.Repeat("ab", 10), // hex, but not forty
	} {
		if bringsOwnToken(withHeader("X-GitHub-Token", junk)) {
			t.Errorf("X-GitHub-Token: %q lifted the limit", junk)
		}
		if bringsOwnToken(withHeader("Authorization", "Bearer "+junk)) {
			t.Errorf("Authorization: Bearer %q lifted the limit", junk)
		}
	}
	if bringsOwnToken(withHeader("", "")) {
		t.Error("a request with no token header at all lifted the limit")
	}
}

// A visitor who really does bring a token must still be exempt, in either
// header and with or without the Bearer prefix, or the fix has only moved
// the problem onto the people it was protecting.
func TestARealLookingTokenIsStillExempt(t *testing.T) {
	real := []string{
		"ghp_" + strings.Repeat("A1b2", 9),
		"gho_" + strings.Repeat("A1b2", 9),
		"ghu_" + strings.Repeat("A1b2", 9),
		"ghs_" + strings.Repeat("A1b2", 9),
		"ghr_" + strings.Repeat("A1b2", 9),
		"github_pat_" + strings.Repeat("A1b2", 20),
		strings.Repeat("0123456789abcdef", 3)[:40], // a classic forty hex token
		strings.ToUpper(strings.Repeat("0123456789abcdef", 3)[:40]),
	}
	for _, tok := range real {
		if !bringsOwnToken(withHeader("X-GitHub-Token", tok)) {
			t.Errorf("a real looking token in X-GitHub-Token was charged: %q", tok)
		}
		if !bringsOwnToken(withHeader("Authorization", "Bearer "+tok)) {
			t.Errorf("a real looking token in Authorization was charged: %q", tok)
		}
		// Without the prefix, which is how some callers send it.
		if !bringsOwnToken(withHeader("Authorization", tok)) {
			t.Errorf("a real looking token with no Bearer prefix was charged: %q", tok)
		}
	}
}

// headerToken has to read the request exactly as Token does, or the limit
// and the scanner disagree about whether a visitor brought anything: a
// token one believes in and the other does not is the bug this guards.
func TestTheLimitAndTheScannerReadTheSameToken(t *testing.T) {
	tok := "ghp_" + strings.Repeat("A1b2", 9)
	for _, r := range []*http.Request{
		withHeader("X-GitHub-Token", tok),
		withHeader("Authorization", "Bearer "+tok),
		withHeader("Authorization", tok),
	} {
		if got, want := headerToken(r), Token(r); got != want {
			t.Errorf("the limit read %q and the scanner read %q", got, want)
		}
	}
}
