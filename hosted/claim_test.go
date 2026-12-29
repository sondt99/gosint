package hosted

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"fmt"
	"github.com/sondt99/gosint/internal/ghclient"
	"github.com/sondt99/gosint/internal/model"
	"github.com/sondt99/gosint/internal/pgstore"
	"github.com/sondt99/gosint/internal/scan"
)

// claimContact is where this deployment tells people to write. It is an
// address reserved for examples: nothing here names anybody.
const claimContact = "privacy@example.com"

// standingToken is a claim string in the shape pgstore issues, written out so
// that a test reads the same way twice.
const (
	standingToken = "gosint-AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	// standingSecret is the private half of that claim: the string an acting
	// request has to carry. The published half shows the account agreed;
	// this one shows it is the account asking, which the published half
	// cannot do, because the instructions require it to be world readable.
	standingSecret = "gosint-CCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCC"
	otherToken     = "gosint-BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB"
)

/* ------------------------------------------------------------- the fakes --- */

// fakeClaims is the shared database as this route uses it: the store the rest
// of the package already fakes, with the claims table on top of it.
type fakeClaims struct {
	*fakeDB

	claim    pgstore.Claim
	standing bool

	issueErr, liveErr, proveErr, dropErr error

	// minted is every string this store was asked to write, and dropped
	// counts the claims it was asked to let go of.
	minted  []string
	proved  int
	dropped int
}

func newFakeClaims() *fakeClaims { return &fakeClaims{fakeDB: newFakeDB()} }

// standingFor is a store where a string has been issued for a login and is
// still live, which is where both acting routes start.
func standingFor(login, token string) *fakeClaims {
	return standingWith(login, token, standingSecret)
}

// standingWith is standingFor with the private half named, for the tests
// that are about that half.
func standingWith(login, token, secret string) *fakeClaims {
	f := newFakeClaims()
	f.standing = true
	f.claim = pgstore.Claim{
		Login: login, Token: token, Secret: secret,
		IssuedAt:  time.Now().UTC().Add(-time.Minute),
		ExpiresAt: time.Now().UTC().Add(pgstore.ClaimLife),
	}
	return f
}

func (f *fakeClaims) IssueClaim(_ context.Context, login, token, secret string) (pgstore.Claim, error) {
	if f.issueErr != nil {
		return pgstore.Claim{}, f.issueErr
	}
	f.minted = append(f.minted, token)
	f.minted = append(f.minted, secret)
	if !f.standing {
		f.claim = pgstore.Claim{
			Login: login, Token: token, Secret: secret,
			IssuedAt:  time.Now().UTC(),
			ExpiresAt: time.Now().UTC().Add(pgstore.ClaimLife),
		}
		f.standing = true
	}
	return f.claim, nil
}

func (f *fakeClaims) LiveClaim(_ context.Context, _ string) (pgstore.Claim, error) {
	if f.liveErr != nil {
		return pgstore.Claim{}, f.liveErr
	}
	if !f.standing {
		return pgstore.Claim{}, pgstore.ErrNoRow
	}
	return f.claim, nil
}

func (f *fakeClaims) ProveClaim(_ context.Context, _ string) (pgstore.Claim, error) {
	if f.proveErr != nil {
		return pgstore.Claim{}, f.proveErr
	}
	if !f.standing {
		return pgstore.Claim{}, pgstore.ErrNoRow
	}
	f.proved++
	f.claim.VerifiedAt = time.Now().UTC()
	f.claim.ExpiresAt = time.Now().UTC().Add(pgstore.ProofStands)
	return f.claim, nil
}

func (f *fakeClaims) DropClaim(_ context.Context, _ string) error {
	if f.dropErr != nil {
		return f.dropErr
	}
	if !f.standing {
		return pgstore.ErrNoRow
	}
	f.standing, f.dropped = false, f.dropped+1
	return nil
}

// claimingOn turns the route on, with somewhere to write to, and switches the
// visitor limit off: the limit is another file's subject, and a refusal from
// it would hide the one being checked. The tests about what it charges turn it
// back on themselves.
func claimingOn(t *testing.T) {
	t.Helper()
	quiet(t)
	t.Setenv(claimVar, "1")
	t.Setenv(contactVar, claimContact)
	t.Setenv("GOSINT_VISITOR_RUNS", "0")
}

func askClaim(method, url string, edit ...func(*http.Request)) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, url, nil)
	for _, e := range edit {
		e(r)
	}
	rec := httptest.NewRecorder()
	Claim(rec, r)
	return rec
}

// aGist is one row of the gist listing, in the shape measured anonymously on
// 2026-12-12: public, owner.login, description, html_url and the files by
// name, with nothing of what is in a file.
func aGist(owner string, public bool, description string, files ...string) map[string]any {
	named := map[string]any{}
	for _, name := range files {
		named[name] = map[string]any{"filename": name, "type": "text/plain", "size": 7}
	}
	return map[string]any{
		"public": public, "description": description,
		"html_url": "https://gist.github.com/" + owner + "/0123456789abcdef0123",
		"owner":    map[string]any{"login": owner},
		"files":    named,
	}
}

