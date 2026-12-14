package pgstore

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"
)

/* ------------------------------------------------- how large it may grow --- */

func TestTheCeilingIsReadFromTheEnvironment(t *testing.T) {
	const mb = 1 << 20
	for _, c := range []struct {
		raw  string
		want int64
		why  string
	}{
		{"", DefaultMaxMB * mb, "unset is the default"},
		{"   ", DefaultMaxMB * mb, "blank is unset"},
		{"512", 512 * mb, "a number of megabytes"},
		{" 64 ", 64 * mb, "spaces around it are not part of it"},
		{"0", 0, "zero is no ceiling at all, for a database looked after elsewhere"},
		{"-1", DefaultMaxMB * mb, "a negative ceiling is not one"},
		{"512MB", DefaultMaxMB * mb, "a unit nobody parses is not a number"},
		{"1e6", DefaultMaxMB * mb, "nor is that"},
		{"99999999999999", DefaultMaxMB * mb, "past a petabyte it is a typing mistake"},
	} {
		if got := ceilingFrom(c.raw); got != c.want {
			t.Errorf("ceilingFrom(%q) = %d, want %d: %s", c.raw, got, c.want, c.why)
		}
	}
}

// TestTheDefaultCeilingFitsAThousandAccounts holds the arithmetic the default
// was chosen by (issue #47) against the number itself, so that changing one
// without the other shows up here.
func TestTheDefaultCeilingFitsAThousandAccounts(t *testing.T) {
	// Measured from a real run history: the largest full scan is 370,362
	// bytes stored, after gzip.
	const measured = 370362
	fits := (DefaultMaxMB << 20) / measured
	if fits < 1000 {
		t.Errorf("the default ceiling holds %d of the largest measured scans, want at least the thousand accounts issue #47 counts", fits)
	}
	// And it stays well under the gigabyte a small managed plan gives, with
	// room for the fifth that table, index and TOAST add on top.
	if whole := float64(DefaultMaxMB) * 1.2; whole > 700 {
		t.Errorf("%d MB of reports is about %.0f MB of database, which is not a safe share of a 1 GB plan", DefaultMaxMB, whole)
	}
}

// TestWhatIsKeptAndWhatMayBeWrittenAgree. The two numbers are a pair: how
// many readings of an account are kept, and how many may be taken in a day.
// Move one without the other and the store either fills far faster than its
// history is deep, or keeps room for readings nobody may take.
//
// Thirty against three a day is the last ten days of an account somebody is
// watching closely, and far longer for one scanned now and again.
func TestWhatIsKeptAndWhatMayBeWrittenAgree(t *testing.T) {
	if KeepPerAccount < ScansPerDay {
		t.Errorf("the store keeps %d readings and takes %d a day, so a day of scanning pushes out readings from the same day",
			KeepPerAccount, ScansPerDay)
	}
	if days := KeepPerAccount / ScansPerDay; days < 7 {
		t.Errorf("at %d a day, %d readings is %d day(s) of history, which is not a history",
			ScansPerDay, KeepPerAccount, days)
	}
	// Measured on the live store: a reading is 78 KB after gzip on average
	// and 227 KB at its largest. A full account must stay a small share of
	// the default ceiling, or one account crowds out every other.
	const biggest = 227 << 10
	if share := float64(KeepPerAccount*biggest) / float64(DefaultMaxMB<<20); share > 0.05 {
		t.Errorf("a full history of the largest account is %.1f%% of the ceiling, which is too much for one account", share*100)
	}
}

/* ------------------------------------------------- a write against it --- */

// roomRule answers the question Save asks before it writes: what the store
// holds, and how many readings of this account it already has.
//
// A count and not a yes or no. A write is only a replacement once the
// account is at KeepPerAccount; every write before that is growth, and the
// ceiling applies to it like any other.
func roomRule(held int64, kept int) rule {
	return rule{has: "AS kept", reply: func(map[string]any) string {
		return someRows(map[string]any{
			"held": strconv.FormatInt(held, 10),
			"kept": strconv.Itoa(kept),
		})
	}}
}

