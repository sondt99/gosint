package pgstore

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

// aClaimRow is one row of the claims table as the database sends it: every
// value as text, and a null for a claim nobody has proved.
func aClaimRow(login, token, expires, verified string) map[string]any {
	r := map[string]any{
		"login": login, "token": token,
		"issued_at": "2026-12-12 10:00:00+00", "expires_at": expires,
	}
	if verified == "" {
		r["verified_at"] = nil
	} else {
		r["verified_at"] = verified
	}
	return r
}

// issuedClaim is the answer to the batch IssueClaim sends: the tidy, the
// write, and the read back that returns the claim that is standing.
func issuedClaim(rows string) string {
	return `{"results":[{"rows":[],"rowCount":0},{"rows":[],"rowCount":1},` + rows + `]}`
}

// aToken is a claim string in the shape this package issues, written out so a
// test does not depend on what the generator happened to produce.
const aToken = "gosint-AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"

// aSecret is the private half: the string a claim is acted on with, which
// is never published and never sent twice.
const aSecret = "gosint-BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB"

func TestAClaimStringIsUnguessableAndSaysNothingAboutTheLogin(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 200; i++ {
		token, err := NewClaimToken()
		if err != nil {
			t.Fatalf("NewClaimToken: %v", err)
		}
		if !ValidClaimToken(token) {
			t.Fatalf("a freshly minted string is not one this store accepts: %q", token)
		}
		if seen[token] {
			t.Fatalf("the same string was minted twice: %q", token)
		}
		seen[token] = true
		// Nothing of a login in it: a string anybody could work out from the
		// name it is for would prove nothing at all.
		for _, login := range []string{"octocat", "acme-corp", "a-friend"} {
			if strings.Contains(strings.ToLower(token), login) {
				t.Errorf("the string carries the login: %q", token)
			}
		}
	}
	for _, bad := range []string{
		"", "gosint-", aToken[:len(aToken)-1], aToken + "A", strings.ToLower(aToken),
		"gosint-" + strings.Repeat("0", 32), "gosint-" + strings.Repeat("A", 31) + "/",
		"octocat", "' OR 1=1 --", "gosint AAAA",
	} {
		if ValidClaimToken(bad) {
			t.Errorf("ValidClaimToken(%q) = true, want false", bad)
		}
	}
}

func TestIssuingIsOneTransactionThatReadsTheLiveClaimBack(t *testing.T) {
	f := newFakeDB(t)
	f.route(rule{has: "DELETE FROM claims", body: issuedClaim(someRows(
		aClaimRow("octocat", aToken, "2026-12-12 10:30:00+00", "")))})
	s := f.store(madeUp)

	got, err := s.IssueClaim(context.Background(), "octocat", aToken, aSecret)
	if err != nil {
		t.Fatalf("IssueClaim: %v", err)
	}
	if got.Login != "octocat" || got.Token != aToken || got.Verified() {
		t.Errorf("claim = %+v, want the one the database holds, unproved", got)
	}
	if got.ExpiresAt.IsZero() || !got.ExpiresAt.After(got.IssuedAt) {
		t.Errorf("the claim runs from %v to %v", got.IssuedAt, got.ExpiresAt)
	}

	seen := f.seen[0]
	if !isBatch(seen) {
		t.Error("issuing was not sent as one transaction, so a tidy and a write could half happen")
	}
	stmts := statements(seen)
	if len(stmts) != 3 {
		t.Fatalf("%d statements, want the tidy, the write and the read back: %v", len(stmts), stmts)
	}
	// The write only replaces a row that has run out, which is what makes a
	// live claim stand and what stops this being a way to fill the table.
	if !strings.Contains(stmts[1], "ON CONFLICT (login) DO UPDATE") || !strings.Contains(stmts[1], "claims.expires_at <= now()") {
		t.Errorf("the write would replace a claim that is still standing: %s", stmts[1])
	}
	// Every expiry is the database's, never this process's clock.
	if strings.Contains(stmts[1], "2026") {
		t.Errorf("a date was written into the statement: %s", stmts[1])
	}
	// Four now: the login, the string that gets published, the one that
	// does not, and the life. The two strings go in as parameters like
	// everything else, so neither can reach the statement text.
	params := paramsOf(seen, 1)
	if len(params) != 4 || params[0] != "octocat" || params[1] != aToken || params[2] != aSecret {
		t.Errorf("params = %v, want the login and both strings apart from the statement", params)
	}
	if life, ok := params[3].(float64); !ok || time.Duration(life)*time.Second != ClaimLife {
		t.Errorf("the claim was given %v seconds, want ClaimLife", params[3])
	}
	if strings.Contains(stmts[1], aSecret) || strings.Contains(stmts[1], aToken) {
		t.Errorf("a claim string was written into the statement: %s", stmts[1])
	}
}