// gistsOf points the handler at a GitHub that serves one account's gist
// listing and nothing else. A request for anything else fails the test.
func gistsOf(t *testing.T, login string, gists ...map[string]any) *stubGitHub {
	t.Helper()
	raw, err := json.Marshal(gists)
	if err != nil {
		t.Fatal(err)
	}
	gh := &stubGitHub{t: t}
	gh.answer = func(path, _ string) (stubReply, bool) {
		if path != "/users/"+login+"/gists" {
			return stubReply{}, false
		}
		return stubReply{status: http.StatusOK, body: string(raw)}, true
	}
	useStub(t, gh)
	return gh
}

// useClaimScan stands in for the scan the server runs behind a claimed page,
// and counts how often it was run.
func useClaimScan(t *testing.T, run func(login string) (*model.Report, int, string)) *int {
	t.Helper()
	old := claimScan
	t.Cleanup(func() { claimScan = old })
	calls := 0
	claimScan = func(_ *http.Request, login string) (*model.Report, int, string) {
		calls++
		return run(login)
	}
	return &calls
}

// aServerScan is what a scan of an account comes back as.
func aServerScan(login string) (*model.Report, int, string) { return finished(login), 0, "" }

// spentSoFar is everything the visitor counter holds, whoever spent it.
func spentSoFar() int {
	visitors.mu.Lock()
	defer visitors.mu.Unlock()
	total := 0
	for _, n := range visitors.spent {
		total += n
	}
	return total
}

func claimBody(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("the answer is not a JSON object: %s", rec.Body.String())
	}
	return out
}

/* ------------------------------------------------------------ the switch --- */

// TestClaimingIsOffUnlessTheOwnerTurnsItOn. A deployment that wants only the
// hand written list keeps exactly today's behaviour, and the contact line is
// half the switch: a deployment that publishes pages at strangers' request
// owes the people those pages name somewhere to write.
func TestClaimingIsOffUnlessTheOwnerTurnsItOn(t *testing.T) {
	for _, c := range []struct {
		name, on, contact string
		want              bool
	}{
		{"nothing configured", "", "", false},
		{"a contact and no switch", "", claimContact, false},
		{"the switch and nobody to write to", "1", "", false},
		{"both", "1", claimContact, true},
		{"written as a word", "yes", claimContact, true},
		{"anything else is not a yes", "maybe", claimContact, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			quiet(t)
			t.Setenv("GOSINT_VISITOR_RUNS", "0")
			t.Setenv(claimVar, c.on)
			t.Setenv(contactVar, c.contact)
			if got := Claiming(); got != c.want {
				t.Fatalf("Claiming() = %v, want %v", got, c.want)
			}
			if c.want {
				return
			}
			f := standingFor("octocat", standingToken)
			useStore(t, f, nil)
			for _, call := range []struct{ method, url string }{
				{http.MethodPost, "/api/claim?login=octocat"},
				{http.MethodPost, "/api/claim?login=octocat&verify=1&proof=" + standingSecret},
				{http.MethodDelete, "/api/claim?login=octocat&proof=" + standingSecret},
			} {
				rec := askClaim(call.method, call.url)
				if rec.Code != http.StatusForbidden {
					t.Errorf("%s %s = %d, want 403 (body: %s)", call.method, call.url, rec.Code, rec.Body.String())
				}
			}
			// Nothing was asked of the database, and nothing was removed.
			if len(f.minted) != 0 || f.proved != 0 || f.dropped != 0 {
				t.Errorf("a route that is off still wrote to the store: %+v", f)
			}
		})
	}
}

func TestClaimingRefusesWhatCouldNotBeALogin(t *testing.T) {
	claimingOn(t)
	f := standingFor("octocat", standingToken)
	useStore(t, f, nil)
	for _, call := range []struct{ method, url string }{
		{http.MethodPost, "/api/claim"},
		{http.MethodPost, "/api/claim?login=not--valid"},
		{http.MethodPost, "/api/claim?login=octocat%2F..%2Fadmin&verify=1&proof=" + standingSecret},
		{http.MethodDelete, "/api/claim?login=-nope&proof=" + standingSecret},
	} {
		rec := askClaim(call.method, call.url)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s %s = %d, want 400 (body: %s)", call.method, call.url, rec.Code, rec.Body.String())
		}
	}
	if len(f.minted) != 0 {
		t.Errorf("a name that cannot be a login was written down: %v", f.minted)
	}
}

func TestClaimingRefusesAMethodItDoesNotServe(t *testing.T) {
	claimingOn(t)
	useStore(t, standingFor("octocat", standingToken), nil)
	rec := askClaim(http.MethodGet, "/api/claim?login=octocat")
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("status = %d, want 405 (body: %s)", rec.Code, rec.Body.String())
	}
}