// trimLimit reads how many scans the write told the database to keep.
func trimLimit(t *testing.T, body map[string]any) int64 {
	t.Helper()
	params := paramsOf(body, 3)
	if len(params) != 2 {
		t.Fatalf("the trim was sent with %d parameters", len(params))
	}
	n, ok := params[1].(float64)
	if !ok {
		t.Fatalf("the trim limit is %T, want a number", params[1])
	}
	return int64(n)
}

func TestAStoreWithRoomStillKeepsOnlyTheNewest(t *testing.T) {
	f := newFakeDB(t)
	f.route(roomRule(0, 0), rule{has: "pg_advisory_xact_lock", body: saved("42", 0)})
	s := f.store(madeUp)
	s.ceiling = 1 << 30

	wrote, err := s.Save(context.Background(), aScan("octocat"))
	if err != nil {
		t.Fatalf("Save: %v", err)
	}
	if wrote.ID != 42 || wrote.Trimmed != 0 {
		t.Errorf("wrote = %+v, want the id and nothing replaced", wrote)
	}
	writes := f.sent("INSERT INTO profiles")
	if len(writes) != 1 {
		t.Fatalf("%d writes, want one", len(writes))
	}
	if got := trimLimit(t, writes[0]); got != KeepPerAccount {
		t.Errorf("the trim kept %d, want the %d the store keeps", got, KeepPerAccount)
	}
	// The question that decided it reads no report: it is the sum of the
	// lengths, not of the values.
	asked := f.sent("AS kept")
	if len(asked) != 1 {
		t.Fatalf("%d questions about room, want one", len(asked))
	}
	if q := statements(asked[0])[0]; strings.Contains(q, "encode(") {
		t.Errorf("the question about room reads reports: %s", q)
	}
}

// TestHowFullTheStoreIsDoesNotChangeWhatIsKept. It used to: the number fell
// from ten towards two as the store filled. One does not fall any further,
// so a half full store trims exactly as an empty one does, and the only
// thing fullness still decides is whether a new account fits at all.
func TestHowFullTheStoreIsDoesNotChangeWhatIsKept(t *testing.T) {
	for _, held := range []int64{0, 500_000, 900_000, 1_000_000} {
		f := newFakeDB(t)
		f.route(roomRule(held, KeepPerAccount), rule{has: "pg_advisory_xact_lock", body: saved("43", 1)})
		s := f.store(madeUp)
		s.ceiling = 1_000_000

		wrote, err := s.Save(context.Background(), aScan("octocat"))
		if err != nil {
			t.Fatalf("Save at %d held: %v", held, err)
		}
		if wrote.Trimmed != 1 {
			t.Errorf("at %d held, wrote = %+v, want the one scan the database said it replaced", held, wrote)
		}
		if got := trimLimit(t, f.sent("INSERT INTO profiles")[0]); got != KeepPerAccount {
			t.Errorf("at %d held, the trim kept %d, want %d", held, got, KeepPerAccount)
		}
	}
}

// TestAFullStoreTakesNoNewAccount is the ceiling itself. Nothing is written
// and nothing is removed: what goes is a person's decision, never a side
// effect of somebody else's scan.
func TestAFullStoreTakesNoNewAccount(t *testing.T) {
	f := newFakeDB(t)
	f.route(roomRule(1_000, 0))
	s := f.store(madeUp)
	s.ceiling = 1_000

	_, err := s.Save(context.Background(), aScan("octocat"))
	if !errors.Is(err, ErrFull) {
		t.Fatalf("Save into a full store = %v, want ErrFull", err)
	}
	var full *FullError
	if !errors.As(err, &full) {
		t.Fatalf("the refusal carries no numbers: %v", err)
	}
	if full.Held != 1_000 || full.Ceiling != 1_000 || full.Asked <= 0 {
		t.Errorf("the refusal says %+v", full)
	}
	if n := len(f.sent("INSERT INTO profiles")); n != 0 {
		t.Errorf("%d writes were made by a refused save", n)
	}
	if n := len(f.sent("DELETE")); n != 0 {
		t.Errorf("a refused save removed something")
	}
	// The words a person reads say what is full and how full, and nothing
	// about where the database is.
	for _, want := range []string{"full", "MB"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not say %q: %s", want, err)
		}
	}
}