// TestIssuingTwiceKeepsTheStringAlreadyStanding. A second request must not
// quietly invalidate a string the account may already have published, and must
// not write a second row either.
func TestIssuingTwiceKeepsTheStringAlreadyStanding(t *testing.T) {
	const standing = "gosint-BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB"
	f := newFakeDB(t)
	f.route(rule{has: "DELETE FROM claims", body: issuedClaim(someRows(
		aClaimRow("octocat", standing, "2026-12-12 10:30:00+00", "2026-12-12 10:05:00+00")))})
	s := f.store(madeUp)

	got, err := s.IssueClaim(context.Background(), "octocat", aToken, aSecret)
	if err != nil {
		t.Fatalf("IssueClaim: %v", err)
	}
	if got.Token != standing {
		t.Errorf("token = %q, want the one already standing", got.Token)
	}
	if !got.Verified() {
		t.Error("a claim that has been proved does not read as proved")
	}
}

func TestIssuingRefusesWhatCouldNotBeAClaim(t *testing.T) {
	f := newFakeDB(t)
	s := f.store(madeUp)
	for _, login := range []string{"", "not a login", "a--b", "-x", "x/y", "'; DROP TABLE claims; --"} {
		if _, err := s.IssueClaim(context.Background(), login, aToken, aSecret); err == nil {
			t.Errorf("a claim for %q was issued", login)
		}
	}
	for _, token := range []string{"", "octocat", strings.ToLower(aToken), "gosint-short"} {
		if _, err := s.IssueClaim(context.Background(), "octocat", token, aSecret); err == nil {
			t.Errorf("a claim was written with %q as its string", token)
		}
	}
	if len(f.seen) != 0 {
		t.Errorf("%d request(s) were made for claims that were refused", len(f.seen))
	}
}

// TestAClaimThatRanOutIsNotAnAnswer. An expired row is not a claim: the string
// in it is no longer one this deployment accepts, and reading it back as live
// would let a string stand for ever.
func TestAClaimThatRanOutIsNotAnAnswer(t *testing.T) {
	f := newFakeDB(t)
	f.route(rule{has: "FROM claims WHERE login", body: someRows()})
	s := f.store(madeUp)

	if _, err := s.LiveClaim(context.Background(), "octocat"); !errors.Is(err, ErrNoRow) {
		t.Errorf("LiveClaim with nothing standing = %v, want ErrNoRow", err)
	}
	if q := statements(f.seen[0])[0]; !strings.Contains(q, "expires_at > now()") {
		t.Errorf("the lookup does not ask whether the claim is still standing: %s", q)
	}
	// A name that cannot be a login costs no request at all.
	before := len(f.seen)
	if _, err := s.LiveClaim(context.Background(), "not a login"); !errors.Is(err, ErrNoRow) {
		t.Errorf("LiveClaim of a bad login = %v, want ErrNoRow", err)
	}
	if len(f.seen) != before {
		t.Error("a request was made for a name that cannot be a login")
	}
}