/* ------------------------------------------------------- asking for one --- */

// TestAskingForAString. Issuing is cheap on purpose: it asks GitHub nothing,
// because checking that an account exists would spend the deployment's shared
// allowance on every visitor who typed a name.
func TestAskingForAString(t *testing.T) {
	claimingOn(t)
	f := newFakeClaims()
	useStore(t, f, nil)
	gh := &stubGitHub{t: t}
	gh.answer = func(string, string) (stubReply, bool) { return stubReply{}, false }
	useStub(t, gh)

	rec := askClaim(http.MethodPost, "/api/claim?login=OctoCat")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body: %s)", rec.Code, rec.Body.String())
	}
	var got ClaimIssued
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("the answer is not a claim: %s", rec.Body.String())
	}
	if got.Mode != "claim" || got.Login != "octocat" || got.Live || got.Verified {
		t.Errorf("claim = %+v, want a new string for octocat", got)
	}
	// Two strings, and they are not the same string. One is published and
	// one is kept: with one doing both jobs, anybody who read the gist
	// could take the page down or force a rescan.
	for what, v := range map[string]string{"publish": got.Publish, "proof": got.Proof} {
		if !pgstore.ValidClaimToken(v) {
			t.Errorf("the %s string is not one this store would accept: %q", what, v)
		}
		if strings.Contains(strings.ToLower(v), "octocat") {
			t.Errorf("the %s string is made out of the login: %q", what, v)
		}
	}
	if got.Publish == got.Proof {
		t.Errorf("both halves are the same string: %q", got.Proof)
	}
	if left := time.Until(got.ExpiresAt); left <= 0 || left > pgstore.ClaimLife+time.Minute {
		t.Errorf("the string stands for %v, want about %v", left, pgstore.ClaimLife)
	}
	if got.Contact != claimContact {
		t.Errorf("contact = %q, want the address this deployment answers at", got.Contact)
	}
	// The instructions have to carry the whole of it: what to publish, where,
	// and that a file's contents are not read.
	steps := strings.Join(got.Steps, " ")
	// The published half is in the instructions; the private half is not
	// repeated there, because it is already the field above and a
	// deployment that prints it twice is one that prints it in two places
	// somebody might copy from.
	if strings.Contains(steps, got.Proof) {
		t.Errorf("the private half is repeated in the instructions: %v", got.Steps)
	}
	for _, says := range []string{"PUBLIC gist", "description", "file name", got.Publish, "verify=1"} {
		if !strings.Contains(steps, says) {
			t.Errorf("the instructions do not mention %q: %v", says, got.Steps)
		}
	}
	if len(gh.requests()) != 0 {
		t.Errorf("asking for a string spent %d GitHub request(s): %v", len(gh.requests()), gh.requests())
	}
	// A one time string is the last thing a cache or a crawler should hold.
	if rec.Header().Get("Cache-Control") != "no-store" || rec.Header().Get("X-Robots-Tag") != "noindex" {
		t.Errorf("headers = %v", rec.Header())
	}
}

// TestAskingTwiceKeepsTheStringStanding. A second ask must not quietly
// invalidate a string the account may already have published, and must not be
// a way to read one either.
func TestAskingTwiceKeepsTheStringStanding(t *testing.T) {
	claimingOn(t)
	f := standingFor("octocat", standingToken)
	useStore(t, f, nil)

	rec := askClaim(http.MethodPost, "/api/claim?login=octocat")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body: %s)", rec.Code, rec.Body.String())
	}
	var got ClaimIssued
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if !got.Live {
		t.Error("the answer does not say a string was already standing")
	}
	if got.Proof != "" {
		t.Errorf("the string standing for the account was handed to whoever asked: %q", got.Proof)
	}
	if strings.Contains(rec.Body.String(), standingToken) {
		t.Errorf("the standing string is in the answer: %s", rec.Body.String())
	}
	if f.claim.Token != standingToken {
		t.Errorf("the standing string was replaced by %q", f.claim.Token)
	}
	if len(got.Steps) == 0 {
		t.Error("the answer says nothing about what to do next")
	}
}

/* --------------------------------------------------------------- proving --- */

