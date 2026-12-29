package hosted

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/sondt99/gosint/internal/model"
	"github.com/sondt99/gosint/internal/pgstore"
	"github.com/sondt99/gosint/internal/scan"
)

// These tests are about one property and the refusals that protect it: a scan
// run from the page is stored only when its report never left the server.
//
// What is not exercised here is a step actually running a collector, because
// that is a GitHub request and this package's Step builds its own client. So
// what is tested is everything on either side of that: which report a step
// would build on, every way a run can be refused, and the whole of the
// request that ends a run, which makes no GitHub request at all.

/* --------------------------------------------------------- the fake run -- */

// fakeRuns stands in for the run table. It is deliberately separate from
// fakeDB's stored scans: a test that confuses the two would not notice a run
// being stored as a scan.
type fakeRuns struct {
	run    pgstore.Run
	report *model.Report

	startErr   error
	loadErr    error
	advanceErr error
	stopErr    error

	started  []string
	dropped  []string
	advances []int
	stops    []string
}

func (f *fakeRuns) StartRun(_ context.Context, id, login string, anonymous bool) (pgstore.Run, error) {
	if f.startErr != nil {
		return pgstore.Run{}, f.startErr
	}
	f.started = append(f.started, id)
	f.run = pgstore.Run{ID: id, Login: login, Anonymous: anonymous, Step: 0}
	return f.run, nil
}

func (f *fakeRuns) LoadRun(_ context.Context, id, login string) (pgstore.Run, *model.Report, error) {
	if f.loadErr != nil {
		return pgstore.Run{}, nil, f.loadErr
	}
	if f.run.ID != id || !strings.EqualFold(f.run.Login, login) {
		return pgstore.Run{}, nil, pgstore.ErrNoRow
	}
	return f.run, f.report, nil
}

func (f *fakeRuns) AdvanceRun(_ context.Context, id string, from, to int, r *model.Report) (pgstore.Run, error) {
	if f.advanceErr != nil {
		return pgstore.Run{}, f.advanceErr
	}
	if f.run.ID != id || f.run.Step != from {
		return pgstore.Run{}, pgstore.ErrNoRow
	}
	f.advances = append(f.advances, to)
	f.run.Step = to
	f.report = r
	// The real store clears the column in the same statement: a reason
	// recorded at a step the run has now gone past is not about this run any
	// more. A fake that kept it would let a test pass that the database would
	// fail.
	f.run.Stopped = ""
	return f.run, nil
}

func (f *fakeRuns) StopRun(_ context.Context, id, reason string) error {
	if f.stopErr != nil {
		return f.stopErr
	}
	// First reason at a step wins, as the real statement's "stopped IS NULL"
	// does.
	if f.run.ID != id || f.run.Stopped != "" {
		return nil
	}
	f.stops = append(f.stops, reason)
	f.run.Stopped = reason
	return nil
}

func (f *fakeRuns) DropRun(_ context.Context, id string) error {
	f.dropped = append(f.dropped, id)
	if f.run.ID == id {
		f.run, f.report = pgstore.Run{}, nil
	}
	return nil
}

// useRuns points the run handling at a store that exists only in this test.
func useRuns(t *testing.T, s runStore, err error) {
	t.Helper()
	old := runs
	t.Cleanup(func() { runs = old })
	runs = func(context.Context) (runStore, error) { return s, err }
}

// aRunID is an id of the shape the store issues, so the tests exercise the
// handlers and not the id check in front of them.
const aRunID = "gosintrun-AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"

func postTo(t *testing.T, url string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatal(err)
		}
	}
	rec := httptest.NewRecorder()
	Step(rec, httptest.NewRequest(http.MethodPost, url, &buf))
	return rec
}

/* ------------------------------------------------- what a run refuses --- */

func TestARunThatIsNotOneIsRefusedBeforeAnythingIsRead(t *testing.T) {
	quiet(t)
	f := &fakeRuns{}
	useRuns(t, f, nil)
	rec := postTo(t, "/api/step?target=octocat&collector=profile&run=not-a-run", nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 (body: %s)", rec.Code, rec.Body.String())
	}
	if len(f.started) != 0 {
		t.Errorf("a run was started for an id that is not one: %v", f.started)
	}
}

