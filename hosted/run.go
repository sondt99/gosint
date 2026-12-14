package hosted

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/sondt99/gosint/internal/model"
	"github.com/sondt99/gosint/internal/pgstore"
	"github.com/sondt99/gosint/internal/scan"
)

// A scan driven from the page, with the half finished report kept here rather
// than in the browser (issue #51).
//
// The problem this solves is not progress and not size. It is authorship.
//
// A hosted scan runs a collector at a time, because a serverless function
// cannot stream and is killed at a wall clock. Until now the report travelled
// with the caller: each step answered with the report so far, and the page
// posted it back with the next step. Everything about that works except the
// one thing storing needs. Step cleans what comes back of every record a
// collector could turn into a request, but cleaning is not checking: no rule
// here can tell a report this server's collectors produced from one somebody
// typed. So a scan run from the page could be read and never kept, /{login}
// could hold only scans pushed to the deployment by somebody with the
// connection string, and GOSINT_HOSTED_WRITE existed to let an owner trade
// that away knowingly.
//
// With the report waiting in the database between steps, keyed by an id the
// server minted, the finished report never leaves this process. It is the
// server's own from the first collector to the last, so it may be stored on
// nobody's word.
//
// The shape of the exchange:
//
//	POST /api/step?target=T&collector=profile&run=new   starts one, answers with its id
//	POST /api/step?target=T&collector=C&run=<id>        runs C, writes the report back
//	POST /api/step?target=T&run=<id>&finish=1           stores what the run reached
//
// The page posts no report on any of them. It still receives one each time,
// because it has a scan to draw.
//
// Nothing here is required. A deployment with no database, one at its limit
// of live runs, or one that would not keep this account anyway, answers the
// first step with no run id, and the page carries the report itself exactly
// as it did before. That path is not deprecated and is not going away: it is
// what makes the page work against a deployment that stores nothing.

// newRun is the word a caller sends in place of an id to ask for one.
const newRun = "new"

// runStore is what this file needs of the shared database. It is an interface
// for the same reason scanStore is: the transport underneath pgstore speaks to
// one host over HTTPS and cannot be pointed at a server that exists only in a
// test.
type runStore interface {
	StartRun(ctx context.Context, id, login string, anonymous bool) (pgstore.Run, error)
	LoadRun(ctx context.Context, id, login string) (pgstore.Run, *model.Report, error)
	AdvanceRun(ctx context.Context, id string, from, to int, r *model.Report) (pgstore.Run, error)
	StopRun(ctx context.Context, id, reason string) error
	DropRun(ctx context.Context, id string) error
}

// runStoreFor is the shared store, asked for the run queries. A store that
// does not answer them is a store from an older build of this package, which
// is a deployment that keeps no run state rather than a failure.
func runStoreFor(ctx context.Context) (runStore, error) {
	s, err := storeFor(ctx)
	if err != nil {
		return nil, err
	}
	rs, ok := s.(runStore)
	if !ok {
		return nil, pgstore.ErrNotConfigured
	}
	return rs, nil
}

// runs is runStoreFor, as a variable so a test can point the handler at a
// store that exists only in the test. The same seam as storeFor and sessionFor.
var runs = runStoreFor

// runTimeout bounds one read or write of run state. It is the same bound the
// stored scan routes use, for the same reason: a serverless function has its
// own wall clock and must not spend it waiting on a database.
const runTimeout = storedTimeout

// runState is the run one step is being made against, nil when the caller is
// carrying the report itself.
type runState struct {
	store runStore
	// id is empty once the run has been given up on, which is how a step that
	// could not write its state tells the page to carry the report from here.
	id string
	// step is how many collectors had finished when this request arrived.
	step int
	// fresh is set on the request that started the run. Such a run is known
	// to be at step zero with nothing in it, so there is nothing to read back
	// and the second round trip to the database is not made.
	fresh bool
}

// wantsRun reports what the caller asked for in the run parameter: an id, the
// word that asks for a new one, or nothing at all.
func wantsRun(r *http.Request) string {
	return strings.TrimSpace(r.URL.Query().Get("run"))
}

