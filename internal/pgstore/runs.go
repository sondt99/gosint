package pgstore

import (
	"context"
	"crypto/rand"
	"encoding/base32"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/sondt99/gosint/internal/model"
)

// This file holds a scan that is still running: the half finished report a
// hosted scan carries from one collector to the next (issue #51).
//
// Why it exists at all. A serverless function forgets everything between
// invocations, so a scan that runs a collector at a time had to keep its
// report somewhere, and the only place it had was the browser: each step
// answered with the report so far and the page posted it back with the next
// one. That works, and it is why the page can show real progress. What it
// costs is the one thing that matters for keeping a scan: nothing on the
// server can tell a report its own collectors produced from one the caller
// wrote instead. So a scan run from the page could be shown and never stored,
// and /{login} could only ever hold scans pushed to the deployment by
// somebody holding the connection string.
//
// With the report waiting here between steps, the finished report never
// leaves the process that made it. Storing it needs no trust in the caller
// and no proof from them, and the browser is back to being a thing that
// displays a scan rather than a thing that carries it.
//
// Three decisions are in the table:
//
//   - The id is a capability and not a secret about the account. Everything a
//     run holds is public data about a public account. All the id can do is
//     go on with a scan its holder started, and that is why it is minted from
//     crypto/rand rather than being a number anybody could count up through.
//   - A run has no foreign key to profiles. It is normally started for an
//     account nothing is stored for, and most runs never become a stored scan.
//   - A run tidies as it is written to, like claims, because a serverless
//     deployment has no scheduler. What expired is removed by the next caller
//     who starts one.

const (
	// RunIdle is how long a run waits between steps before it is given up on.
	// Every step pushes it out again, so it bounds a pause and not a scan: a
	// visitor who closes the tab mid scan leaves a row that goes within the
	// hour, and one whose step is slow is never cut off part way.
	RunIdle = 30 * time.Minute

	// RunLongest is the most a single run may last, counted from its start,
	// however busy it is. A hosted scan is twenty six collectors with a few
	// minutes each at worst, so an hour is generous for a real one and short
	// for a caller stepping one collector an hour to hold a row open.
	RunLongest = time.Hour

	// runGrace is how long an expired row is left alone before a later write
	// clears it out. Nothing reads an expired run, so the delay costs almost
	// nothing and keeps a clock that is a little out from deleting the report
	// of a scan somebody is in the middle of.
	runGrace = 10 * time.Minute

	// MaxLiveRuns bounds how many runs may be unfinished at once across the
	// whole deployment, which is what bounds what they can cost.
	//
	// Measured, from the numbers in ceiling.go: a finished report of an active
	// account is about 362 KB stored, and a run holds at most one of those. So
	// two hundred is about 70 MB at the very worst, against a default ceiling
	// of 384 MB for finished scans, and in practice far less: most runs are
	// part way through and most accounts are much smaller than the busiest.
	//
	// It is a last line and not the main one. What normally keeps this small
	// is that a run lives for minutes and the visitor throttle already charges
	// for every collector a caller runs.
	MaxLiveRuns = 200
)

// ErrBusy is returned when too many scans are already running to start
// another. It is not a failure of the deployment and must never be worded as
// one: it is a queue being full, and the answer is to come back shortly.
var ErrBusy = errors.New("pgstore: too many scans are already running")

// runIDShape is what a run id looks like: a prefix saying what it is, so one
// found in a log or an address can be recognised a year later, and 160 bits
// in base32.
//
// Base32 and not base64 for the same reason as a claim string: this travels in
// a query parameter, and the standard base32 alphabet needs no escaping there.
var runIDShape = regexp.MustCompile(`^gosintrun-[A-Z2-7]{32}$`)

const (
	runIDPrefix = "gosintrun-"
	// runIDBytes is 160 bits, which is what makes an id unguessable. Base32
	// turns it into exactly 32 characters with no padding.
	runIDBytes = 20
)

// NewRunID mints the id a scan is continued under. Nothing in it is derived
// from the account being scanned: an id anybody could work out from the name
// would let a stranger step somebody else's scan.
func NewRunID() (string, error) {
	b := make([]byte, runIDBytes)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("pgstore: a run id could not be made: %w", err)
	}
	return runIDPrefix + base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b), nil
}

// ValidRunID reports whether a string is an id this package issued. It is the
// same rule the column holds as a constraint, so a row cannot be written with
// anything else by anything holding the credential.
func ValidRunID(s string) bool { return runIDShape.MatchString(s) }