// TestProvingWithTheStringWhereItIsAccepted and where it is not. What this
// deployment accepts is the string in the description of a public gist of that
// account, or in the name of a file in one: both are read from the listing,
// which is one request. What is in a file is not read, because that is one
// more request for every gist.
func TestProvingWithTheStringWhereItIsAccepted(t *testing.T) {
	for _, c := range []struct {
		name  string
		gists []map[string]any
		want  int
	}{
		{"in the description", []map[string]any{aGist("octocat", true, "proving gosint: "+standingToken)}, http.StatusOK},
		{"as a file name", []map[string]any{aGist("octocat", true, "a proof", standingToken+".txt")}, http.StatusOK},
		{"in neither", []map[string]any{aGist("octocat", true, "a gist about something else", "notes.md")}, http.StatusForbidden},
		{"no gists at all", nil, http.StatusForbidden},
		{"a secret gist", []map[string]any{aGist("octocat", false, standingToken)}, http.StatusForbidden},
		{"a gist of another account", []map[string]any{aGist("a-friend", true, standingToken)}, http.StatusForbidden},
		{"a near miss", []map[string]any{aGist("octocat", true, standingToken[:len(standingToken)-1]+"Z")}, http.StatusForbidden},
	} {
		t.Run(c.name, func(t *testing.T) {
			claimingOn(t)
			f := standingFor("octocat", standingToken)
			useStore(t, f, nil)
			gistsOf(t, "octocat", c.gists...)
			scans := useClaimScan(t, aServerScan)

			rec := askClaim(http.MethodPost, "/api/claim?login=octocat&verify=1&proof="+standingSecret)
			if rec.Code != c.want {
				t.Fatalf("status = %d, want %d (body: %s)", rec.Code, c.want, rec.Body.String())
			}
			if c.want != http.StatusOK {
				if f.proved != 0 || *scans != 0 || len(f.saved) != 0 || f.published["octocat"] {
					t.Errorf("a page was published without a proof: proved %d, scans %d, saved %d", f.proved, *scans, len(f.saved))
				}
				return
			}
			var got ClaimProved
			if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
				t.Fatalf("the answer is not a proved claim: %s", rec.Body.String())
			}
			if !got.Published || got.Login != "octocat" || got.ProvedBy == "" {
				t.Errorf("answer = %+v, want a published page and the gist it was proved by", got)
			}
			if got.Contact != claimContact || !strings.Contains(got.Removal, "proof=") {
				t.Errorf("the answer does not say who to write to or how to take it down: %+v", got)
			}
			if stands := time.Until(got.ProofStandsUntil); stands < pgstore.ProofStands-time.Hour {
				t.Errorf("the proof stands until %v, want about %v from now", got.ProofStandsUntil, pgstore.ProofStands)
			}
			if f.proved != 1 || *scans != 1 || len(f.saved) != 1 || !f.published["octocat"] {
				t.Errorf("proved %d, scans %d, saved %d, published %v", f.proved, *scans, len(f.saved), f.published)
			}
		})
	}
}

// TestTheScanBehindAClaimedPageIsTheServersOwn. This is the rule issue #46
// does not bend: a report that came back from a browser cannot be told apart
// from one somebody wrote, so a page an account asked for is filled by the
// collectors here and never by the caller.
func TestTheScanBehindAClaimedPageIsTheServersOwn(t *testing.T) {
	claimingOn(t)
	f := standingFor("octocat", standingToken)
	useStore(t, f, nil)
	gistsOf(t, "octocat", aGist("octocat", true, standingToken))
	useClaimScan(t, func(login string) (*model.Report, int, string) {
		report := finished(login)
		report.AddWarning("repos", "a gap the server's own scan recorded")
		return report, 0, ""
	})

	// A report posted with the request, as the step route would accept one.
	// Nothing here reads a body at all.
	fabricated, err := json.Marshal(map[string]any{"report": model.Report{Target: "octocat", Tool: "gosint"}})
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodPost, "/api/claim?login=octocat&verify=1&proof="+standingSecret, strings.NewReader(string(fabricated)))
	rec := httptest.NewRecorder()
	Claim(rec, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body: %s)", rec.Code, rec.Body.String())
	}
	if len(f.saved) != 1 {
		t.Fatalf("%d scan(s) stored, want the one the server ran", len(f.saved))
	}
	stored := f.saved[0]
	if stored.Profile == nil || stored.Profile.Login != "octocat" {
		t.Errorf("the stored report has no profile record of the account it names: %+v", stored.Profile)
	}
	if !strings.Contains(strings.Join(notesOf(stored, "repos"), " "), "the server's own scan") {
		t.Errorf("what was stored is not what the server's own scan produced: %v", stored.Warnings)
	}
	// Storing here does not go through the gate that exists for reports the
	// page hands back, because this report never left the process. The
	// deployment names nobody in GOSINT_PUBLISH and keeps this one anyway.
	if hostedMayWrite() || publishPolicy("octocat").keep {
		t.Fatal("this test is not checking what it says it is: the ordinary write path was open")
	}
}