// TestADeadRunIsGoneAndNotQuietlyRestarted is the heart of it.
//
// The request carries a report, exactly as the old path did. If the run is
// gone and the handler fell back to that report, a caller could step a scan
// once, let its run expire, and then hand the server anything it liked under
// the same account's name. So a run that does not resolve is a refusal and
// never a reason to read what was posted.
func TestADeadRunIsGoneAndNotQuietlyRestarted(t *testing.T) {
	quiet(t)
	f := &fakeRuns{} // holds no run at all
	useRuns(t, f, nil)
	made := finished("octocat")
	rec := postTo(t, "/api/step?target=octocat&collector=repos&run="+aRunID, map[string]any{"report": made})
	if rec.Code != http.StatusGone {
		t.Fatalf("status = %d, want 410 (body: %s)", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "A Name") {
		t.Error("the refusal quotes the report that was posted with it")
	}
}

// TestARunBelongsToOneAccount: an id handed out for a scan of one account is
// not a way to scan another under it. The report that comes out at the end is
// stored under the name the run was started for.
func TestARunBelongsToOneAccount(t *testing.T) {
	quiet(t)
	f := &fakeRuns{run: pgstore.Run{ID: aRunID, Login: "octocat", Step: 1}, report: finished("octocat")}
	useRuns(t, f, nil)
	rec := postTo(t, "/api/step?target=acme-corp&collector=repos&run="+aRunID, nil)
	if rec.Code != http.StatusGone {
		t.Fatalf("status = %d, want 410 (body: %s)", rec.Code, rec.Body.String())
	}
}

func TestAStepAlreadyMadeIsNotMadeTwice(t *testing.T) {
	quiet(t)
	f := &fakeRuns{run: pgstore.Run{ID: aRunID, Login: "octocat", Step: 5}, report: finished("octocat")}
	useRuns(t, f, nil)
	// Collector 1 when the run is already past collector 5.
	rec := postTo(t, "/api/step?target=octocat&collector="+scan.Names()[1]+"&run="+aRunID, nil)
	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409 (body: %s)", rec.Code, rec.Body.String())
	}
}

func TestANewRunStartsAtTheFirstCollector(t *testing.T) {
	quiet(t)
	t.Setenv("GOSINT_PUBLISH", "octocat")
	f := &fakeRuns{}
	useRuns(t, f, nil)
	rec := postTo(t, "/api/step?target=octocat&collector=repos&run=new", nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 (body: %s)", rec.Code, rec.Body.String())
	}
	if len(f.started) != 0 {
		t.Errorf("a run was started from the middle of a scan: %v", f.started)
	}
}

// TestNoRunIsStartedForAnAccountNothingWouldBeKeptFor: run state only buys
// the ability to store the result. For an account this deployment would throw
// the report away for, it buys nothing and costs a row, so none is started
// and the page carries the report as it always did.
func TestNoRunIsStartedForAnAccountNothingWouldBeKeptFor(t *testing.T) {
	quiet(t) // nothing is published, so nothing is kept
	f := &fakeRuns{}
	useRuns(t, f, nil)
	rs, ok := openRun(httptest.NewRecorder(),
		httptest.NewRequest(http.MethodPost, "/api/step?target=octocat&collector=profile&run=new", nil),
		"octocat", 0, true)
	if !ok {
		t.Fatal("the request was refused, where it should simply run without a run")
	}
	if rs != nil {
		t.Errorf("a run was started for an account nothing is kept for: %+v", rs)
	}
	if len(f.started) != 0 {
		t.Errorf("StartRun was called: %v", f.started)
	}
}

// TestADeploymentWithNoDatabaseKeepsNoRunState: the old path is not
// deprecated. A deployment that stores nothing answers with no run, and the
// page carries the report.
func TestADeploymentWithNoDatabaseKeepsNoRunState(t *testing.T) {
	quiet(t)
	t.Setenv("GOSINT_PUBLISH_ALL", "1")
	useRuns(t, nil, pgstore.ErrNotConfigured)
	rs, ok := openRun(httptest.NewRecorder(),
		httptest.NewRequest(http.MethodPost, "/api/step?target=octocat&collector=profile&run=new", nil),
		"octocat", 0, true)
	if !ok {
		t.Fatal("a deployment with no database refused the request, where it should keep no state and carry on")
	}
	if rs != nil {
		t.Errorf("a run was opened against a deployment with no database: %+v", rs)
	}
}