// TestAFullStoreStillRefreshesWhatItHas: an account already kept is written
// whatever the fill, because its new scan replaces the one that was there
// and the total barely moves. The nine this one reports are what a database
// restored from an older build could still be holding.
func TestAFullStoreStillRefreshesWhatItHas(t *testing.T) {
	f := newFakeDB(t)
	f.route(roomRule(2_000, KeepPerAccount), rule{has: "pg_advisory_xact_lock", body: saved("44", 9)})
	s := f.store(madeUp)
	s.ceiling = 1_000

	wrote, err := s.Save(context.Background(), aScan("octocat"))
	if err != nil {
		t.Fatalf("Save of an account the store already keeps = %v, want it written", err)
	}
	if wrote.Trimmed != 9 {
		t.Errorf("the write replaced %d scans, want the 9 the database said it removed", wrote.Trimmed)
	}
	if got := trimLimit(t, f.sent("INSERT INTO profiles")[0]); got != KeepPerAccount {
		t.Errorf("the trim kept %d, want %d", got, KeepPerAccount)
	}
}

func TestAStoreWithNoCeilingAsksNothingBeforeWriting(t *testing.T) {
	f := newFakeDB(t)
	f.route(rule{has: "pg_advisory_xact_lock", body: saved("45", 0)})
	s := f.store(madeUp)
	s.ceiling = 0

	if _, err := s.Save(context.Background(), aScan("octocat")); err != nil {
		t.Fatalf("Save: %v", err)
	}
	// Named by the sum the ceiling is counted in, not by a word the write's
	// own conditions also use.
	if n := len(f.sent(heldBytes)); n != 0 {
		t.Errorf("a store with no ceiling asked %d times what it holds", n)
	}
}

// TestAStoreThatCannotSayWhatItHoldsDoesNotWriteBlind. A failure reading the
// size is the same failure the write would hit a moment later, and writing
// anyway would be the one case that passes the ceiling silently.
func TestAStoreThatCannotSayWhatItHoldsDoesNotWriteBlind(t *testing.T) {
	f := newFakeDB(t)
	f.route(rule{has: "AS kept", status: http.StatusInternalServerError,
		body: `{"message":"the server is not well","code":"57P03"}`})
	s := f.store(madeUp)
	s.ceiling = 1 << 30

	if _, err := s.Save(context.Background(), aScan("octocat")); err == nil {
		t.Fatal("a save went ahead with no idea how full the store is")
	}
	if n := len(f.sent("INSERT INTO profiles")); n != 0 {
		t.Errorf("%d writes were made after the size could not be read", n)
	}
}

/* ------------------------------------------------ what would go first --- */

func TestWhatWouldGoFirst(t *testing.T) {
	day := func(d int) string {
		return time.Date(2026, 12, d, 8, 0, 0, 0, time.UTC).Format("2006-01-02 15:04:05.999999-07")
	}
	f := newFakeDB(t)
	f.route(rule{has: "FROM profiles p LEFT JOIN scans s", body: someRows(
		map[string]any{"login": "read-often", "published": "t", "updated_at": day(1), "last_read_at": day(11), "scans": "3", "bytes": "300"},
		map[string]any{"login": "read-long-ago", "published": "t", "updated_at": day(1), "last_read_at": day(2), "scans": "1", "bytes": "100"},
		map[string]any{"login": "quiet-and-old", "published": "f", "updated_at": day(1), "last_read_at": day(3), "scans": "2", "bytes": "200"},
		map[string]any{"login": "quiet-and-read", "published": "f", "updated_at": day(1), "last_read_at": day(9), "scans": "2", "bytes": "200"},
		// No read on record: its clock starts at its last write instead, so
		// it falls among the others by that date rather than ahead of all of
		// them.
		map[string]any{"login": "never-read", "published": "f", "updated_at": day(4), "last_read_at": nil, "scans": "1", "bytes": "100"},
	)})
	s := f.store(madeUp)

	got, err := s.Candidates(context.Background())
	if err != nil {
		t.Fatalf("Candidates: %v", err)
	}
	want := []string{"quiet-and-old", "never-read", "quiet-and-read", "read-long-ago", "read-often"}
	if len(got) != len(want) {
		t.Fatalf("%d candidates, want %d", len(got), len(want))
	}
	for i := range want {
		if got[i].Login != want[i] {
			t.Errorf("candidate %d is %q, want %q (order: %v)", i, got[i].Login, want[i], logins(got))
		}
	}
	// Unpublished before published, whatever the dates say.
	for i, c := range got {
		if c.Published && i < 3 {
			t.Errorf("a published account is at %d, before an unpublished one", i)
		}
	}
	if got[0].Scans != 2 || got[0].Bytes != 200 {
		t.Errorf("a candidate says %d scans and %d bytes, want what removing it would take away", got[0].Scans, got[0].Bytes)
	}
	// An account with no read on record is not simply first: the stamp is
	// new, and a page written a minute ago has had no chance to be read.
	if got[1].Login != "never-read" || !got[1].LastReadAt.IsZero() {
		t.Errorf("the account with no read on record is %+v", got[1])
	}
	// The listing reads no report.
	if q := statements(f.sent("FROM profiles p LEFT JOIN scans s")[0])[0]; strings.Contains(q, "encode(") {
		t.Errorf("the listing of what would go first reads reports: %s", q)
	}
}

