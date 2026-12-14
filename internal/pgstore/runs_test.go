package pgstore

import (
	"context"
	"encoding/hex"
	"errors"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/sondt99/gosint/internal/model"
)

// aRun is an id in the shape this package issues, written out so a test does
// not depend on what the generator happened to produce.
const aRun = "gosintrun-AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"

// aRunRow is one row of the runs table as the database sends it: every value
// as text. report is the gzipped report as hex, empty for a run nothing has
// been collected for yet.
func aRunRow(login string, step int, report string) map[string]any {
	return map[string]any{
		"id": aRun, "login": login, "step": strconv.Itoa(step), "anonymous": "f",
		"started_at": "2026-12-13 10:00:00+00", "updated_at": "2026-12-13 10:01:00+00",
		"expires_at": "2026-12-13 10:31:00+00", "report": report,
	}
}

// startedRun is the answer to the batch StartRun sends: the tidy, the write,
// and the read back of the row that was written.
func startedRun(rows string) string {
	return `{"results":[{"rows":[],"rowCount":0},{"rows":[],"rowCount":1},` + rows + `]}`
}

func TestARunIDSaysNothingAboutTheAccountItIsFor(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 200; i++ {
		id, err := NewRunID()
		if err != nil {
			t.Fatalf("NewRunID: %v", err)
		}
		if !ValidRunID(id) {
			t.Fatalf("a freshly minted id is not one this store accepts: %q", id)
		}
		if seen[id] {
			t.Fatalf("the same id was minted twice: %q", id)
		}
		seen[id] = true
		for _, login := range []string{"octocat", "acme-corp"} {
			if strings.Contains(strings.ToLower(id), login) {
				t.Errorf("the id carries the login: %q", id)
			}
		}
	}
	for _, bad := range []string{
		"", "new", "gosintrun-", aRun[:len(aRun)-1], aRun + "A", strings.ToLower(aRun),
		// A claim string is not a run id, and neither recognises the other:
		// the two live in different tables and mean different things.
		"gosint-AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA",
	} {
		if ValidRunID(bad) {
			t.Errorf("ValidRunID(%q) = true", bad)
		}
	}
}

// TestStartingARunIsOneTransaction: the tidy, the write and the read back go
// together, so two instances starting a run at the same moment cannot each
// believe theirs is the one that was written.
func TestStartingARunIsOneTransaction(t *testing.T) {
	f := newFakeDB(t)
	f.route(rule{has: "DELETE FROM runs", body: startedRun(someRows(aRunRow("octocat", 0, "")))})
	s := f.store(madeUp)

	run, err := s.StartRun(context.Background(), aRun, "octocat", true)
	if err != nil {
		t.Fatalf("StartRun: %v", err)
	}
	if run.ID != aRun || run.Login != "octocat" || run.Step != 0 {
		t.Errorf("StartRun returned %+v", run)
	}
	asked := f.sent("DELETE FROM runs")
	if len(asked) != 1 {
		t.Fatalf("%d request(s) made, want 1", len(asked))
	}
	if !isBatch(asked[0]) {
		t.Error("starting a run was not a transaction")
	}
	stmts := statements(asked[0])
	if len(stmts) != 3 {
		t.Fatalf("%d statement(s) in the batch, want 3", len(stmts))
	}
	// The bound on live runs is in the write itself and not asked first:
	// asking first and writing second is a race two instances can both win.
	if !strings.Contains(stmts[1], "count(*) FROM runs") {
		t.Errorf("the write does not bound how many runs may be live: %s", stmts[1])
	}
}

// TestARunIsRefusedWhenTooManyAreLive, and ErrBusy says so, because a full
// queue is not a broken deployment.
func TestARunIsRefusedWhenTooManyAreLive(t *testing.T) {
	f := newFakeDB(t)
	// The write landed on nothing, so the read back finds no row.
	f.route(rule{has: "DELETE FROM runs", body: startedRun(someRows())})
	s := f.store(madeUp)
	if _, err := s.StartRun(context.Background(), aRun, "octocat", false); !errors.Is(err, ErrBusy) {
		t.Fatalf("StartRun error = %v, want ErrBusy", err)
	}
}