// TestEveryPagePublishedThisWaySaysWhoToWriteTo. A page about an account is
// largely about the people it works with, and none of them proved anything.
// The line goes in the report itself, which is what the page draws and what
// every export carries.
func TestEveryPagePublishedThisWaySaysWhoToWriteTo(t *testing.T) {
	claimingOn(t)
	f := standingFor("octocat", standingToken)
	useStore(t, f, nil)
	gistsOf(t, "octocat", aGist("octocat", true, standingToken))
	useClaimScan(t, aServerScan)

	if rec := askClaim(http.MethodPost, "/api/claim?login=octocat&verify=1&proof="+standingSecret); rec.Code != http.StatusOK {
		t.Fatalf("status = %d (body: %s)", rec.Code, rec.Body.String())
	}
	if len(f.saved) != 1 {
		t.Fatalf("%d scan(s) stored", len(f.saved))
	}
	said := strings.Join(notesOf(f.saved[0], "hosted"), " ")
	if !strings.Contains(said, claimContact) {
		t.Errorf("the stored report does not say who to write to: %q", said)
	}
	if !strings.Contains(said, "at the request of the account") {
		t.Errorf("the stored report does not say why it is published: %q", said)
	}
	// Saying who to write to is a note and not a gap: nothing is missing from
	// the scan because of it, and a reader counting gaps must not be told the
	// scan fell short.
	for _, w := range f.saved[0].Warnings {
		if strings.Contains(w.Message, claimContact) && w.Kind != model.KindNote {
			t.Errorf("the contact line was recorded as a %q: %q", w.Kind, w.Message)
		}
	}
}

// TestProvingNeedsTheStringThatIsStanding. The caller has to name the string,
// so that a page cannot be published or taken down by somebody who never
// looked at the account at all.
func TestProvingNeedsTheStringThatIsStanding(t *testing.T) {
	for _, c := range []struct {
		name, proof string
		want        int
	}{
		{"none at all", "", http.StatusBadRequest},
		{"something that is not a string this store issues", "hunter2", http.StatusBadRequest},
		{"a well made string that is not the one standing", otherToken, http.StatusForbidden},
	} {
		t.Run(c.name, func(t *testing.T) {
			claimingOn(t)
			f := standingFor("octocat", standingToken)
			useStore(t, f, nil)
			gh := gistsOf(t, "octocat", aGist("octocat", true, standingToken))
			useClaimScan(t, aServerScan)

			rec := askClaim(http.MethodPost, "/api/claim?login=octocat&verify=1&proof="+c.proof)
			if rec.Code != c.want {
				t.Fatalf("status = %d, want %d (body: %s)", rec.Code, c.want, rec.Body.String())
			}
			if f.proved != 0 || f.published["octocat"] {
				t.Error("the page was published without the string that is standing")
			}
			if c.want == http.StatusBadRequest && len(gh.requests()) != 0 {
				t.Errorf("a request that could not be a proof spent %d GitHub request(s)", len(gh.requests()))
			}
		})
	}
}

// TestProvingWithNoStringStanding is the expired claim: the row has run out,
// or there never was one. Either way there is nothing to prove, and GitHub is
// not asked.
func TestProvingWithNoStringStanding(t *testing.T) {
	claimingOn(t)
	f := newFakeClaims() // nothing standing: an expired claim is not an answer
	useStore(t, f, nil)
	gh := gistsOf(t, "octocat", aGist("octocat", true, standingToken))

	rec := askClaim(http.MethodPost, "/api/claim?login=octocat&verify=1&proof="+standingSecret)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404 (body: %s)", rec.Code, rec.Body.String())
	}
	if msg, _ := claimBody(t, rec)["error"].(string); !strings.Contains(msg, "Ask for one") {
		t.Errorf("the refusal does not say what to do: %q", msg)
	}
	if len(gh.requests()) != 0 {
		t.Errorf("a claim that is not standing still cost %d GitHub request(s)", len(gh.requests()))
	}
}

/* -------------------------------------------------------------- removal --- */