func logins(in []Candidate) []string {
	out := make([]string, 0, len(in))
	for _, c := range in {
		out = append(out, c.Login)
	}
	return out
}

func TestTwoAccountsThatLookTheSameComeBackInTheSameOrder(t *testing.T) {
	same := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	a := Candidate{Login: "beta", UpdatedAt: same, LastReadAt: same}
	b := Candidate{Login: "alpha", UpdatedAt: same, LastReadAt: same}
	if goesBefore(a, b) || !goesBefore(b, a) {
		t.Error("a tie is not settled by the login, so the order would wander between runs")
	}
}

func TestUsageSaysWhatIsHeldAgainstWhatItMay(t *testing.T) {
	f := newFakeDB(t)
	f.route(rule{has: "count(DISTINCT login)", body: someRows(
		map[string]any{"held": "1048576", "scans": "4", "accounts": "2"})})
	s := f.store(madeUp)
	s.ceiling = 4 << 20

	got, err := s.Usage(context.Background())
	if err != nil {
		t.Fatalf("Usage: %v", err)
	}
	if got.Bytes != 1<<20 || got.Scans != 4 || got.Accounts != 2 || got.Ceiling != 4<<20 {
		t.Errorf("usage = %+v", got)
	}
	if Megabytes(got.Bytes) != "1.0 MB" {
		t.Errorf("Megabytes(%d) = %q", got.Bytes, Megabytes(got.Bytes))
	}
}

/* ------------------------------------------------------ nothing leaks --- */

// TestNothingAboutTheCeilingCarriesTheCredential. Every one of these errors
// can reach a visitor or a log, and the transport writes the address it was
// asking into its own error text.
func TestNothingAboutTheCeilingCarriesTheCredential(t *testing.T) {
	const secret = "postgresql://db-user:hunter2@db-host.example.neon.tech/the-db"
	f := newFakeDB(t)
	f.answer = func(map[string]any) (int, string) {
		return http.StatusBadGateway,
			`{"message":"could not reach db-host.example.neon.tech using ` + secret + `","code":"08006"}`
	}
	s := f.store(secret)
	s.ceiling = 1 << 20
	ctx := context.Background()

	_, saveErr := s.Save(ctx, aScan("octocat"))
	_, usageErr := s.Usage(ctx)
	_, listErr := s.Candidates(ctx)
	_, headErr := s.Head(ctx, "octocat", 0)
	markErr := s.MarkRead(ctx, ScanInfo{Login: "octocat"})

	for _, err := range []error{saveErr, usageErr, listErr, headErr, markErr} {
		if err == nil {
			t.Fatal("a failure went unreported")
		}
		for _, part := range []string{secret, "hunter2", "db-user", "db-host", "neon.tech"} {
			if strings.Contains(err.Error(), part) || strings.Contains(Safe(err), part) {
				t.Errorf("an error carries %q: %s", part, err)
			}
		}
	}
	// And the refusal a full store gives, which is built here and not by the
	// database, says only numbers.
	full := &FullError{Held: 2, Ceiling: 1, Asked: 1}
	if strings.Contains(full.Error(), "example") || strings.Contains(full.Error(), "://") {
		t.Errorf("the full store refusal says something about a host: %s", full.Error())
	}
}