// Run is one scan that has not finished.
type Run struct {
	ID    string `json:"id"`
	Login string `json:"login"`
	// Step is how many collectors have finished, which is also the index of
	// the next one to run.
	Step int `json:"step"`
	// Anonymous records whether the scan started without a credential. It is
	// written down because the report's own plan is rewritten by every step
	// and a reader of the run should not have to inflate the report to learn it.
	Anonymous bool      `json:"anonymous"`
	StartedAt time.Time `json:"started_at"`
	UpdatedAt time.Time `json:"updated_at"`
	ExpiresAt time.Time `json:"expires_at"`
	// Stopped is this server's own words for the step the run is waiting at,
	// when that step was refused or failed, and empty otherwise. StopRun
	// writes it and AdvanceRun clears it, so it always belongs to the step
	// the run is at now and never to one it went on past.
	Stopped string `json:"stopped,omitempty"`
}

// runColumns is every column a Run is read from, in one place so the queries
// that return one cannot drift apart. The report is never among them: it is
// asked for by name, only by the one read that needs it.
const runColumns = `id, login::text AS login, step, anonymous, started_at, updated_at, expires_at, stopped`

func readRun(r row) Run {
	return Run{
		ID: r.text("id"), Login: r.text("login"), Step: r.num("step"),
		Anonymous: r.boolean("anonymous"), StartedAt: r.stamp("started_at"),
		UpdatedAt: r.stamp("updated_at"), ExpiresAt: r.stamp("expires_at"),
		Stopped: r.text("stopped"),
	}
}

// StartRun opens a run for one account, with no report in it yet.
//
// It refuses with ErrBusy when MaxLiveRuns scans are already unfinished. The
// count and the insert are one batch, so the ceiling cannot be walked past by
// two instances starting a run in the same instant; what it cannot do is stop
// them both counting the same live rows, so like the store's own ceiling this
// is a bound for planning and not a lock.
//
// Every expiry is worked out by the database, so nothing depends on the clock
// of whichever function is serving the request.
func (s *Store) StartRun(ctx context.Context, id, login string, anonymous bool) (Run, error) {
	if !s.ready() {
		return Run{}, ErrNotConfigured
	}
	if !ValidLogin(login) {
		return Run{}, ErrNoRow
	}
	if !ValidRunID(id) {
		return Run{}, fmt.Errorf("pgstore: that is not a run id this store issues")
	}
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()

	results, err := s.c.Batch(ctx, []statement{
		{Query: `DELETE FROM runs WHERE expires_at < now() - ($1::double precision * interval '1 second')`,
			Params: []any{runGrace.Seconds()}},
		// The SELECT in the WHERE is what makes the bound hold: with the
		// deployment already at MaxLiveRuns the insert writes no row at all,
		// and the read below finds nothing. An id is new every time, so there
		// is no conflict to handle.
		{Query: `INSERT INTO runs (id, login, anonymous, expires_at)
		         SELECT $1, $2, $3, now() + ($4::double precision * interval '1 second')
		         WHERE (SELECT count(*) FROM runs WHERE expires_at > now()) < $5`,
			Params: []any{id, login, anonymous, RunIdle.Seconds(), MaxLiveRuns}},
		{Query: `SELECT ` + runColumns + ` FROM runs WHERE id = $1`, Params: []any{id}},
	})
	if err != nil {
		return Run{}, err
	}
	if len(results) < 3 || len(results[2].Rows) == 0 {
		return Run{}, ErrBusy
	}
	return readRun(results[2].Rows[0]), nil
}

// LoadRun reads a live run and the report it has so far. The report is nil
// until the first collector has returned, which is the ordinary state of a run
// at its first step.
//
// The login is part of the lookup, not only read back from the row: an id for
// a scan of one account must not be usable to go on scanning another, because
// the report that comes out at the end is stored under the name it was
// started for.
//
// An expired run is never an answer. Its row may still be there, since
// clearing out happens on a later write, but a scan nobody came back to
// inside RunIdle is one this deployment has given up on.
func (s *Store) LoadRun(ctx context.Context, id, login string) (Run, *model.Report, error) {
	if !s.ready() {
		return Run{}, nil, ErrNotConfigured
	}
	if !ValidRunID(id) || !ValidLogin(login) {
		return Run{}, nil, ErrNoRow
	}
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	r, err := s.c.QueryOne(ctx, `SELECT `+runColumns+`, encode(report_gzip,'hex') AS report
		FROM runs WHERE id = $1 AND login = $2 AND expires_at > now()`, id, login)
	if err != nil {
		return Run{}, nil, err
	}
	run := readRun(r)
	blob, err := hex.DecodeString(r.text("report"))
	if err != nil {
		return run, nil, fmt.Errorf("pgstore: the report of that run could not be read back")
	}
	if len(blob) == 0 {
		// No collector has returned yet. Not a failure and not an empty
		// report: there is nothing to continue from, which is what the first
		// step expects to find.
		return run, nil, nil
	}
	report, err := inflate(blob)
	if err != nil {
		return run, nil, err
	}
	return run, report, nil
}

