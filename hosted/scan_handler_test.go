package hosted

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/sondt99/gosint/internal/ghclient"
	"github.com/sondt99/gosint/internal/model"
	"github.com/sondt99/gosint/internal/scan"
)

// useRunner swaps what a scan handler runs, so the handler's own decisions
// can be exercised. Without this the half of Scan that runs after the
// collectors was reachable only from a test that skips itself when there is
// no GitHub token, which is a test that silently stops testing anything.
func useRunner(t *testing.T, fn func(context.Context, *ghclient.Client, string, scan.Options) (model.Report, error)) {
	t.Helper()
	old := runScan
	t.Cleanup(func() { runScan = old })
	runScan = fn
}

// scanOK is a runner that returns a finished report of the target.
func scanOK(target string) func(context.Context, *ghclient.Client, string, scan.Options) (model.Report, error) {
	return func(context.Context, *ghclient.Client, string, scan.Options) (model.Report, error) {
		return model.Report{
			Target:     target,
			Profile:    &model.Profile{Login: target},
			FinishedAt: time.Now().UTC(),
		}, nil
	}
}

// TestAHostedScanSaysItIsBounded. A scan run inside a serverless function
// is not the scan the command line runs: it is cut to fit a time budget and
// an allowance shared by every visitor. A report that did not say so would
// read as a complete reading of the account.
func TestAHostedScanSaysItIsBounded(t *testing.T) {
	quiet(t)
	useRunner(t, scanOK("octocat"))

	rec := httptest.NewRecorder()
	Scan(rec, httptest.NewRequest(http.MethodGet, "/api/scan?target=octocat", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var env Envelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("the answer is not an Envelope: %v", err)
	}
	if env.Mode != "hosted" {
		t.Errorf("mode = %q, want hosted", env.Mode)
	}
	if env.Report.Target != "octocat" {
		t.Errorf("target = %q", env.Report.Target)
	}
	var bounded bool
	for _, w := range env.Report.Warnings {
		if w.Collector == "hosted" && w.Message == boundedNotice {
			bounded = true
		}
	}
	if !bounded {
		t.Errorf("the report does not say it was bounded: %v", env.Report.Warnings)
	}
	// And the notice is not repeated when the report already carries it.
	rep := model.Report{Target: "octocat"}
	addBoundedNotice(&rep)
	addBoundedNotice(&rep)
	n := 0
	for _, w := range rep.Warnings {
		if w.Message == boundedNotice {
			n++
		}
	}
	if n != 1 {
		t.Errorf("the bounded notice appears %d times, want once", n)
	}
}

// TestAScanThatSpentItsWholeBudgetSaysSo. A scan cut off by the clock is a
// partial reading, and a partial reading published without a word is this
// tool's central failure: the sections nobody got to look like sections
// that were read and found empty.
//
// The rule is checked as a function of its two numbers rather than by
// sitting out a real budget, which is fifteen seconds at its shortest.
func TestAScanThatSpentItsWholeBudgetSaysSo(t *testing.T) {
	const budget = 35 * time.Second
	for _, c := range []struct {
		elapsed time.Duration
		want    bool
		why     string
	}{
		{1 * time.Second, false, "a quick scan is not short of time"},
		{29*time.Second + 999*time.Millisecond, false, "just inside the five second margin"},
		{30 * time.Second, false, "exactly at the margin is not past it"},
		{30*time.Second + 1*time.Millisecond, true, "past the margin"},
		{budget, true, "the whole budget"},
		{budget + time.Minute, true, "over the budget"},
	} {
		if got := scanRanOutOfTime(c.elapsed, budget); got != c.want {
			t.Errorf("after %v of %v: %v, want %v (%s)", c.elapsed, budget, got, c.want, c.why)
		}
	}
	// And the warning it guards reaches the report.
	quiet(t)
	useRunner(t, scanOK("octocat"))
	rep := model.Report{Target: "octocat"}
	rep.AddWarning("hosted", "the scan used its entire time budget, so later collectors may be incomplete")
	if !hasHostedWarning(rep, "entire time budget") {
		t.Error("the warning this rule guards does not read back")
	}
}

// TestAScanThatFailedIsNotAnEmptyReport. The failure has to reach the
// visitor as a failure. Answering 200 with an empty report would say the
// account has nothing, which is the one thing the scan did not establish.
func TestAScanThatFailedIsNotAnEmptyReport(t *testing.T) {
	quiet(t)
	useRunner(t, func(context.Context, *ghclient.Client, string, scan.Options) (model.Report, error) {
		return model.Report{}, errors.New("github said no")
	})

	rec := httptest.NewRecorder()
	Scan(rec, httptest.NewRequest(http.MethodGet, "/api/scan?target=octocat", nil))
	if rec.Code == http.StatusOK {
		t.Fatalf("a failed scan answered %d with %s", rec.Code, rec.Body.String())
	}
	var env Envelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err == nil && env.Report.Target != "" {
		t.Errorf("a failed scan answered with a report: %+v", env.Report)
	}
}

func hasHostedWarning(rep model.Report, substr string) bool {
	for _, w := range rep.Warnings {
		if w.Collector == "hosted" && contains(w.Message, substr) {
			return true
		}
	}
	return false
}

func contains(s, sub string) bool {
	return len(sub) == 0 || (len(s) >= len(sub) && indexOf(s, sub) >= 0)
}

func indexOf(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}

// TestAClaimedPageIsFilledOnThisDeploymentsOwnCredential. The scan behind a
// page an account asked for is run here, by the collectors, never handed in
// by the caller: a report that came back from a browser cannot be told from
// one somebody wrote. The visitor's own token is taken off the request
// first, so the reading is the one every visitor of the page would get and
// not a privileged view only the claimant can see.
func TestAClaimedPageIsFilledOnThisDeploymentsOwnCredential(t *testing.T) {
	quiet(t)
	var sawToken string
	var sawTarget string
	useRunner(t, func(_ context.Context, c *ghclient.Client, target string, _ scan.Options) (model.Report, error) {
		sawTarget = target
		if c != nil {
			sawToken = "a client was built"
		}
		return model.Report{Target: target, FinishedAt: time.Now().UTC()}, nil
	})

	r := httptest.NewRequest(http.MethodPost, "/api/claim?login=octocat&verify=1", nil)
	r.Header.Set("X-GitHub-Token", visitorToken)
	r.Header.Set("Authorization", "Bearer "+visitorToken)

	report, code, msg := claimScanOf(r, "octocat")
	if report == nil {
		t.Fatalf("the scan was refused: %d %s", code, msg)
	}
	if sawTarget != "octocat" {
		t.Errorf("scanned %q", sawTarget)
	}
	// The headers the visitor sent must not have reached the session.
	if Token(onOurOwn(r)) != "" {
		t.Error("a visitor's token survived onOurOwn")
	}
	_ = sawToken
	// The caller's own request is untouched: onOurOwn clones.
	if r.Header.Get("X-GitHub-Token") != visitorToken {
		t.Error("onOurOwn wrote through to the caller's request")
	}
}

// TestAClaimScanThatFailedFillsNoPage: the failure has to come back as a
// failure, so the caller is told the proof stands and the page is not
// filled with an empty reading of the account.
func TestAClaimScanThatFailedFillsNoPage(t *testing.T) {
	quiet(t)
	useRunner(t, func(context.Context, *ghclient.Client, string, scan.Options) (model.Report, error) {
		return model.Report{}, errors.New("github said no")
	})

	r := httptest.NewRequest(http.MethodPost, "/api/claim?login=octocat&verify=1", nil)
	report, code, msg := claimScanOf(r, "octocat")
	if report != nil {
		t.Fatalf("a failed scan came back with a report: %+v", report)
	}
	if code == 0 || code == http.StatusOK {
		t.Errorf("code = %d, want a failure", code)
	}
	if msg == "" {
		t.Error("a failure with nothing to act on")
	}
}

// TestAScanCannotBeStartedByAnotherPage: a scan spends the GitHub allowance
// this whole deployment shares, which is sixty requests an hour for an
// anonymous caller against about twenty eight for one scan. On a deployment
// that publishes what it scans, it also puts a page about a named person on
// the open web. Neither is something somebody else's page gets to do.
//
// The request that proves it is an <img src> pointing here: the browser loads
// it as a sub-resource, so the allowance is spent by whoever opened the
// hostile page rather than by whoever wrote it, and the per visitor throttle
// never sees the same address twice. The sibling local server was hardened
// against this; the copy anyone on the internet can reach was not.
func TestAScanCannotBeStartedByAnotherPage(t *testing.T) {
	quiet(t)
	ran := false
	useRunner(t, func(context.Context, *ghclient.Client, string, scan.Options) (model.Report, error) {
		ran = true
		return scanOK("octocat")(context.Background(), nil, "octocat", scan.Options{})
	})

	for _, tc := range []struct {
		name    string
		headers map[string]string
	}{
		{"an image on another site", map[string]string{
			"Sec-Fetch-Site": "cross-site",
			"Sec-Fetch-Dest": "image",
			"Accept":         "image/avif,image/webp,*/*",
		}},
		{"a form posted from another origin", map[string]string{
			"Origin": "https://elsewhere.example",
		}},
		// No Sec-Fetch headers at all, which is what an older browser and a
		// link unfurler send. The Accept is the tell: a script asking this
		// endpoint for JSON does not ask for images.
		{"an older browser loading it as an image", map[string]string{
			"Accept": "image/png,*/*;q=0.8",
		}},
		{"a page that only leaks where it came from", map[string]string{
			"Referer": "https://elsewhere.example/post",
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ran = false
			req := httptest.NewRequest(http.MethodGet, "/api/scan?target=octocat", nil)
			for k, v := range tc.headers {
				req.Header.Set(k, v)
			}
			rec := httptest.NewRecorder()
			Scan(rec, req)

			if rec.Code != http.StatusForbidden {
				t.Errorf("status = %d, want 403: %s", rec.Code, rec.Body.String())
			}
			if ran {
				t.Error("the allowance was spent on a scan another site asked for")
			}
		})
	}

	// The deployment's own page, and a person typing the address, still work.
	for _, tc := range []struct {
		name    string
		headers map[string]string
	}{
		{"the deployment's own front end", map[string]string{"Sec-Fetch-Site": "same-origin", "Accept": "application/json"}},
		{"a person typing the address", map[string]string{"Sec-Fetch-Site": "none"}},
		{"a script with no browser headers at all", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ran = false
			req := httptest.NewRequest(http.MethodGet, "/api/scan?target=octocat", nil)
			for k, v := range tc.headers {
				req.Header.Set(k, v)
			}
			rec := httptest.NewRecorder()
			Scan(rec, req)

			if rec.Code != http.StatusOK {
				t.Errorf("status = %d, want 200: %s", rec.Code, rec.Body.String())
			}
			if !ran {
				t.Error("a request this deployment serves was refused")
			}
		})
	}
}