func TestStartRunRefusesWhatIsNotALoginOrAnID(t *testing.T) {
	f := newFakeDB(t)
	f.route()
	s := f.store(madeUp)
	if _, err := s.StartRun(context.Background(), aRun, "not--valid", false); !errors.Is(err, ErrNoRow) {
		t.Errorf("a name that cannot be a login gave %v", err)
	}
	if _, err := s.StartRun(context.Background(), "whatever", "octocat", false); err == nil {
		t.Error("an id this store did not issue was accepted")
	}
	if len(f.seen) != 0 {
		t.Errorf("%d request(s) were made for input that is refused before any", len(f.seen))
	}
}

// TestLoadingARunAsksForOneAccountsRun. An id for a scan of one account must
// not read a scan of another: the report that comes out at the end is stored
// under the name the run was started for.
func TestLoadingARunAsksForOneAccountsRun(t *testing.T) {
	f := newFakeDB(t)
	report := aScan("octocat")
	_, packed, err := deflate(report)
	if err != nil {
		t.Fatal(err)
	}
	f.route(rule{has: "FROM runs WHERE id", body: someRows(aRunRow("octocat", 3, hex.EncodeToString(packed)))})
	s := f.store(madeUp)

	run, got, err := s.LoadRun(context.Background(), aRun, "octocat")
	if err != nil {
		t.Fatalf("LoadRun: %v", err)
	}
	if run.Step != 3 {
		t.Errorf("step = %d, want 3", run.Step)
	}
	if got == nil || got.Target != "octocat" {
		t.Fatalf("LoadRun returned %+v", got)
	}
	q := statements(f.sent("FROM runs WHERE id")[0])[0]
	for _, want := range []string{"login = $2", "expires_at > now()"} {
		if !strings.Contains(q, want) {
			t.Errorf("the lookup does not hold %q: %s", want, q)
		}
	}
}

// TestARunWithNothingInItIsNotAnEmptyReport: before the first collector
// returns there is nothing to continue from, and that is not the same thing
// as a report with nothing in it.
func TestARunWithNothingInItIsNotAnEmptyReport(t *testing.T) {
	f := newFakeDB(t)
	f.route(rule{has: "FROM runs WHERE id", body: someRows(aRunRow("octocat", 0, ""))})
	s := f.store(madeUp)
	run, report, err := s.LoadRun(context.Background(), aRun, "octocat")
	if err != nil {
		t.Fatalf("LoadRun: %v", err)
	}
	if report != nil {
		t.Errorf("a run nothing has been collected for returned a report: %+v", report)
	}
	if run.Step != 0 {
		t.Errorf("step = %d, want 0", run.Step)
	}
}

func TestLoadingARunThatIsNotThereIsErrNoRow(t *testing.T) {
	f := newFakeDB(t)
	f.route(rule{has: "FROM runs WHERE id", body: someRows()})
	s := f.store(madeUp)
	if _, _, err := s.LoadRun(context.Background(), aRun, "octocat"); !errors.Is(err, ErrNoRow) {
		t.Fatalf("LoadRun error = %v, want ErrNoRow", err)
	}
}

// TestARunOnlyMovesForward is what stops a caller replaying an old step to
// put a stale report back, and what makes two instances stepping the same run
// at once take only one of the two.
func TestARunOnlyMovesForward(t *testing.T) {
	f := newFakeDB(t)
	f.route(rule{has: "UPDATE runs", body: someRows(aRunRow("octocat", 4, ""))})
	s := f.store(madeUp)
	report := aScan("octocat")

	if _, err := s.AdvanceRun(context.Background(), aRun, 3, 4, report); err != nil {
		t.Fatalf("AdvanceRun: %v", err)
	}
	q := statements(f.sent("UPDATE runs")[0])[0]
	for _, want := range []string{"step = $2", "expires_at > now()", "started_at > now()"} {
		if !strings.Contains(q, want) {
			t.Errorf("the write does not hold %q: %s", want, q)
		}
	}

	for _, c := range []struct{ from, to int }{{3, 3}, {4, 3}, {-1, 2}} {
		if _, err := s.AdvanceRun(context.Background(), aRun, c.from, c.to, report); err == nil {
			t.Errorf("AdvanceRun(%d -> %d) was accepted", c.from, c.to)
		}
	}
	if _, err := s.AdvanceRun(context.Background(), aRun, 0, 1, nil); err == nil {
		t.Error("a run was advanced with no report")
	}
}