// AdvanceRun writes the report a run has reached and moves it on to the given
// step, which is how many collectors have now finished.
//
// The write only lands on a run that is still at `from`, so two requests
// stepping the same run at once cannot both be taken: the second finds the
// step moved and gets ErrNoRow. That is also what stops a caller replaying an
// old step to put a stale report back.
//
// Each advance pushes the idle expiry out, and the whole run is cut off at
// RunLongest from its start however busy it has been.
func (s *Store) AdvanceRun(ctx context.Context, id string, from, to int, r *model.Report) (Run, error) {
	if !s.ready() {
		return Run{}, ErrNotConfigured
	}
	if !ValidRunID(id) {
		return Run{}, ErrNoRow
	}
	if r == nil {
		return Run{}, fmt.Errorf("pgstore: a run cannot be advanced without a report")
	}
	if to <= from || from < 0 {
		return Run{}, fmt.Errorf("pgstore: a run only ever moves forward")
	}
	plain, packed, err := deflate(r)
	if err != nil {
		return Run{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	out, err := s.c.QueryOne(ctx, `UPDATE runs
		SET step = $3, report_gzip = decode($4,'hex'), report_bytes = $5,
		    stopped = NULL,
		    updated_at = now(), expires_at = now() + ($6::double precision * interval '1 second')
		WHERE id = $1 AND step = $2 AND expires_at > now()
		  AND started_at > now() - ($7::double precision * interval '1 second')
		RETURNING `+runColumns, id, from, to, hex.EncodeToString(packed), len(plain),
		RunIdle.Seconds(), RunLongest.Seconds())
	if err != nil {
		return Run{}, err
	}
	return readRun(out), nil
}

// maxStopReason bounds what one refusal may write into the row. The sentences
// this server writes are two lines at the very most; the bound is there
// because one of them can carry text GitHub wrote, and a column holding a
// report must not be the place a stranger's error message is stored whole.
const maxStopReason = 400

// StopRun records this server's own words for a step it would not run, so the
// scan can say why the rest of it is missing.
//
// Only the first reason at a step is kept. A page whose step was refused asks
// for the next collector and is refused the same way, so the later reasons are
// the first one again; and the first is the one that actually ended the scan.
// An advance clears the column, so a reason that was recorded and then run
// past does not outlive the step it belongs to.
//
// A run that is gone or expired is not an error: nothing is being recovered
// here but an explanation, and a scan nobody will finish needs none.
func (s *Store) StopRun(ctx context.Context, id, reason string) error {
	if !s.ready() {
		return ErrNotConfigured
	}
	if !ValidRunID(id) {
		return ErrNoRow
	}
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return nil
	}
	if len(reason) > maxStopReason {
		// Cut on a rune boundary: the text may be GitHub's own, and half a
		// character stored is a column that will not render.
		reason = strings.ToValidUTF8(reason[:maxStopReason], "") + "..."
	}
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	_, err := s.c.Exec(ctx, `UPDATE runs SET stopped = $2
		WHERE id = $1 AND stopped IS NULL AND expires_at > now()`, id, reason)
	return err
}

// DropRun removes a run. It is called when a scan finishes, so a run that
// became a stored scan does not go on holding a second copy of the report
// until it expires.
//
// A run that is already gone is not an error: the only thing this undoes is
// storage, and storage that is already free needs no undoing.
func (s *Store) DropRun(ctx context.Context, id string) error {
	if !s.ready() {
		return ErrNotConfigured
	}
	if !ValidRunID(id) {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	_, err := s.c.Exec(ctx, `DELETE FROM runs WHERE id = $1`, id)
	return err
}

// LiveRuns counts the scans that have not finished and have not expired. It is
// for a status line, not for deciding anything: StartRun makes its own check,
// in the same batch as the write.
func (s *Store) LiveRuns(ctx context.Context) (int, error) {
	if !s.ready() {
		return 0, ErrNotConfigured
	}
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	r, err := s.c.QueryOne(ctx, `SELECT count(*) AS live FROM runs WHERE expires_at > now()`)
	if err != nil {
		return 0, err
	}
	return r.num("live"), nil
}