// TestRemovalWithAProofAndWithout. Whoever can show the string is still on the
// account can take the page down, and it really goes: the account row and
// every scan of it, exactly as the owner's own route removes them.
func TestRemovalWithAProofAndWithout(t *testing.T) {
	t.Run("with one", func(t *testing.T) {
		claimingOn(t)
		f := standingFor("octocat", standingToken)
		f.published["octocat"] = true
		useStore(t, f, nil)
		gistsOf(t, "octocat", aGist("octocat", true, standingToken))

		rec := askClaim(http.MethodDelete, "/api/claim?login=octocat&proof="+standingSecret)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 (body: %s)", rec.Code, rec.Body.String())
		}
		if got := claimBody(t, rec); got["removed"] != "octocat" || got["contact"] != claimContact {
			t.Errorf("the answer does not say what was removed: %v", got)
		}
		if f.published["octocat"] {
			t.Error("removal has to really remove, and the account is still there")
		}
		// The claim goes with the page: a string left standing would keep
		// working for a month on an account with nothing here.
		if f.dropped != 1 || f.standing {
			t.Errorf("the claim was left standing after the page was removed: dropped %d", f.dropped)
		}
	})

	t.Run("without one", func(t *testing.T) {
		claimingOn(t)
		f := standingFor("octocat", standingToken)
		f.published["octocat"] = true
		useStore(t, f, nil)
		// The string is not on the account any more, which is what somebody
		// who no longer holds it looks like.
		gistsOf(t, "octocat", aGist("octocat", true, "nothing to see"))

		rec := askClaim(http.MethodDelete, "/api/claim?login=octocat&proof="+standingSecret)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403 (body: %s)", rec.Code, rec.Body.String())
		}
		if !f.published["octocat"] || f.dropped != 0 {
			t.Error("a page was removed by a request that could not show the string")
		}
	})

	t.Run("of an account with nothing stored", func(t *testing.T) {
		claimingOn(t)
		f := standingFor("octocat", standingToken)
		f.deleteErr = pgstore.ErrNoRow
		useStore(t, f, nil)
		gistsOf(t, "octocat", aGist("octocat", true, standingToken))

		rec := askClaim(http.MethodDelete, "/api/claim?login=octocat&proof="+standingSecret)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404 (body: %s)", rec.Code, rec.Body.String())
		}
		if f.dropped != 1 {
			t.Error("the claim outlived a removal that found nothing to remove")
		}
	})
}

// TestTheOwnersOwnRouteStillRemovesAnythingWithoutAProof. Whatever is
// published by proof, the deployment's owner can still take any page down.
func TestTheOwnersOwnRouteStillRemovesAnythingWithoutAProof(t *testing.T) {
	claimingOn(t)
	t.Setenv("GOSINT_ADMIN_TOKEN", "the-owners-token")
	f := standingFor("octocat", standingToken)
	f.published["octocat"] = true
	useStore(t, f, nil)

	rec := askStored(http.MethodDelete, "/api/stored?login=octocat",
		func(r *http.Request) { r.Header.Set("Authorization", "Bearer the-owners-token") })
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body: %s)", rec.Code, rec.Body.String())
	}
	if f.published["octocat"] {
		t.Error("the owner's own route did not remove a page published by proof")
	}
}

/* ------------------------------------------------- what the visitor pays --- */

// TestAProofThatFailsCostsWhatOneThatSucceedsCosts. Verifying is a GitHub
// request, and it comes out of the allowance everybody using the deployment
// shares, so retrying with a string that is not there must not be free.
func TestAProofThatFailsCostsWhatOneThatSucceedsCosts(t *testing.T) {
	// atRead is what the visitor had been charged at the moment GitHub was
	// asked, which is the cost of the verification itself: what a successful
	// one spends afterwards is the scan, charged as a scan.
	atRead := func(t *testing.T, description string) (int, int) {
		t.Helper()
		claimingOn(t)
		t.Setenv("GOSINT_VISITOR_RUNS", "1000")
		freshCounter(t, nil)
		useStore(t, standingFor("octocat", standingToken), nil)
		useClaimScan(t, aServerScan)

		listing, err := json.Marshal([]map[string]any{aGist("octocat", true, description)})
		if err != nil {
			t.Fatal(err)
		}
		charged := 0
		gh := &stubGitHub{t: t}
		gh.answer = func(path, _ string) (stubReply, bool) {
			charged = spentSoFar()
			return stubReply{status: http.StatusOK, body: string(listing)}, true
		}
		useStub(t, gh)

		rec := askClaim(http.MethodPost, "/api/claim?login=octocat&verify=1&proof="+standingSecret)
		if rec.Code != http.StatusOK && rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d (body: %s)", rec.Code, rec.Body.String())
		}
		return charged, spentSoFar()
	}

	var good, bad int
	t.Run("a proof that is there", func(t *testing.T) {
		at, after := atRead(t, standingToken)
		good = at
		if at <= 0 {
			t.Error("the GitHub request was made before the visitor was charged for it")
		}
		if after <= at {
			t.Error("the scan behind the page was not charged for")
		}
		if after-at != len(scan.Names()) {
			t.Errorf("the scan was charged %d run(s), want the %d a whole scan is", after-at, len(scan.Names()))
		}
	})
	t.Run("a proof that is not", func(t *testing.T) {
		at, after := atRead(t, "nothing here")
		bad = at
		if after != at {
			t.Errorf("a verification that found nothing was charged %d more after the read", after-at)
		}
	})
	if good != bad || good == 0 {
		t.Errorf("a proof that failed cost %d and one that succeeded cost %d: retrying has to cost the same", bad, good)
	}
}