// TestAdvancingARunSomebodyElseMovedIsErrNoRow: the step moved under this
// request, so this one's report is not the one to keep.
func TestAdvancingARunSomebodyElseMovedIsErrNoRow(t *testing.T) {
	f := newFakeDB(t)
	f.route(rule{has: "UPDATE runs", body: someRows()})
	s := f.store(madeUp)
	if _, err := s.AdvanceRun(context.Background(), aRun, 3, 4, aScan("octocat")); !errors.Is(err, ErrNoRow) {
		t.Fatalf("AdvanceRun error = %v, want ErrNoRow", err)
	}
}

// TestDroppingARunThatIsAlreadyGoneIsNotAFailure: the only thing it undoes is
// storage, and storage that is already free needs no undoing.
func TestDroppingARunThatIsAlreadyGoneIsNotAFailure(t *testing.T) {
	f := newFakeDB(t)
	f.route(rule{has: "DELETE FROM runs WHERE id", body: touched(0)})
	s := f.store(madeUp)
	if err := s.DropRun(context.Background(), aRun); err != nil {
		t.Fatalf("DropRun: %v", err)
	}
	// An id this store never issued names no row, so no request is made.
	if err := s.DropRun(context.Background(), "not-an-id"); err != nil {
		t.Fatalf("DropRun on a bad id: %v", err)
	}
	if n := len(f.sent("DELETE FROM runs WHERE id")); n != 1 {
		t.Errorf("%d request(s) made, want 1", n)
	}
}

// TestARunNeverLetsTheConnectionStringOut. The transport writes the address
// it was asking into its own error text, and these errors reach a visitor.
func TestARunNeverLetsTheConnectionStringOut(t *testing.T) {
	const real = "postgresql://db_owner:hunter2@ep-made-up-pooler.example.neon.tech/db"
	f := newFakeDB(t)
	f.answer = func(map[string]any) (int, string) {
		return 500, `{"message":"it went wrong","code":"XX000"}`
	}
	s := f.store(real)
	report := aScan("octocat")

	_, errStart := s.StartRun(context.Background(), aRun, "octocat", false)
	_, _, errLoad := s.LoadRun(context.Background(), aRun, "octocat")
	_, errAdvance := s.AdvanceRun(context.Background(), aRun, 0, 1, report)
	errDrop := s.DropRun(context.Background(), aRun)

	for name, err := range map[string]error{
		"StartRun": errStart, "LoadRun": errLoad, "AdvanceRun": errAdvance, "DropRun": errDrop,
	} {
		if err == nil {
			t.Fatalf("%s did not fail where the database answered 500", name)
		}
		said := Safe(err)
		for _, secret := range []string{"hunter2", "ep-made-up-pooler", "db_owner"} {
			if strings.Contains(said, secret) {
				t.Errorf("%s let %q out: %s", name, secret, said)
			}
		}
	}
}

// TestARunsReportIsStoredTheWayAScanIs: one encoder, one compressor and one
// pair of caps, so a run and a finished scan cannot come to disagree about
// how large a report may be.
func TestARunsReportIsStoredTheWayAScanIs(t *testing.T) {
	report := aScan("octocat")
	plain, packed, err := deflate(report)
	if err != nil {
		t.Fatalf("deflate: %v", err)
	}
	if len(plain) == 0 || len(packed) == 0 {
		t.Fatal("deflate returned nothing")
	}
	back, err := inflate(packed)
	if err != nil {
		t.Fatalf("inflate: %v", err)
	}
	if back.Target != report.Target {
		t.Errorf("the report came back for %q", back.Target)
	}
	huge := &model.Report{Target: "octocat", Tool: strings.Repeat("x", maxReportPlain+1)}
	if _, _, err := deflate(huge); !errors.Is(err, ErrTooLarge) {
		t.Errorf("a report past the cap gave %v, want ErrTooLarge", err)
	}
}

/* ---------------------------------------------- why a run stopped where it did -- */