// openRun resolves the run a step is being made against.
//
// Every way this can decline is a nil run and no error, because none of them
// is a failure of the request: a deployment with no database, one already
// running as many scans as it allows, an account this deployment would not
// keep a scan of anyway. In each case the caller is answered with no run id
// and carries the report itself, which is what the page does when it is given
// none.
//
// A run id that does not resolve is the one real refusal. It means the caller
// is continuing a scan that this deployment has given up on, finished or never
// had, and continuing it would silently start a different scan from nothing.
func openRun(w http.ResponseWriter, r *http.Request, target string, at int, anonymous bool) (*runState, bool) {
	asked := wantsRun(r)
	if asked == "" {
		return nil, true
	}
	s, err := runs(r.Context())
	if err != nil {
		if storingOff(err) {
			// Nothing to keep state in. The page is told so by the empty run
			// id in the answer and goes on carrying the report.
			return nil, true
		}
		fail(w, http.StatusServiceUnavailable, "the store this scan would be kept in could not be reached: "+pgstore.Safe(err))
		return nil, false
	}
	if asked == newRun {
		ctx, cancel := context.WithTimeout(r.Context(), runTimeout)
		defer cancel()
		if at != 0 {
			fail(w, http.StatusBadRequest, "a new run starts at the first collector")
			return nil, false
		}
		if !publishPolicy(target).keep {
			// This deployment would not keep a scan of this account however
			// it was produced, so there is nothing for run state to buy: the
			// report would be thrown away at the end either way. Declining
			// here is what stops a stranger filling the run table with scans
			// of accounts nobody asked for.
			return nil, true
		}
		id, err := pgstore.NewRunID()
		if err != nil {
			return nil, true
		}
		if _, err := s.StartRun(ctx, id, target, anonymous); err != nil {
			if errors.Is(err, pgstore.ErrBusy) {
				// Not a refusal: the scan runs, it is simply not one this
				// deployment can keep. Saying so in the report is the honest
				// half of that, and it is said at the end rather than here.
				return nil, true
			}
			return nil, true
		}
		return &runState{store: s, id: id, step: 0, fresh: true}, true
	}

	if !pgstore.ValidRunID(asked) {
		fail(w, http.StatusBadRequest, "that is not a run this server issued")
		return nil, false
	}
	// Not read here. The report and the step come back from the one read
	// seedFrom makes, and reading the row twice to learn the same thing would
	// double what every step of every scan costs the database.
	return &runState{store: s, id: asked}, true
}

// seed reads the report a run has reached, so the collector about to run has
// what the earlier ones found. It writes its own refusal and reports false
// when the step must not go on.
//
// It also notes any collector the caller has moved past without a step of its
// own ever reaching this server. That happens for a real reason: a step that
// fails does not end a hosted scan, because a report missing one section is
// worth more than no report, so the page writes a gap and asks for the next
// collector. The gap the page writes is its own and never reaches here, so
// this writes the server's.
func (rs *runState) seed(w http.ResponseWriter, r *http.Request, target string, at int) (*model.Report, bool) {
	if rs.fresh {
		// Just created: at step zero with nothing in it, and known to be,
		// without asking the database again.
		return nil, true
	}
	ctx, cancel := context.WithTimeout(r.Context(), runTimeout)
	defer cancel()
	run, report, err := rs.store.LoadRun(ctx, rs.id, target)
	switch {
	case errors.Is(err, pgstore.ErrNoRow):
		fail(w, http.StatusGone,
			"this scan is no longer being kept by the server. It may have finished, or been left too long between steps. Start it again.")
		return nil, false
	case err != nil:
		fail(w, http.StatusServiceUnavailable, "this scan's progress could not be read: "+pgstore.Safe(err))
		return nil, false
	}
	rs.step = run.Step
	if at < run.Step {
		// The caller is asking for a collector this run has already been
		// past. Running it would be work the page cannot use and a report
		// going backwards, so it is refused rather than quietly repeated.
		//
		// The refusal says where the run actually is, because the ordinary
		// way to arrive here is not a mistake: a page reloaded while a step
		// was in flight comes back believing the run is one behind where the
		// server took it, and that server finished the step after the page
		// had gone. Told the number, the caller carries on from there
		// instead of giving the run up and starting over.
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusConflict)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code":  "run_ahead",
			"step":  run.Step,
			"error": "that part of this scan has already been run: this scan has reached part " + strconv.Itoa(run.Step),
		})
		return nil, false
	}
	if report == nil {
		if at > 0 {
			// Nothing has been collected, so there is nothing for a later
			// collector to build on. A run in this state is one whose first
			// step never returned.
			fail(w, http.StatusConflict, "this scan has not read the profile yet, so it cannot go on to a later part")
			return nil, false
		}
		return nil, true
	}
	noteSkipped(report, run.Step, at)
	return report, true
}

