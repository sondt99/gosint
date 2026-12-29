package hosted

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/sondt99/gosint/internal/ghclient"
	"github.com/sondt99/gosint/internal/limiter"
)

// TestWhatAVisitorIsToldWhenAScanFails. Every failure a visitor can cause
// has an answer they can act on, and a status code that says whose problem
// it is. A 502 with GitHub's own wording and the address of the request
// that failed tells them nothing and says a great deal about this server.
func TestWhatAVisitorIsToldWhenAScanFails(t *testing.T) {
	for _, c := range []struct {
		name      string
		err       error
		anonymous bool
		wantCode  int
		wantIn    string
	}{
		{"no such account", errors.New("target not found on GitHub"), false, http.StatusNotFound, "no account named octocat"},
		{"a bare 404 from the client", ghclient.ErrNotFound, false, http.StatusNotFound, "no account named octocat"},
		{"the shared anonymous allowance", limiter.ErrExhausted, true, http.StatusTooManyRequests, "60 per hour"},
		{"a visitor's own allowance", limiter.ErrExhausted, false, http.StatusTooManyRequests, "used up its GitHub allowance"},
		{"github's own words for it", errors.New("rate limit exceeded"), false, http.StatusTooManyRequests, "used up its GitHub allowance"},
		{"this server's own budget", errors.New("budget exhausted"), true, http.StatusTooManyRequests, "60 per hour"},
		{"a token that does not work", errors.New("401 Bad credentials"), false, http.StatusUnauthorized, "rejected that token"},
		{"out of time", context.DeadlineExceeded, false, http.StatusGatewayTimeout, "ran out of time"},
		{"anything else", errors.New("something nobody foresaw"), false, http.StatusBadGateway, "something nobody foresaw"},
	} {
		code, msg := explain(c.err, "octocat", c.anonymous)
		if code != c.wantCode {
			t.Errorf("%s: code = %d, want %d", c.name, code, c.wantCode)
		}
		if !strings.Contains(msg, c.wantIn) {
			t.Errorf("%s: message %q does not carry %q", c.name, msg, c.wantIn)
		}
	}
}

// TestAFailureNeverCarriesAnAddressOrAToken. An error from an HTTP client
// quotes the request it made. The address of that request is of no use to a
// reader, and anything travelling with it is this deployment's business and
// not the visitor's.
func TestAFailureNeverCarriesAnAddressOrAToken(t *testing.T) {
	for _, raw := range []string{
		"Get \"https://api.github.com/users/octocat\": dial tcp: lookup failed",
		fmt.Sprintf("Get \"https://api.github.com/users/octocat?access_token=%s\": refused", visitorToken),
		fmt.Sprintf("http://127.0.0.1:8080/x?t=%s failed", visitorToken),
	} {
		_, msg := explain(errors.New(raw), "octocat", false)
		if strings.Contains(msg, "api.github.com") || strings.Contains(msg, "http://") || strings.Contains(msg, "https://") {
			t.Errorf("an address reached the visitor: %q", msg)
		}
		if strings.Contains(msg, visitorToken) {
			t.Errorf("a token reached the visitor: %q", msg)
		}
	}
	// And an error that was nothing but an address still says something.
	_, msg := explain(errors.New("https://api.github.com/users/octocat"), "octocat", false)
	if strings.TrimSpace(msg) == "" || strings.Contains(msg, "github.com") {
		t.Errorf("an error of nothing but an address became %q", msg)
	}
	if withoutURLs("   ") != "GitHub did not answer in a way this server could read." {
		t.Errorf("an empty message says nothing: %q", withoutURLs("   "))
	}
}