// TestTooManyRunsIsNotARefusal: the scan runs, it is simply not one this
// deployment can keep. Refusing would turn a full queue into a broken page.
func TestTooManyRunsIsNotARefusal(t *testing.T) {
	quiet(t)
	t.Setenv("GOSINT_PUBLISH_ALL", "1")
	useRuns(t, &fakeRuns{startErr: pgstore.ErrBusy}, nil)
	rec := httptest.NewRecorder()
	rs, ok := openRun(rec,
		httptest.NewRequest(http.MethodPost, "/api/step?target=octocat&collector=profile&run=new", nil),
		"octocat", 0, true)
	if !ok || rs != nil {
		t.Fatalf("a busy deployment refused the scan: ok = %v, run = %+v (body: %s)", ok, rs, rec.Body.String())
	}
}

/* ------------------------------------------------------- what seed reads -- */

// TestSeedReadsTheServersOwnReport, and nothing the caller sent.
func TestSeedReadsTheServersOwnReport(t *testing.T) {
	quiet(t)
	held := finished("octocat")
	held.Profile.Name = "what the server collected"
	f := &fakeRuns{run: pgstore.Run{ID: aRunID, Login: "octocat", Step: 1}, report: held}
	rs := &runState{store: f, id: aRunID}
	got, ok := rs.seed(httptest.NewRecorder(),
		httptest.NewRequest(http.MethodPost, "/api/step?target=octocat&collector=repos&run="+aRunID, nil),
		"octocat", 1)
	if !ok || got == nil {
		t.Fatalf("seed refused a live run: ok = %v, report = %v", ok, got)
	}
	if got.Profile.Name != "what the server collected" {
		t.Errorf("seed returned %q, want the server's own report", got.Profile.Name)
	}
}

// TestSeedWritesItsOwnGapForACollectorThePageMovedPast.
//
// A step that fails does not end a hosted scan: the page writes a gap and
// asks for the next collector. That gap is the page's own and never reaches
// the server, so a stored report would be short of a section with nothing
// said about it. This is what stops that.
func TestSeedWritesItsOwnGapForACollectorThePageMovedPast(t *testing.T) {
	quiet(t)
	names := scan.Names()
	held := finished("octocat")
	f := &fakeRuns{run: pgstore.Run{ID: aRunID, Login: "octocat", Step: 1}, report: held}
	rs := &runState{store: f, id: aRunID}
	// The page is asking for collector 3, so collectors 1 and 2 never ran.
	got, ok := rs.seed(httptest.NewRecorder(),
		httptest.NewRequest(http.MethodPost, "/api/step?target=octocat&run="+aRunID, nil),
		"octocat", 3)
	if !ok || got == nil {
		t.Fatalf("seed refused: ok = %v", ok)
	}
	for _, want := range []string{names[1], names[2]} {
		found := false
		for _, w := range got.Warnings {
			if w.Collector == want && w.Kind == model.KindGap && w.Message == skippedGap {
				found = true
			}
		}
		if !found {
			t.Errorf("no gap recorded for %q, which never ran", want)
		}
	}
	for _, w := range got.Warnings {
		if w.Collector == names[0] {
			t.Errorf("a gap was recorded for %q, which did run", names[0])
		}
	}
}

/* --------------------------------------------------- the end of a run --- */

// useBoth points the run handling and the stored scans at the same test, which
// is what finishing a run needs: it reads the run and writes a scan.
func useBoth(t *testing.T, r *fakeRuns, db *fakeDB) {
	t.Helper()
	useRuns(t, r, nil)
	useStore(t, db, nil)
}

// TestAFinishedRunIsStoredWithoutTheOwnerTradingAnythingAway is the whole
// point of the file this tests.
//
// GOSINT_HOSTED_WRITE is off, which is its default and the only safe default
// while a report comes back from a browser. The scan is stored anyway, because
// this report never did.
func TestAFinishedRunIsStoredWithoutTheOwnerTradingAnythingAway(t *testing.T) {
	quiet(t)
	t.Setenv("GOSINT_PUBLISH", "octocat")
	held := finished("octocat")
	held.Plan = &model.Plan{Collectors: scan.Names()}
	r := &fakeRuns{run: pgstore.Run{ID: aRunID, Login: "octocat", Step: len(scan.Names())}, report: held}
	db := newFakeDB()
	useBoth(t, r, db)

	rec := postTo(t, "/api/step?target=octocat&run="+aRunID+"&finish=1", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body: %s)", rec.Code, rec.Body.String())
	}
	if len(db.saved) != 1 {
		t.Fatalf("%d scan(s) stored, want 1", len(db.saved))
	}
	if !db.published["octocat"] {
		t.Error("the account was stored but its page was not published")
	}
	var out FinishedRun
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if !out.Stored || !out.Published || out.ScanID == 0 {
		t.Errorf("the answer does not say the scan was kept: %+v", out)
	}
	if out.Report.Target != "octocat" {
		t.Errorf("the answer carries a report for %q", out.Report.Target)
	}
	// The run goes, so the report is not left sitting in the database twice.
	if len(r.dropped) != 1 || r.dropped[0] != aRunID {
		t.Errorf("the run was not removed: %v", r.dropped)
	}
}