// TestAReasonIsWrittenOnceAndOnlyWhileItIsTrue.
//
// The column answers one question: why is this run still at the step it is
// at. So the first reason wins, and the statement says so itself rather than
// leaving it to the caller to ask first, because two instances can refuse the
// same run in the same instant.
func TestAReasonIsWrittenOnceAndOnlyWhileItIsTrue(t *testing.T) {
	f := newFakeDB(t)
	f.route(rule{has: "SET stopped", body: touched(1)})
	s := f.store(madeUp)

	if err := s.StopRun(context.Background(), aRun, "the allowance is used up"); err != nil {
		t.Fatalf("StopRun: %v", err)
	}
	sent := f.sent("SET stopped")
	if len(sent) != 1 {
		t.Fatalf("%d request(s) made, want 1", len(sent))
	}
	q := statements(sent[0])[0]
	for _, want := range []string{"stopped IS NULL", "expires_at > now()", "WHERE id = $1"} {
		if !strings.Contains(q, want) {
			t.Errorf("the write does not hold %q: %s", want, q)
		}
	}
	if got := paramsOf(sent[0], 0); len(got) != 2 || got[1] != "the allowance is used up" {
		t.Errorf("the reason was not sent as a parameter: %v", got)
	}

	// Nothing to say, and nothing that could name a row: neither is a
	// failure, and neither makes a request.
	if err := s.StopRun(context.Background(), aRun, "   "); err != nil {
		t.Errorf("an empty reason: %v", err)
	}
	if err := s.StopRun(context.Background(), "not-an-id", "something"); !errors.Is(err, ErrNoRow) {
		t.Errorf("StopRun on a bad id = %v, want ErrNoRow", err)
	}
	if n := len(f.sent("SET stopped")); n != 1 {
		t.Errorf("%d request(s) made in all, want 1", n)
	}
}

// TestALongReasonIsCutWhereACharacterEnds. The text can be GitHub's own, and
// half a character stored is a column that will not render.
func TestALongReasonIsCutWhereACharacterEnds(t *testing.T) {
	f := newFakeDB(t)
	f.route(rule{has: "SET stopped", body: touched(1)})
	s := f.store(madeUp)

	// Three bytes a character, so the bound falls inside one.
	long := strings.Repeat("好", 300)
	if err := s.StopRun(context.Background(), aRun, long); err != nil {
		t.Fatalf("StopRun: %v", err)
	}
	got, _ := paramsOf(f.sent("SET stopped")[0], 0)[1].(string)
	if len(got) > maxStopReason+3 {
		t.Errorf("the reason went in at %d bytes, want at most %d", len(got), maxStopReason+3)
	}
	if !utf8.ValidString(got) {
		t.Errorf("the reason was cut through a character: %q", got)
	}
	if !strings.HasSuffix(got, "...") {
		t.Errorf("a reason that was cut does not say so: %q", got[len(got)-10:])
	}
}

// TestAnAdvanceClearsTheReason: a step that returned is not a step this
// server refused, and the reason must not outlive the step it was about.
func TestAnAdvanceClearsTheReason(t *testing.T) {
	f := newFakeDB(t)
	f.route(rule{has: "UPDATE runs", body: someRows(aRunRow("octocat", 4, ""))})
	s := f.store(madeUp)
	if _, err := s.AdvanceRun(context.Background(), aRun, 3, 4, aScan("octocat")); err != nil {
		t.Fatalf("AdvanceRun: %v", err)
	}
	if q := statements(f.sent("UPDATE runs")[0])[0]; !strings.Contains(q, "stopped = NULL") {
		t.Errorf("an advance leaves the reason behind: %s", q)
	}
}

// TestARunCarriesWhatStoppedItBack, so finishing one can say it.
func TestARunCarriesWhatStoppedItBack(t *testing.T) {
	f := newFakeDB(t)
	row := aRunRow("octocat", 1, "")
	row["stopped"] = "GitHub's anonymous allowance for this server is used up."
	f.route(rule{has: "FROM runs WHERE id", body: someRows(row)})
	s := f.store(madeUp)
	run, _, err := s.LoadRun(context.Background(), aRun, "octocat")
	if err != nil {
		t.Fatalf("LoadRun: %v", err)
	}
	if run.Stopped != row["stopped"] {
		t.Errorf("the run came back holding %q", run.Stopped)
	}
	// A run nobody refused reads as empty and not as the word null.
	plain := aRunRow("octocat", 1, "")
	plain["stopped"] = nil
	f2 := newFakeDB(t)
	f2.route(rule{has: "FROM runs WHERE id", body: someRows(plain)})
	quiet, _, err := f2.store(madeUp).LoadRun(context.Background(), aRun, "octocat")
	if err != nil {
		t.Fatalf("LoadRun: %v", err)
	}
	if quiet.Stopped != "" {
		t.Errorf("a run nobody refused holds %q", quiet.Stopped)
	}
}