// skippedGap is what the server writes for a collector the page moved past.
//
// It says what is true of every one of them and no more: this part never ran,
// so what it would have added is missing. It used to say "did not return",
// which reads as a part that was tried, and most of these were never asked
// for at all. Why the scan got no further is said once, by stoppedGap, out of
// what this server itself refused. The wording is a constant so a reader
// meets one sentence and not two spellings of it.
const skippedGap = "this part of the scan never ran, so anything it would have added is missing"

func noteSkipped(report *model.Report, from, to int) {
	names := scan.Names()
	for i := from; i < to && i < len(names); i++ {
		report.AddNotice(model.KindGap, names[i], skippedGap)
	}
}

// stoppedGap is the one sentence that says why a scan has parts it never ran.
//
// It is the server's half of a sentence the page also writes, word for word:
// scan.ts builds the same line when it gives up on a run it is carrying
// itself, and allowance.ts reads both back with one regular expression to put
// the count at the top of a report. So the three move together or a test
// here notices. The reason is appended whole, because it is already a
// sentence written for a reader: see explain and admit.
//
// It is worth its own line rather than being folded into every skipped part
// because a reader meets it once and not twenty six times, and because a
// reading that was kept has nothing else left of the stop: the page's own
// copy of the report, and every gap it wrote into it, goes when the page does.
func stoppedGap(done, total int, reason string) string {
	return fmt.Sprintf("the scan stopped after %d of %d parts, so the rest is missing. %s", done, total, reason)
}

// noteStopped writes that sentence into the report, when the run was sitting
// at a step this server had refused. A run that simply stopped being asked
// for, which is a page that went away, records nothing and says nothing: the
// gaps alone are the truth there.
func noteStopped(report *model.Report, run pgstore.Run, total int) {
	if run.Stopped == "" || run.Step >= total {
		return
	}
	report.AddNotice(model.KindGap, "hosted", stoppedGap(run.Step, total, run.Stopped))
}

// keepRun writes the report a step produced back to the run.
//
// A failure gives the run up rather than failing the scan: the id is cleared,
// the page is answered with none and carries the report from there, and the
// scan still finishes. What is lost is that it can be stored, and that is said
// in the report itself, because a scan that will not be kept and does not say
// so reads as one that was.
func keepRun(ctx context.Context, rs *runState, report *model.Report, at int) {
	if rs == nil || rs.id == "" {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, runTimeout)
	defer cancel()
	if _, err := rs.store.AdvanceRun(ctx, rs.id, rs.step, at+1, report); err != nil {
		report.AddNotice(model.KindNote, "hosted",
			"this scan's progress could not be written down, so it is being carried by the browser from here and will not be kept: "+pgstore.Safe(err))
		rs.id = ""
	}
}

// noteStop writes down why this server would not run the step that was asked
// for, so the scan can say it at the end.
//
// It is needed because of where the two halves of a hosted scan stand. The
// refusal is the answer to the page's request, so the page is the only one
// who ever sees the reason; and with run state the report is the server's and
// the page's copy of it is thrown away when the scan is finished. So a
// reading kept at /{login} carried the gaps and never the reason, and a scan
// that was refused everything after its first collector read exactly like an
// account with nothing to find.
//
// A failure here loses the explanation and nothing else. The refusal has
// already been written to the caller, and the scan ends no worse off than it
// did before the column existed.
func noteStop(ctx context.Context, rs *runState, reason string) {
	if rs == nil || rs.id == "" || strings.TrimSpace(reason) == "" {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, runTimeout)
	defer cancel()
	_ = rs.store.StopRun(ctx, rs.id, reason)
}