// TestAScanThatStoppedShortIsStoredToo, with the server's own gaps where the
// parts that never ran would have been. This is the reason finishing is a
// request of its own and not something the last step does: a scan cut short
// by the visitor limit never reaches its last step.
func TestAScanThatStoppedShortIsStoredToo(t *testing.T) {
	quiet(t)
	t.Setenv("GOSINT_PUBLISH", "octocat")
	names := scan.Names()
	r := &fakeRuns{run: pgstore.Run{ID: aRunID, Login: "octocat", Step: 2}, report: finished("octocat")}
	db := newFakeDB()
	useBoth(t, r, db)

	rec := postTo(t, "/api/step?target=octocat&run="+aRunID+"&finish=1", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body: %s)", rec.Code, rec.Body.String())
	}
	if len(db.saved) != 1 {
		t.Fatalf("%d scan(s) stored, want 1", len(db.saved))
	}
	stored := db.saved[0]
	gaps := 0
	for _, w := range stored.Warnings {
		if w.Kind == model.KindGap && w.Message == skippedGap {
			gaps++
		}
	}
	if want := len(names) - 2; gaps != want {
		t.Errorf("%d gap(s) recorded for the parts that never ran, want %d", gaps, want)
	}
	if len(notesOf(stored, "hosted")) == 0 {
		t.Error("the stored report does not say it is a bounded hosted scan")
	}
}

func TestFinishingARunThatIsGoneSaysSo(t *testing.T) {
	quiet(t)
	t.Setenv("GOSINT_PUBLISH_ALL", "1")
	db := newFakeDB()
	useBoth(t, &fakeRuns{}, db)
	rec := postTo(t, "/api/step?target=octocat&run="+aRunID+"&finish=1", nil)
	if rec.Code != http.StatusGone {
		t.Fatalf("status = %d, want 410 (body: %s)", rec.Code, rec.Body.String())
	}
	if len(db.saved) != 0 {
		t.Errorf("%d scan(s) stored for a run that does not exist", len(db.saved))
	}
}

// TestARunThatReadNothingIsNotStored: an empty report under an account's name
// reads as an account with nothing to find, which is a different claim from
// "this scan read nothing".
func TestARunThatReadNothingIsNotStored(t *testing.T) {
	quiet(t)
	t.Setenv("GOSINT_PUBLISH_ALL", "1")
	r := &fakeRuns{run: pgstore.Run{ID: aRunID, Login: "octocat", Step: 0}} // no report
	db := newFakeDB()
	useBoth(t, r, db)
	rec := postTo(t, "/api/step?target=octocat&run="+aRunID+"&finish=1", nil)
	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409 (body: %s)", rec.Code, rec.Body.String())
	}
	if len(db.saved) != 0 {
		t.Errorf("%d scan(s) stored for a run that read nothing", len(db.saved))
	}
	if len(r.dropped) != 1 {
		t.Errorf("the empty run was not removed: %v", r.dropped)
	}
}

// TestFinishingStillObeysWhoMayBeStored: owning the report is what lets it be
// stored at all, not who it is about. An account the deployment was never
// told to keep is still not kept.
func TestFinishingStillObeysWhoMayBeStored(t *testing.T) {
	quiet(t) // nobody is published and nothing is stored
	r := &fakeRuns{run: pgstore.Run{ID: aRunID, Login: "octocat", Step: 3}, report: finished("octocat")}
	db := newFakeDB()
	useBoth(t, r, db)
	rec := postTo(t, "/api/step?target=octocat&run="+aRunID+"&finish=1", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body: %s)", rec.Code, rec.Body.String())
	}
	if len(db.saved) != 0 {
		t.Errorf("%d scan(s) stored for an account nobody named", len(db.saved))
	}
	var out FinishedRun
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Stored || out.Published {
		t.Errorf("the answer claims the scan was kept: %+v", out)
	}
}