// TestAVisitorsOwnTokenDoesNotBuyPastTheLimitHere. Everywhere else a visitor
// who brings a token spends their own allowance and is nobody else's problem.
// Not here: every request this route makes is made on the deployment's own
// credential, so bringing a token must not be a way past the limit.
func TestAVisitorsOwnTokenDoesNotBuyPastTheLimitHere(t *testing.T) {
	claimingOn(t)
	t.Setenv("GOSINT_VISITOR_RUNS", "2")
	freshCounter(t, nil)
	useStore(t, newFakeClaims(), nil)

	withToken := func(r *http.Request) { r.Header.Set("X-GitHub-Token", "a-token-of-their-own") }
	for i := 1; i <= 2; i++ {
		if rec := askClaim(http.MethodPost, "/api/claim?login=octocat", withToken); rec.Code != http.StatusOK {
			t.Fatalf("ask %d = %d (body: %s)", i, rec.Code, rec.Body.String())
		}
	}
	rec := askClaim(http.MethodPost, "/api/claim?login=octocat", withToken)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("status = %d, want 429: a token of the visitor's own buys nothing here (body: %s)", rec.Code, rec.Body.String())
	}
}

/* ---------------------------------------------- a database that is down --- */

// TestNoClaimAnswerCarriesTheCredential is the credential rule on this route.
// The transport writes the address it was asking into its own error text, and
// those errors reach a visitor, so everything built from one goes through
// pgstore.Safe.
func TestNoClaimAnswerCarriesTheCredential(t *testing.T) {
	down := errors.New("pgstore: the database could not be reached: Post \"https://" + secretHost +
		"/sql\": dial tcp: lookup " + secretHost + ": no such host, using " + secret)

	for _, c := range []struct {
		name  string
		store func() *fakeClaims
		err   error
	}{
		{"the database answers with its own address", func() *fakeClaims {
			f := standingFor("octocat", standingToken)
			f.issueErr, f.liveErr, f.proveErr, f.dropErr = down, down, down, down
			f.readErr, f.listErr, f.deleteErr, f.saveErr, f.publishErr = down, down, down, down, down
			return f
		}, nil},
		{"the database could not be opened at all", func() *fakeClaims { return nil }, down},
	} {
		t.Run(c.name, func(t *testing.T) {
			claimingOn(t)
			store := c.store()
			if store == nil {
				useStore(t, nil, c.err)
			} else {
				useStore(t, store, c.err)
			}
			gistsOf(t, "octocat", aGist("octocat", true, standingToken))
			useClaimScan(t, aServerScan)

			for _, call := range []struct{ method, url string }{
				{http.MethodPost, "/api/claim?login=octocat"},
				{http.MethodPost, "/api/claim?login=octocat&verify=1&proof=" + standingSecret},
				{http.MethodDelete, "/api/claim?login=octocat&proof=" + standingSecret},
			} {
				rec := askClaim(call.method, call.url)
				if rec.Code == http.StatusOK {
					t.Errorf("%s %s reported success while the database was down", call.method, call.url)
				}
				for _, part := range []string{secret, secretHost, "hunter2", "db_owner", "neon.tech", "sslmode"} {
					if strings.Contains(rec.Body.String(), part) {
						t.Errorf("%s %s answered with %q in the body: %s", call.method, call.url, part, rec.Body.String())
					}
				}
			}
		})
	}
}

// TestADeploymentWithNoDatabaseHasNothingToClaim. Claiming needs somewhere to
// publish into, and a deployment that keeps nothing is not failing: it simply
// does not do this.
func TestADeploymentWithNoDatabaseHasNothingToClaim(t *testing.T) {
	claimingOn(t)
	useStore(t, nil, pgstore.ErrNotConfigured)
	rec := askClaim(http.MethodPost, "/api/claim?login=octocat")
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403 (body: %s)", rec.Code, rec.Body.String())
	}
	if msg, _ := claimBody(t, rec)["error"].(string); !strings.Contains(msg, "keeps no scans") {
		t.Errorf("the refusal does not say why: %q", msg)
	}
}

// TestAScanThatCouldNotBeRunLeavesTheProofStanding. The proof is written down
// before the scan, so a scan that failed is one the visitor can come back for
// without publishing the string again.
func TestAScanThatCouldNotBeRunLeavesTheProofStanding(t *testing.T) {
	claimingOn(t)
	f := standingFor("octocat", standingToken)
	useStore(t, f, nil)
	gistsOf(t, "octocat", aGist("octocat", true, standingToken))
	useClaimScan(t, func(string) (*model.Report, int, string) {
		return nil, http.StatusTooManyRequests, "GitHub's anonymous allowance for this server is used up."
	})

	rec := askClaim(http.MethodPost, "/api/claim?login=octocat&verify=1&proof="+standingSecret)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("status = %d, want the status the scan failed with (body: %s)", rec.Code, rec.Body.String())
	}
	if msg, _ := claimBody(t, rec)["error"].(string); !strings.Contains(msg, "stands") {
		t.Errorf("the visitor is not told the proof still stands: %q", msg)
	}
	if f.proved != 1 {
		t.Error("the proof was not written down before the scan was tried")
	}
	if f.published["octocat"] {
		t.Error("a page with no scan behind it was published")
	}
}