func TestProvingStandsTheClaimForAMonthAndOnlyWhileItIsLive(t *testing.T) {
	f := newFakeDB(t)
	f.route(rule{has: "UPDATE claims", body: someRows(
		aClaimRow("octocat", aToken, "2027-01-11 10:00:00+00", "2026-12-12 10:10:00+00"))})
	s := f.store(madeUp)

	got, err := s.ProveClaim(context.Background(), "octocat")
	if err != nil {
		t.Fatalf("ProveClaim: %v", err)
	}
	if !got.Verified() || got.ExpiresAt.Before(got.VerifiedAt) {
		t.Errorf("claim = %+v, want it proved and standing", got)
	}
	q := statements(f.seen[0])[0]
	if !strings.Contains(q, "expires_at > now()") {
		t.Errorf("a claim that had already run out could be proved: %s", q)
	}
	params := paramsOf(f.seen[0], 0)
	if len(params) != 2 {
		t.Fatalf("params = %v", params)
	}
	if stands, ok := params[1].(float64); !ok || time.Duration(stands)*time.Second != ProofStands {
		t.Errorf("the proof was stood for %v seconds, want ProofStands", params[1])
	}

	// Nothing came back: the claim ran out while it was being checked.
	f.route(rule{has: "UPDATE claims", body: someRows()})
	if _, err := s.ProveClaim(context.Background(), "octocat"); !errors.Is(err, ErrNoRow) {
		t.Errorf("proving a claim that is gone = %v, want ErrNoRow", err)
	}
}

func TestDroppingAClaim(t *testing.T) {
	f := newFakeDB(t)
	f.route(rule{has: "DELETE FROM claims WHERE login", body: touched(1)})
	s := f.store(madeUp)
	if err := s.DropClaim(context.Background(), "octocat"); err != nil {
		t.Fatalf("DropClaim: %v", err)
	}
	f.route(rule{has: "DELETE FROM claims WHERE login", body: touched(0)})
	if err := s.DropClaim(context.Background(), "octocat"); !errors.Is(err, ErrNoRow) {
		t.Errorf("dropping what is not there = %v, want ErrNoRow", err)
	}
}

func TestClaimsSaySoWhenNoDatabaseIsConfigured(t *testing.T) {
	var s *Store
	ctx := context.Background()
	if _, err := s.IssueClaim(ctx, "octocat", aToken, aSecret); !errors.Is(err, ErrNotConfigured) {
		t.Errorf("IssueClaim on no store = %v, want ErrNotConfigured", err)
	}
	if _, err := s.LiveClaim(ctx, "octocat"); !errors.Is(err, ErrNotConfigured) {
		t.Errorf("LiveClaim on no store = %v, want ErrNotConfigured", err)
	}
	if _, err := s.ProveClaim(ctx, "octocat"); !errors.Is(err, ErrNotConfigured) {
		t.Errorf("ProveClaim on no store = %v, want ErrNotConfigured", err)
	}
	if err := s.DropClaim(ctx, "octocat"); !errors.Is(err, ErrNotConfigured) {
		t.Errorf("DropClaim on no store = %v, want ErrNotConfigured", err)
	}
}

// TestAClaimFailureNeverCarriesTheCredential. These errors reach a visitor
// through the claim route, so they go through the same scrubbing as every
// other failure in this package.
func TestAClaimFailureNeverCarriesTheCredential(t *testing.T) {
	const secret = "postgresql://db-user:hunter2@db-host.example.neon.tech/the-db"
	f := newFakeDB(t)
	f.answer = func(map[string]any) (int, string) {
		return http.StatusBadRequest,
			`{"message":"could not connect to db-host.example.neon.tech using ` + secret + `","code":"08006"}`
	}
	s := f.store(secret)
	ctx := context.Background()
	for _, call := range []struct {
		name string
		run  func() error
	}{
		{"issuing", func() error { _, err := s.IssueClaim(ctx, "octocat", aToken, aSecret); return err }},
		{"reading", func() error { _, err := s.LiveClaim(ctx, "octocat"); return err }},
		{"proving", func() error { _, err := s.ProveClaim(ctx, "octocat"); return err }},
		{"dropping", func() error { return s.DropClaim(ctx, "octocat") }},
	} {
		err := call.run()
		if err == nil {
			t.Fatalf("%s: the failure was not reported", call.name)
		}
		for _, part := range []string{secret, "hunter2", "db-user", "db-host", "neon.tech"} {
			if strings.Contains(Safe(err), part) {
				t.Errorf("%s: the message carries %q: %s", call.name, part, Safe(err))
			}
		}
	}
}