/* ------------------------------------------- writing a step's state back -- */

func TestAStepThatCannotWriteItsStateGivesTheRunUpRatherThanTheScan(t *testing.T) {
	quiet(t)
	f := &fakeRuns{advanceErr: pgstore.ErrNoRow}
	rs := &runState{store: f, id: aRunID}
	report := finished("octocat")
	keepRun(context.Background(), rs, report, 0)
	if rs.id != "" {
		t.Error("the run was kept after its state could not be written")
	}
	notes := notesOf(report, "hosted")
	if len(notes) == 0 || !strings.Contains(notes[0], "will not be kept") {
		t.Errorf("the report does not say it will not be kept: %v", notes)
	}
	if strings.Contains(strings.Join(notes, " "), secretHost) {
		t.Error("a database address reached the report")
	}
}

func TestKeepRunWritesTheStepItJustFinished(t *testing.T) {
	quiet(t)
	f := &fakeRuns{run: pgstore.Run{ID: aRunID, Login: "octocat", Step: 2}}
	rs := &runState{store: f, id: aRunID, step: 2}
	keepRun(context.Background(), rs, finished("octocat"), 2)
	if len(f.advances) != 1 || f.advances[0] != 3 {
		t.Fatalf("advanced to %v, want [3]", f.advances)
	}
	if rs.id != aRunID {
		t.Error("the run was given up on after a write that worked")
	}
}

/* ------------------------------------------------- what reaches a visitor -- */

// TestADatabaseAddressNeverReachesAVisitorThroughARun. Every message built
// from a store error goes through pgstore.Safe, because the transport writes
// the address it was asking into its own error text.
func TestADatabaseAddressNeverReachesAVisitorThroughARun(t *testing.T) {
	quiet(t)
	t.Setenv("GOSINT_PUBLISH_ALL", "1")
	for _, c := range []struct {
		name string
		url  string
		err  error
	}{
		{"opening a run", "/api/step?target=octocat&collector=profile&run=new", errAt(secret)},
		{"continuing a run", "/api/step?target=octocat&collector=profile&run=" + aRunID, errAt(secret)},
		{"finishing a run", "/api/step?target=octocat&run=" + aRunID + "&finish=1", errAt(secret)},
	} {
		t.Run(c.name, func(t *testing.T) {
			useRuns(t, nil, c.err)
			rec := postTo(t, c.url, nil)
			if strings.Contains(rec.Body.String(), secretHost) || strings.Contains(rec.Body.String(), "hunter2") {
				t.Fatalf("a connection string reached the visitor: %s", rec.Body.String())
			}
		})
	}
}

// errAt is a failure that quotes a connection string, as the transport's own
// errors do.
type urlError struct{ at string }

func (e urlError) Error() string { return "post " + e.at + ": connection refused" }

func errAt(at string) error { return urlError{at: at} }

/* ------------------------------------------------------- the id itself --- */

func TestARunIDIsUnguessableAndRecognisable(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 200; i++ {
		id, err := pgstore.NewRunID()
		if err != nil {
			t.Fatal(err)
		}
		if !pgstore.ValidRunID(id) {
			t.Fatalf("the store issued %q, which it does not recognise", id)
		}
		if seen[id] {
			t.Fatalf("the same id was issued twice: %q", id)
		}
		seen[id] = true
	}
	for _, bad := range []string{"", "new", aRunID + "A", strings.ToLower(aRunID), "gosint-AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"} {
		if pgstore.ValidRunID(bad) {
			t.Errorf("ValidRunID(%q) = true", bad)
		}
	}
}

func TestARunIsGivenUpOnLongBeforeItCouldHoldStorage(t *testing.T) {
	if pgstore.RunIdle > time.Hour {
		t.Errorf("a run waits %v between steps, which is long enough to be a way to hold storage", pgstore.RunIdle)
	}
	if pgstore.RunLongest < pgstore.RunIdle {
		t.Error("a run can be cut off by its total age before its idle time, which would end scans that are still going")
	}
	if pgstore.MaxLiveRuns <= 0 {
		t.Error("there is no bound on how many runs may be live at once")
	}
}