// TestVerifyingForAnAccountGitHubDoesNotHaveIsSaidInWords.
//
// Found by running the route: asking GitHub for the gists of a login nobody
// has answered 404, which fell through to the catch all and reached the
// visitor as "502: ghclient: not found: https://api.github.com/users/.../
// gists?per_page=100". Wrong status, and the address of the request is of
// no use to whoever is reading it.
func TestVerifyingForAnAccountGitHubDoesNotHaveIsSaidInWords(t *testing.T) {
	code, msg := explain(fmt.Errorf("%w: %s", ghclient.ErrNotFound,
		"https://api.github.com/users/nobody-has-this/gists?per_page=100"), "nobody-has-this", true)
	if code != http.StatusNotFound {
		t.Errorf("status = %d, want 404: GitHub having no such account is an answer", code)
	}
	if !strings.Contains(msg, "nobody-has-this") {
		t.Errorf("the message does not name the account: %q", msg)
	}
	if strings.Contains(msg, "http") || strings.Contains(msg, "gists?per_page") {
		t.Errorf("the request address reached the visitor: %q", msg)
	}
}

// TestNoErrorCarriesARequestAddressToAVisitor: the catch all used to hand
// back whatever the client said, and the client says which address it was
// asking.
func TestNoErrorCarriesARequestAddressToAVisitor(t *testing.T) {
	for _, tc := range []struct{ name, in string }{
		{"one address", "something failed at https://api.github.com/users/x/gists?per_page=100 while reading"},
		{"two", "https://api.github.com/a then https://github.com/b"},
		{"nothing but an address", "https://api.github.com/users/x"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, msg := explain(errors.New(tc.in), "target", true)
			if code != http.StatusBadGateway {
				t.Errorf("status = %d", code)
			}
			if strings.Contains(msg, "http") {
				t.Errorf("an address survived: %q", msg)
			}
			if strings.TrimSpace(msg) == "" {
				t.Errorf("the message was emptied instead of replaced")
			}
		})
	}
	// The cases that were already handled keep their own wording.
	if code, _ := explain(errors.New("not found on GitHub"), "target", true); code != http.StatusNotFound {
		t.Errorf("a wrapped missing account = %d", code)
	}
	if code, _ := explain(errors.New("Bad credentials"), "target", false); code != http.StatusUnauthorized {
		t.Errorf("a bad token = %d", code)
	}
}

// TestThePublishedStringIsNotAnAuthenticator. The instructions require the
// claim string to be put in a PUBLIC gist, so everybody who can read that
// gist holds it. Taking it as the thing that says who is asking let any
// stranger take the page down, or force this deployment to rescan and
// republish an account, which is a claim this deployment makes about a
// person being changed by somebody who is not that person.
//
// The published half shows the account agreed. The private half shows it is
// the account asking. One string cannot do both.
func TestThePublishedStringIsNotAnAuthenticator(t *testing.T) {
	for _, route := range []struct{ method, url string }{
		{http.MethodPost, "/api/claim?login=octocat&verify=1&proof=" + standingToken},
		{http.MethodDelete, "/api/claim?login=octocat&proof=" + standingToken},
	} {
		claimingOn(t)
		f := standingFor("octocat", standingToken)
		useStore(t, f, nil)
		gistsOf(t, "octocat", aGist("octocat", true, "proving gosint: "+standingToken))
		scans := useClaimScan(t, aServerScan)

		rec := askClaim(route.method, route.url)
		if rec.Code != http.StatusForbidden {
			t.Errorf("%s answered %d to the string anybody can read, want 403: %s",
				route.method, rec.Code, rec.Body.String())
		}
		if f.dropped != 0 || f.proved != 0 || *scans != 0 {
			t.Errorf("%s acted on the published string: dropped %d, proved %d, scans %d",
				route.method, f.dropped, f.proved, *scans)
		}
	}
}

// TestAClaimFromBeforeTheTwoHalvesFailsClosed. A claim issued before the
// private half existed has none, and the only other thing that could be
// accepted is the published half, which is the hole. So it is refused and
// the caller is told to ask for a new pair.
func TestAClaimFromBeforeTheTwoHalvesFailsClosed(t *testing.T) {
	claimingOn(t)
	f := standingWith("octocat", standingToken, "")
	useStore(t, f, nil)
	gistsOf(t, "octocat", aGist("octocat", true, "proving gosint: "+standingToken))
	scans := useClaimScan(t, aServerScan)

	rec := askClaim(http.MethodPost, "/api/claim?login=octocat&verify=1&proof="+standingToken)
	if rec.Code != http.StatusForbidden {
		t.Errorf("status = %d, want 403: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "ask for a new pair") {
		t.Errorf("the caller is not told what to do: %s", rec.Body.String())
	}
	if f.proved != 0 || *scans != 0 {
		t.Error("a claim with no private half was acted on")
	}
}