// TestLiveClaims is the one live test of this table: the migration that makes
// it, and every query that touches it, against the real database.
//
// It writes nothing but its own probe account, and takes that away again.
func TestLiveClaims(t *testing.T) {
	s := liveStore(t)
	ctx := context.Background()
	if err := s.Migrate(ctx); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	applied, err := s.Applied(ctx)
	if err != nil {
		t.Fatalf("Applied: %v", err)
	}
	if len(applied) == 0 || applied[0] != Newest() {
		t.Fatalf("the database has steps %v, want the newest to be %d", applied, Newest())
	}

	const login = "probe-claim"
	t.Cleanup(func() { _ = s.DropClaim(context.Background(), login) })
	_ = s.DropClaim(ctx, login)

	first, err := NewClaimToken()
	if err != nil {
		t.Fatal(err)
	}
	claim, err := s.IssueClaim(ctx, login, first, aSecret)
	if err != nil {
		t.Fatalf("IssueClaim: %v", err)
	}
	if claim.Token != first || claim.Login != login || claim.Verified() {
		t.Fatalf("claim = %+v, want the string just minted, unproved", claim)
	}
	if left := time.Until(claim.ExpiresAt); left <= 0 || left > ClaimLife+time.Minute {
		t.Errorf("the claim stands for %v, want about %v", left, ClaimLife)
	}

	// Asking again keeps the string that is standing, and writes no second row.
	second, err := NewClaimToken()
	if err != nil {
		t.Fatal(err)
	}
	again, err := s.IssueClaim(ctx, login, second, aSecret)
	if err != nil {
		t.Fatalf("IssueClaim again: %v", err)
	}
	if again.Token != first {
		t.Errorf("a second ask replaced a string that was still standing")
	}

	// The login is case insensitive here as everywhere else: one account is
	// one row, however it is asked for.
	live, err := s.LiveClaim(ctx, "PROBE-Claim")
	if err != nil {
		t.Fatalf("LiveClaim: %v", err)
	}
	if live.Token != first {
		t.Errorf("LiveClaim = %+v, want the standing claim", live)
	}

	proved, err := s.ProveClaim(ctx, login)
	if err != nil {
		t.Fatalf("ProveClaim: %v", err)
	}
	if !proved.Verified() {
		t.Fatal("the proof was not written down")
	}
	if stands := time.Until(proved.ExpiresAt); stands < ProofStands-time.Hour || stands > ProofStands+time.Hour {
		t.Errorf("the proof stands for %v, want about %v", stands, ProofStands)
	}
	// A proved claim is still the live one, with the same string.
	if back, err := s.LiveClaim(ctx, login); err != nil || back.Token != first || !back.Verified() {
		t.Errorf("after proving, LiveClaim = %+v, %v", back, err)
	}

	// The database holds the shape of a claim string too, so a row cannot be
	// written with anything else by anything holding the credential.
	if _, err := s.c.Exec(ctx, `INSERT INTO claims (login, token, expires_at)
		VALUES ($1, 'not-a-claim-string', now() + interval '1 hour')`, login+"-bad"); err == nil {
		_, _ = s.c.Exec(ctx, `DELETE FROM claims WHERE login = $1`, login+"-bad")
		t.Error("the database accepted a claim string of its own invention")
	}

	if err := s.DropClaim(ctx, login); err != nil {
		t.Fatalf("DropClaim: %v", err)
	}
	if _, err := s.LiveClaim(ctx, login); !errors.Is(err, ErrNoRow) {
		t.Errorf("after DropClaim, LiveClaim = %v, want ErrNoRow", err)
	}
	if err := s.DropClaim(ctx, login); !errors.Is(err, ErrNoRow) {
		t.Errorf("dropping what is gone = %v, want ErrNoRow", err)
	}

	// A claim is not tied to a stored scan, which is the ordinary case: the
	// route proves control first and scans after. Nothing was stored for this
	// account at any point above, and all of it worked.
	if _, _, err := s.Latest(ctx, login); !errors.Is(err, ErrNoRow) {
		t.Errorf("this test stored a scan it did not mean to: %v", err)
	}
}