/* ----------------------------------------------- why a scan stopped short -- */

// These cover one hole, found by reading a kept scan back: a reading of an
// account that got through one collector of twenty seven, with twenty six
// gaps that said a part was missing and nothing anywhere about what stopped
// it. The refusal is answered to the page, and with run state the page's copy
// of the report is thrown away at the end, so the reason was never written
// down by the only party whose report survives.

// stoppedShape is the regular expression allowance.ts reads a stop gap back
// with, written out here character for character. Two parties write this
// sentence, the server and the page, and one reads both. Neither spelling may
// drift without this failing.
var stoppedShape = regexp.MustCompile(`^the scan stopped after (\d+) of (\d+) parts, so the rest is missing\.`)

func TestTheStopSentenceIsTheOneThePageReadsBack(t *testing.T) {
	got := stoppedGap(1, 27, "This server lets each visitor make about 6 scan(s) an hour.")
	m := stoppedShape.FindStringSubmatch(got)
	if m == nil {
		t.Fatalf("the page could not read this back: %q", got)
	}
	if m[1] != "1" || m[2] != "27" {
		t.Errorf("read back as %s of %s parts, want 1 of 27", m[1], m[2])
	}
	if !strings.HasSuffix(got, "This server lets each visitor make about 6 scan(s) an hour.") {
		t.Errorf("the reason was not carried whole: %q", got)
	}
}

// TestAStepThisServerRefusesIsWrittenDownOnTheRun. The visitor limit is the
// refusal that ends a scan outright: every later step meets the same answer.
func TestAStepThisServerRefusesIsWrittenDownOnTheRun(t *testing.T) {
	quiet(t)
	t.Setenv("GOSINT_PUBLISH_ALL", "1")
	t.Setenv("GOSINT_VISITOR_RUNS", "1")
	freshCounter(t, nil)
	// Spent without touching the network, for the address postTo asks from.
	visitors.spend(context.Background(), "192.0.2.1", 1)

	r := &fakeRuns{run: pgstore.Run{ID: aRunID, Login: "octocat", Step: 1}, report: finished("octocat")}
	useRuns(t, r, nil)

	rec := postTo(t, "/api/step?target=octocat&collector="+scan.Names()[1]+"&run="+aRunID, nil)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("status = %d, want 429 (body: %s)", rec.Code, rec.Body.String())
	}
	if len(r.stops) != 1 {
		t.Fatalf("%d reason(s) written down, want 1: %v", len(r.stops), r.stops)
	}
	if !strings.Contains(r.stops[0], "each visitor") {
		t.Errorf("what was written down is not the refusal the visitor was given: %q", r.stops[0])
	}
}

// TestAFinishedRunSaysWhyItStopped, once, and says what is missing beside it.
func TestAFinishedRunSaysWhyItStopped(t *testing.T) {
	quiet(t)
	t.Setenv("GOSINT_PUBLISH", "octocat")
	names := scan.Names()
	const why = "GitHub's anonymous allowance for this server is used up."
	r := &fakeRuns{
		run:    pgstore.Run{ID: aRunID, Login: "octocat", Step: 1, Stopped: why},
		report: finished("octocat"),
	}
	db := newFakeDB()
	useBoth(t, r, db)

	rec := postTo(t, "/api/step?target=octocat&run="+aRunID+"&finish=1", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body: %s)", rec.Code, rec.Body.String())
	}
	if len(db.saved) != 1 {
		t.Fatalf("%d scan(s) stored, want 1", len(db.saved))
	}
	stored := db.saved[0]

	var stops []string
	for _, w := range stored.Warnings {
		if w.Kind == model.KindGap && stoppedShape.MatchString(w.Message) {
			if w.Collector != "hosted" {
				t.Errorf("the stop was filed under %q, which the page will not read", w.Collector)
			}
			stops = append(stops, w.Message)
		}
	}
	if len(stops) != 1 {
		t.Fatalf("%d sentence(s) say why the scan stopped, want exactly 1: %v", len(stops), stops)
	}
	if !strings.Contains(stops[0], why) {
		t.Errorf("the reason was not carried into the report: %q", stops[0])
	}
	if m := stoppedShape.FindStringSubmatch(stops[0]); m[1] != "1" || m[2] != strconv.Itoa(len(names)) {
		t.Errorf("the count reads %s of %s, want 1 of %d", m[1], m[2], len(names))
	}
	// The parts themselves are still listed, each saying it never ran.
	gaps := 0
	for _, w := range stored.Warnings {
		if w.Kind == model.KindGap && w.Message == skippedGap {
			gaps++
		}
	}
	if want := len(names) - 1; gaps != want {
		t.Errorf("%d part(s) listed as never run, want %d", gaps, want)
	}
}