// FinishedRun is the answer to the request that ends a run.
type FinishedRun struct {
	Mode  string `json:"mode"`
	Login string `json:"login"`
	// Stored says whether the scan was written to this deployment's store.
	Stored bool  `json:"stored"`
	ScanID int64 `json:"scan_id,omitempty"`
	// Published says whether the page at /{login} may be listed and indexed.
	Published bool         `json:"published"`
	Report    model.Report `json:"report"`
}

// finishRun ends a run: it takes the report the run reached, notes every
// collector that never ran, stores it if this deployment keeps scans of this
// account, and removes the run.
//
// It is a request of its own rather than something the last step does, and
// that is the whole reason the page can be trusted to have shown what was
// kept. A scan does not always reach its last collector: a step can fail, and
// the visitor's allowance can end the scan part way. Ending on a separate
// request means those scans are kept too, with the server's own gaps where
// the missing parts are, instead of only the ones that happened to run to the
// end.
//
// Nothing here spends GitHub quota, so nothing here is charged against the
// visitor's share of the deployment's allowance.
func finishRun(w http.ResponseWriter, r *http.Request, target string) {
	asked := wantsRun(r)
	if !pgstore.ValidRunID(asked) {
		fail(w, http.StatusBadRequest, "that is not a run this server issued")
		return
	}
	s, err := runs(r.Context())
	if err != nil {
		if storingOff(err) {
			fail(w, http.StatusGone, "this server keeps no scans, so there is no run to finish")
			return
		}
		fail(w, http.StatusServiceUnavailable, "the store this scan would be kept in could not be reached: "+pgstore.Safe(err))
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), runTimeout)
	defer cancel()
	run, report, err := s.LoadRun(ctx, asked, target)
	switch {
	case errors.Is(err, pgstore.ErrNoRow):
		fail(w, http.StatusGone,
			"this scan is no longer being kept by the server. It may have been finished already, or left too long between steps.")
		return
	case err != nil:
		fail(w, http.StatusServiceUnavailable, "this scan's progress could not be read: "+pgstore.Safe(err))
		return
	case report == nil:
		// A run whose first collector never returned. There is nothing to
		// keep, and an empty report stored under an account's name would read
		// as an account with nothing to find.
		_ = s.DropRun(ctx, asked)
		fail(w, http.StatusConflict, "this scan read nothing, so there is nothing to keep")
		return
	}

	// Every collector from where the run stopped to the end never ran: a step
	// that failed, or the visitor's allowance ending the scan. The report says
	// which, in the same words a step that was moved past is given.
	//
	// Why it got no further comes first, where a reader meets it before the
	// list of what is missing, and only when this server is the one that
	// refused: see noteStopped.
	noteStopped(report, run, len(scan.Names()))
	noteSkipped(report, run.Step, len(scan.Names()))
	addBoundedNotice(report)
	if report.FinishedAt.IsZero() {
		report.FinishedAt = time.Now().UTC()
	}

	// The run goes before the scan is stored, not after. The report is in hand
	// either way, and a run left behind by a failed store is a second copy of
	// it sitting in the database until it expires.
	_ = s.DropRun(ctx, asked)

	// This is the point of the whole file: the report being stored here was
	// built by this process, collector by collector, and was never handed to
	// anybody in between. So it is stored on its own authority, and
	// GOSINT_HOSTED_WRITE is not consulted. See hostedMayWrite for what that
	// switch is actually about.
	kept := keepScan(r.Context(), report, true)
	writeJSON(w, FinishedRun{
		Mode: "hosted", Login: report.Target,
		Stored: kept.Stored, ScanID: kept.ID, Published: kept.Published,
		// The report as it was stored, warnings and all, so the page draws
		// what is at /{login} and not a second version of it.
		Report: *report,
	})
}