// TestRemovingAnAccountTakesItsClaimAndItsRunsWithIt. Deleting the profile
// alone left the claim standing for up to its full life, so whoever still
// held its private half could republish the page somebody had just asked to
// have taken down, and a half finished run held a copy of the report inside
// the deletion.
//
// One transaction: a removal that half happened is worse than one that did
// not, because the caller is told it failed while the page is already gone.
func TestRemovingAnAccountTakesItsClaimAndItsRunsWithIt(t *testing.T) {
	f := newFakeDB(t)
	f.answer = func(map[string]any) (int, string) {
		// Three answers in one batch; the last is the profile, and its row
		// count is what says the account was there at all.
		return http.StatusOK, `{"results":[{"rows":[],"rowCount":1},{"rows":[],"rowCount":0},{"rows":[],"rowCount":1}]}`
	}
	s := f.store(madeUp)
	if err := s.Delete(context.Background(), "octocat"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if len(f.seen) != 1 {
		t.Fatalf("the removal was %d requests, want one transaction", len(f.seen))
	}
	stmts := statements(f.seen[0])
	for _, table := range []string{"claims", "runs", "profiles"} {
		found := false
		for _, q := range stmts {
			if strings.Contains(q, "DELETE FROM "+table) {
				found = true
			}
		}
		if !found {
			t.Errorf("removal left %s behind: %v", table, stmts)
		}
	}
}

// TestAListingOfAnImpossibleAccountIsNotAnEmptyList. Answering nil, nil said
// "this account has no scans", which is a fact about an account, and no such
// account was named. Every sibling lookup here answers ErrNoRow.
func TestAListingOfAnImpossibleAccountIsNotAnEmptyList(t *testing.T) {
	f := newFakeDB(t)
	s := f.store(madeUp)
	for _, login := range []string{"", "-nope", strings.Repeat("a", 40), "a/b"} {
		got, err := s.ListScans(context.Background(), login, 10)
		if !errors.Is(err, ErrNoRow) {
			t.Errorf("ListScans(%q) = %v, %v; want ErrNoRow", login, got, err)
		}
	}
	if len(f.seen) != 0 {
		t.Errorf("a login that cannot exist was sent to the database %d time(s)", len(f.seen))
	}
}

// TestARefusalDoesNotStateACountNobodyRead. The daily cap is enforced by the
// database's own condition, so the refusal stands whether or not the count
// behind it can be read back. Filling the count in with the limit stated an
// unmeasured number as a measurement, inside the one package whose job is
// not to do that.
func TestARefusalDoesNotStateACountNobodyRead(t *testing.T) {
	unread := &TooSoonError{Login: "octocat", Limit: ScansPerDay}
	if strings.Contains(unread.Error(), fmt.Sprint(ScansPerDay)+" times") {
		t.Errorf("a count nobody read was published as one: %s", unread.Error())
	}
	if !strings.Contains(unread.Error(), "could not be read back") {
		t.Errorf("nothing says the count was not read: %s", unread.Error())
	}
	read := &TooSoonError{Login: "octocat", Used: 3, UsedRead: true, Limit: ScansPerDay}
	if !strings.Contains(read.Error(), "scanned 3 times") {
		t.Errorf("a count that WAS read is not stated: %s", read.Error())
	}
}