// TestARunNobodyRefusedSaysNothingAboutStopping. A page that went away owes
// the reader no explanation this server does not have: the gaps are the whole
// truth there, and a sentence invented to fill the space would be a claim
// nobody measured.
func TestARunNobodyRefusedSaysNothingAboutStopping(t *testing.T) {
	quiet(t)
	t.Setenv("GOSINT_PUBLISH", "octocat")
	r := &fakeRuns{run: pgstore.Run{ID: aRunID, Login: "octocat", Step: 1}, report: finished("octocat")}
	db := newFakeDB()
	useBoth(t, r, db)

	if rec := postTo(t, "/api/step?target=octocat&run="+aRunID+"&finish=1", nil); rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body: %s)", rec.Code, rec.Body.String())
	}
	if len(db.saved) != 1 {
		t.Fatalf("%d scan(s) stored, want 1", len(db.saved))
	}
	for _, w := range db.saved[0].Warnings {
		if stoppedShape.MatchString(w.Message) {
			t.Errorf("a scan nobody refused claims it was stopped: %q", w.Message)
		}
	}
}

// TestAReasonIsNotKeptPastTheStepItBelongsTo. A step that was refused and
// then returned is not a scan that stopped there, and the column that holds
// the reason is cleared by the advance that proves it.
func TestAReasonIsNotKeptPastTheStepItBelongsTo(t *testing.T) {
	f := &fakeRuns{run: pgstore.Run{ID: aRunID, Login: "octocat", Step: 1}}
	if err := f.StopRun(context.Background(), aRunID, "refused once"); err != nil {
		t.Fatal(err)
	}
	if err := f.StopRun(context.Background(), aRunID, "and again"); err != nil {
		t.Fatal(err)
	}
	if len(f.stops) != 1 || f.run.Stopped != "refused once" {
		t.Errorf("the first reason did not win: %v, run holds %q", f.stops, f.run.Stopped)
	}
	if _, err := f.AdvanceRun(context.Background(), aRunID, 1, 2, finished("octocat")); err != nil {
		t.Fatal(err)
	}
	if f.run.Stopped != "" {
		t.Errorf("a run that moved on still holds %q", f.run.Stopped)
	}
}

// TestAVisitorWithNothingLeftTakesNoRunSlot: the first step of a scan asks
// the database twice, for this account's daily budget and to write the run
// down, and both used to happen before the visitor's hourly limit was
// charged. So an address that had spent its allowance went on taking a live
// run slot per refused request: every one wrote a row, was refused, and left
// the row until it expired. pgstore.MaxLiveRuns bounds those rows across the
// whole deployment, so one visitor with nothing left could hold every slot
// against everyone else while being told no each time.
//
// The allowance is spent here rather than by making a first request that
// succeeds: a request that gets as far as running a collector talks to
// GitHub, which a test must never do.
func TestAVisitorWithNothingLeftTakesNoRunSlot(t *testing.T) {
	quiet(t)
	t.Setenv("GOSINT_PUBLISH", "octocat")
	t.Setenv("GOSINT_VISITOR_RUNS", "1")
	// The counter is package wide and every other test in this binary
	// spends from it, so this one brings its own, and empties it.
	freshCounter(t, nil)
	req := httptest.NewRequest(http.MethodPost, "/api/step?target=octocat&collector="+scan.Names()[0]+"&run=new", nil)
	if spent, _ := visitors.spend(req.Context(), visitor(req), 1); spent != 1 {
		t.Fatalf("the counter started at %d, want an empty one", spent)
	}

	f := &fakeRuns{}
	useRuns(t, f, nil)

	rec := postTo(t, "/api/step?target=octocat&collector="+scan.Names()[0]+"&run=new", nil)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("status = %d, want 429 (body: %s)", rec.Code, rec.Body.String())
	}
	if len(f.started) != 0 {
		t.Errorf("a refused request started a run anyway: %v", f.started)
	}
}
