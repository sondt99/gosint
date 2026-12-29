package hosted

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/sondt99/gosint/internal/model"
	"github.com/sondt99/gosint/internal/pgstore"
)

// secret is what a connection string looks like, for the tests that prove one
// never reaches a visitor. It names no real host: every label here is one
// reserved for examples, and the password is a joke.
const (
	secret     = "postgresql://db_owner:hunter2@ep-made-up-pooler.c-5.example.neon.tech/db?sslmode=require"
	secretHost = "ep-made-up-pooler.c-5.example.neon.tech"
)

// fakeDB stands in for the shared database. Nothing here opens a socket.
type fakeDB struct {
	saved     []*model.Report
	published map[string]bool

	saveErr    error
	readErr    error
	headErr    error
	deleteErr  error
	listErr    error
	publishErr error

	info     pgstore.ScanInfo
	report   *model.Report
	profiles []pgstore.Profile
	scans    []pgstore.ScanInfo

	// listLimit is the last limit ListProfiles was asked for.
	listLimit int

	// dayUsed and dayNext are the cap as DayUsed reports it, and dayErr is a
	// store that could not count.
	dayUsed int
	dayNext time.Time
	dayErr  error

	// reads counts the full reads, heads the questions answered without one,
	// and marked the reads written down. A 304 that read a report, or a read
	// counted twice, is exactly what the tests here are about.
	reads int
	// infoReads counts reads that never touched the report blob.
	infoReads int
	heads     int
	marked    []string
	// unchanged makes Save answer the way it does for a scan that found
	// what a reading of the same day had already found.
	unchanged bool
}

func newFakeDB() *fakeDB {
	return &fakeDB{published: map[string]bool{}}
}

func (f *fakeDB) Save(_ context.Context, r *model.Report) (pgstore.Saved, error) {
	if f.saveErr != nil {
		return pgstore.Saved{}, f.saveErr
	}
	if f.unchanged {
		// The store kept nothing: this scan matched a reading it already
		// had, and what comes back is that reading.
		return pgstore.Saved{ID: 161, Unchanged: true, KeptAt: time.Date(2026, 12, 14, 8, 2, 0, 0, time.UTC)}, nil
	}
	f.saved = append(f.saved, r)
	return pgstore.Saved{ID: 7}, nil
}

// Head answers from the same row Latest and One answer from, so a test
// cannot accidentally make the two disagree.
func (f *fakeDB) Head(_ context.Context, _ string, id int64) (pgstore.ScanHead, error) {
	f.heads++
	if f.headErr != nil {
		return pgstore.ScanHead{}, f.headErr
	}
	if f.report == nil || (id > 0 && id != f.info.ID) {
		return pgstore.ScanHead{}, pgstore.ErrNoRow
	}
	return f.info.Head(), nil
}

func (f *fakeDB) MarkRead(_ context.Context, in pgstore.ScanInfo) error {
	f.marked = append(f.marked, in.Login)
	return nil
}

func (f *fakeDB) SetPublished(_ context.Context, login string, published bool) error {
	if f.publishErr != nil {
		return f.publishErr
	}
	f.published[strings.ToLower(login)] = published
	return nil
}

func (f *fakeDB) Latest(_ context.Context, _ string) (pgstore.ScanInfo, *model.Report, error) {
	f.reads++
	if f.readErr != nil {
		return pgstore.ScanInfo{}, nil, f.readErr
	}
	return f.info, f.report, nil
}

// Info is the row without the report, which is what the meta tags on an
// account page read. It counts as a read like any other, so a test can see
// that the page stopped fetching a whole report to print a name.
func (f *fakeDB) Info(_ context.Context, _ string, id int64) (pgstore.ScanInfo, error) {
	if id < 0 {
		return pgstore.ScanInfo{}, pgstore.ErrNoRow
	}
	f.infoReads++
	if f.readErr != nil {
		return pgstore.ScanInfo{}, f.readErr
	}
	if f.report == nil && f.info.ID == 0 {
		return pgstore.ScanInfo{}, pgstore.ErrNoRow
	}
	return f.info, nil
}

// One is held to the store's own contract: an id of zero is not an id, and
// is refused rather than answered with the newest. The fake was forgiving
// here once, and that forgiveness hid a handler calling One for the newest,
// which 404s every page on a real store.
func (f *fakeDB) One(_ context.Context, login string, id int64) (pgstore.ScanInfo, *model.Report, error) {
	if id <= 0 {
		return pgstore.ScanInfo{}, nil, pgstore.ErrNoRow
	}
	f.reads++
	if f.readErr != nil {
		return pgstore.ScanInfo{}, nil, f.readErr
	}
	for _, in := range f.scans {
		if in.ID == id && strings.EqualFold(in.Login, login) {
			return in, f.report, nil
		}
	}
	if id != f.info.ID {
		return pgstore.ScanInfo{}, nil, pgstore.ErrNoRow
	}
	return f.info, f.report, nil
}

func (f *fakeDB) ListScans(_ context.Context, login string, limit int) ([]pgstore.ScanInfo, error) {
	if f.listErr != nil {
		return nil, f.listErr
	}
	out := make([]pgstore.ScanInfo, 0, len(f.scans))
	for _, in := range f.scans {
		if strings.EqualFold(in.Login, login) {
			out = append(out, in)
		}
	}
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// DayUsed is how the cap stands. A test sets dayUsed to say that an account
// has had its readings for the day.
func (f *fakeDB) DayUsed(_ context.Context, _ string) (int, time.Time, error) {
	if f.dayErr != nil {
		return 0, time.Time{}, f.dayErr
	}
	return f.dayUsed, f.dayNext, nil
}

// ListProfiles records the limit it was asked for and honours it, so a test
// can hold the handler to both: the number it asks the store for, and the
// number that reaches the visitor.
func (f *fakeDB) ListProfiles(_ context.Context, limit int, publishedOnly bool) ([]pgstore.Profile, error) {
	f.listLimit = limit
	if f.listErr != nil {
		return nil, f.listErr
	}
	out := make([]pgstore.Profile, 0, len(f.profiles))
	for _, p := range f.profiles {
		if publishedOnly && !p.Published {
			continue
		}
		if limit > 0 && len(out) == limit {
			break
		}
		out = append(out, p)
	}
	return out, nil
}

func (f *fakeDB) Delete(_ context.Context, login string) error {
	if f.deleteErr != nil {
		return f.deleteErr
	}
	delete(f.published, strings.ToLower(login))
	return nil
}

// useStore points the handlers at a database that exists only in this test.
// A nil store with an error is how a deployment whose database is down, or
// which has none at all, is written here.
func useStore(t *testing.T, s scanStore, err error) {
	t.Helper()
	old := storeFor
	t.Cleanup(func() { storeFor = old })
	storeFor = func(context.Context) (scanStore, error) { return s, err }
}

// quiet clears every variable that decides what is stored, so a test says
// what it means and the environment of whoever runs it changes nothing.
func quiet(t *testing.T) {
	t.Helper()
	for _, k := range []string{pgstore.EnvURL, "GOSINT_PUBLISH", "GOSINT_PUBLISH_ALL", "GOSINT_ADMIN_TOKEN", "GOSINT_HOSTED_WRITE"} {
		t.Setenv(k, "")
	}
}

// finished is a small finished scan, as the last step hands one back.
func finished(login string) *model.Report {
	now := time.Now().UTC()
	return &model.Report{
		Schema: model.SchemaVersion, Tool: "gosint", Target: login,
		StartedAt: now.Add(-time.Minute), FinishedAt: now,
		Profile: &model.Profile{Login: login, Name: "A Name", ID: 7},
		Plan:    &model.Plan{Collectors: []string{"profile"}},
	}
}

func askStored(method, url string, edit ...func(*http.Request)) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, url, nil)
	for _, e := range edit {
		e(r)
	}
	rec := httptest.NewRecorder()
	Stored(rec, r)
	return rec
}

// body reads an answer as the page would.
func storedBody(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("the answer is not a JSON object: %s", rec.Body.String())
	}
	return out
}

// notesOf collects every remark a report carries from one collector.
func notesOf(r *model.Report, collector string) []string {
	var out []string
	for _, w := range r.Warnings {
		if w.Collector == collector {
			out = append(out, w.Message)
		}
	}
	return out
}

/* ------------------------------------------------------ who may publish --- */

// TestWhoMayBeStored is issue #41's decision, written out. The default is the
// safe end of it: an empty list stores nobody.
func TestWhoMayBeStored(t *testing.T) {
	cases := []struct {
		name        string
		list        string
		all         string
		login       string
		wantKeep    bool
		wantPublish bool
	}{
		{"nothing configured stores nothing", "", "", "octocat", false, false},
		{"an account the owner named", "octocat", "", "octocat", true, true},
		{"the case of the name does not matter", "OctoCat", "", "octocat", true, true},
		{"spaces around the names are not part of them", " octocat , acme-corp ", "", "acme-corp", true, true},
		{"an account nobody named", "acme-corp", "", "octocat", false, false},
		{"every scan, stored and published", "", "1", "octocat", true, true},
		{"every scan, written as a word", "", "true", "octocat", true, true},
		{"every scan, stored and published by nobody", "", "quiet", "octocat", true, false},
		{"quiet, whatever case it is written in", "", "QUIET", "octocat", true, false},
		{"a named account is published either way", "octocat", "quiet", "octocat", true, true},
		{"anything else is not a yes", "", "maybe", "octocat", false, false},
		{"and an empty value is not one either", "", "", "octocat", false, false},
		{"a name that cannot be a login is nobody", "octocat", "1", "not--valid", false, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			quiet(t)
			t.Setenv("GOSINT_HOSTED_WRITE", "1")
			t.Setenv("GOSINT_PUBLISH", c.list)
			t.Setenv("GOSINT_PUBLISH_ALL", c.all)
			got := publishPolicy(c.login)
			if got.keep != c.wantKeep || got.publish != c.wantPublish {
				t.Errorf("publishPolicy(%q) = %+v, want keep %v publish %v", c.login, got, c.wantKeep, c.wantPublish)
			}
		})
	}
}

func TestSavingIsOffUntilTheOwnerTurnsItOn(t *testing.T) {
	quiet(t)
	f := newFakeDB()
	useStore(t, f, nil)
	report := finished("octocat")
	keepScan(context.Background(), report, false)
	if len(f.saved) != 0 {
		t.Errorf("%d scan(s) were stored by a deployment that was told to store none", len(f.saved))
	}
	// Silence, not a remark: a deployment that keeps nothing is not a
	// deployment that fell short of anything.
	if notes := notesOf(report, "hosted"); len(notes) != 0 {
		t.Errorf("the report carries %v, and storing was simply off", notes)
	}
}

func TestSavingAnAccountTheOwnerNamed(t *testing.T) {
	quiet(t)
	t.Setenv("GOSINT_HOSTED_WRITE", "1")
	t.Setenv("GOSINT_PUBLISH", "octocat")
	f := newFakeDB()
	useStore(t, f, nil)
	report := finished("octocat")
	keepScan(context.Background(), report, false)
	if len(f.saved) != 1 || f.saved[0].Target != "octocat" {
		t.Fatalf("the scan was not stored: %+v", f.saved)
	}
	if !f.published["octocat"] {
		t.Error("an account the owner named is one the owner published, and its page is not marked as such")
	}
	if notes := notesOf(report, "hosted"); len(notes) != 0 {
		t.Errorf("a scan that was stored must say nothing about it: %v", notes)
	}
}

// TestStoringEveryScanPublishesItToo, which is what GOSINT_PUBLISH_ALL=1
// means: the deployment is a public directory and a scan anybody runs is a
// page anybody can find.
func TestStoringEveryScanPublishesItToo(t *testing.T) {
	quiet(t)
	t.Setenv("GOSINT_HOSTED_WRITE", "1")
	t.Setenv("GOSINT_PUBLISH_ALL", "1")
	f := newFakeDB()
	useStore(t, f, nil)
	report := finished("octocat")
	kept := keepScan(context.Background(), report, false)
	if len(f.saved) != 1 {
		t.Fatalf("%d scan(s) stored, want the one that finished", len(f.saved))
	}
	if !f.published["octocat"] || !kept.Published {
		t.Error("a scan stored because everything is stored was not published")
	}
}

// A reader who runs an account twice in a day, waiting for something to
// change, is owed the answer that nothing did: the store keeps no second
// copy, and the page they are sent to is the reading that was already there.
func TestAScanThatChangedNothingSaysSoAndKeepsNoSecondCopy(t *testing.T) {
	quiet(t)
	t.Setenv("GOSINT_HOSTED_WRITE", "1")
	t.Setenv("GOSINT_PUBLISH_ALL", "1")
	f := newFakeDB()
	f.unchanged = true
	useStore(t, f, nil)
	report := finished("octocat")
	kept := keepScan(context.Background(), report, false)
	if kept.ID != 161 {
		t.Errorf("the reader is sent to reading %d, want the 161 the scan matched", kept.ID)
	}
	said := ""
	for _, w := range report.Warnings {
		if strings.Contains(w.Message, "not kept as a second copy") {
			said = w.Message
		}
	}
	if said == "" {
		t.Fatalf("nothing in the report says why this scan was not kept: %+v", report.Warnings)
	}
	if !strings.Contains(said, "08:02 UTC today") {
		t.Errorf("it does not say when the reading it matched was taken: %q", said)
	}
}

// TestTheQuietValueStoresWithoutPublishing is the other half of that choice,
// and the one issue #41 asked for: a page at its own address, carrying
// noindex, on no list. It stays reachable because an operator who wants a
// store without a directory has nowhere else to go.
func TestTheQuietValueStoresWithoutPublishing(t *testing.T) {
	quiet(t)
	t.Setenv("GOSINT_HOSTED_WRITE", "1")
	t.Setenv("GOSINT_PUBLISH_ALL", "quiet")
	f := newFakeDB()
	useStore(t, f, nil)
	report := finished("octocat")
	kept := keepScan(context.Background(), report, false)
	if len(f.saved) != 1 {
		t.Fatalf("%d scan(s) stored, want the one that finished", len(f.saved))
	}
	if f.published["octocat"] || kept.Published {
		t.Error("the quiet value published a page")
	}
}

// TestAScanThatCouldNotBeKeptIsStillAScan is the rule the whole write path
// rests on: storing may never fail a scan.
func TestAScanThatCouldNotBeKeptIsStillAScan(t *testing.T) {
	quiet(t)
	t.Setenv("GOSINT_HOSTED_WRITE", "1")
	t.Setenv("GOSINT_PUBLISH", "octocat")
	f := newFakeDB()
	f.saveErr = errors.New("pgstore: the database could not be reached: dial tcp " + secretHost + ":443: connect: connection refused")
	useStore(t, f, nil)

	report := finished("octocat")
	keepScan(context.Background(), report, false)

	notes := notesOf(report, "hosted")
	if len(notes) != 1 || !strings.Contains(notes[0], "not kept") {
		t.Fatalf("the report does not say it was not kept: %v", notes)
	}
	// A failure to store is not a gap in the report. The report is whole, and
	// counting this as a gap would tell a reader the scan fell short.
	if report.Gaps() != 0 {
		t.Errorf("a scan that was not stored reads as having %d gap(s) in what it collected", report.Gaps())
	}
	if strings.Contains(notes[0], secretHost) {
		t.Errorf("the remark the visitor reads names the database host: %q", notes[0])
	}
}

func TestADeploymentWithNoDatabaseSaysNothingAtAll(t *testing.T) {
	quiet(t)
	t.Setenv("GOSINT_HOSTED_WRITE", "1")
	t.Setenv("GOSINT_PUBLISH", "octocat")
	useStore(t, nil, pgstore.ErrNotConfigured)
	report := finished("octocat")
	keepScan(context.Background(), report, false)
	if notes := notesOf(report, "hosted"); len(notes) != 0 {
		t.Errorf("a deployment with no database told the visitor %v, and there is nothing to tell", notes)
	}
}

// TestAFabricatedReportIsNotStoredUnderAnAccountsName. The page drives a
// hosted scan and hands its earlier parts back with every step, so the report
// that finishes a scan is partly client supplied.
func TestAFabricatedReportIsNotStoredUnderAnAccountsName(t *testing.T) {
	quiet(t)
	t.Setenv("GOSINT_HOSTED_WRITE", "1")
	t.Setenv("GOSINT_PUBLISH", "octocat")
	f := newFakeDB()
	useStore(t, f, nil)

	for _, report := range []*model.Report{
		{Schema: model.SchemaVersion, Target: "octocat", Tool: "gosint"},
		{Schema: model.SchemaVersion, Target: "octocat", Tool: "gosint", Profile: &model.Profile{Login: "someone-else"}},
	} {
		keepScan(context.Background(), report, false)
		if len(f.saved) != 0 {
			t.Fatalf("a report with no profile record of its own account was stored: %+v", f.saved)
		}
		if notes := notesOf(report, "hosted"); len(notes) != 1 || !strings.Contains(notes[0], "not kept") {
			t.Errorf("the visitor is not told it was not kept: %v", notes)
		}
	}
}

/* --------------------------------------------------------------- reading --- */

// storedFixture is a store holding one scan of one account.
func storedFixture(t *testing.T, login string, published bool) *fakeDB {
	t.Helper()
	f := newFakeDB()
	f.report = finished(login)
	f.report.AddWarning("repos", "a gap the scan recorded, which a stored scan has to carry through")
	f.info = pgstore.ScanInfo{
		ID: 7, Login: login, Kind: "scan",
		StartedAt:  f.report.StartedAt,
		FinishedAt: f.report.FinishedAt,
		CreatedAt:  f.report.FinishedAt.Add(time.Second),
		Published:  published, Gaps: f.report.Gaps(), DisplayName: "A Name",
		// The account row's revision, which the ETag is built from along
		// with the scan id and the published flag.
		Revision: 1765440000000000,
	}
	f.profiles = []pgstore.Profile{
		{Login: login, DisplayName: "A Name", ScanCount: 1, Published: published, UpdatedAt: f.info.CreatedAt},
		{Login: "kept-quiet", ScanCount: 1, Published: false, UpdatedAt: f.info.CreatedAt},
	}
	return f
}

func TestReadingTheNewestStoredScan(t *testing.T) {
	quiet(t)
	f := storedFixture(t, "octocat", true)
	useStore(t, f, nil)

	rec := askStored(http.MethodGet, "/api/stored?login=OctoCat")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body: %s)", rec.Code, rec.Body.String())
	}
	var got StoredScan
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("the answer is not a stored scan: %s", rec.Body.String())
	}
	if got.Mode != "stored" || got.Login != "octocat" || got.ID != 7 {
		t.Errorf("answer = %+v", got)
	}
	// The date is the whole difference between this and a live scan.
	if !got.ScannedAt.Equal(f.info.FinishedAt) {
		t.Errorf("scanned_at = %v, want the date of the scan itself %v", got.ScannedAt, f.info.FinishedAt)
	}
	if !got.Published {
		t.Error("the page sets its robots meta from this, and a published scan did not read as published")
	}
	// Every warning the scan recorded, carried through. A stored report that
	// drops its gaps is worse than no report.
	if got.Report.Gaps() != 1 {
		t.Errorf("the stored report came back with %d gap(s), want the one the scan recorded", got.Report.Gaps())
	}
	if got.Report.Target != "octocat" {
		t.Errorf("the report is not the one that was stored: %+v", got.Report)
	}
}

// TestEachReadingOfAnAccountCanBeOpenedByItself. The store keeps a history
// of an account, and a history nothing can reach is worse than none: the
// page would show one photograph and give no sign the others exist. So the
// list says which readings are held and each of them opens by its own id.
func TestEachReadingOfAnAccountCanBeOpenedByItself(t *testing.T) {
	quiet(t)
	f := storedFixture(t, "octocat", true)
	// Three readings of the account, the newest being the one the fixture
	// holds a report for.
	f.scans = []pgstore.ScanInfo{
		f.info,
		{ID: 6, Login: "octocat", Published: true, FinishedAt: f.info.FinishedAt.Add(-24 * time.Hour)},
		{ID: 5, Login: "octocat", Published: true, FinishedAt: f.info.FinishedAt.Add(-48 * time.Hour)},
	}
	useStore(t, f, nil)

	list := askStored(http.MethodGet, "/api/stored?login=octocat&scans=1")
	if list.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body: %s)", list.Code, list.Body.String())
	}
	var got StoredScans
	if err := json.Unmarshal(list.Body.Bytes(), &got); err != nil {
		t.Fatalf("the list is not JSON: %s", list.Body.String())
	}
	if len(got.Scans) != 3 {
		t.Fatalf("the list holds %d reading(s), want the three the store has", len(got.Scans))
	}
	// Newest first, because that is the order a reader reads it in.
	if got.Scans[0].ID != f.info.ID {
		t.Errorf("the list starts at %d, want the newest reading %d", got.Scans[0].ID, f.info.ID)
	}
	// No report rides on the list: it is a list of dates, and sending the
	// reports behind them would be megabytes for a few lines of text.
	if strings.Contains(list.Body.String(), `"report"`) {
		t.Error("the list carries a report, which is megabytes nobody asked for")
	}
	// The cap rides on it instead, because that is a fact about this list.
	if got.Limit != pgstore.ScansPerDay {
		t.Errorf("the list says the cap is %d, want %d", got.Limit, pgstore.ScansPerDay)
	}

	// And the reading the list names opens.
	one := askStored(http.MethodGet, "/api/stored?login=octocat&id="+strconv.FormatInt(f.info.ID, 10))
	if one.Code != http.StatusOK {
		t.Fatalf("one reading: status = %d, want 200 (body: %s)", one.Code, one.Body.String())
	}
	var scan StoredScan
	if err := json.Unmarshal(one.Body.Bytes(), &scan); err != nil {
		t.Fatalf("the reading is not JSON: %s", one.Body.String())
	}
	if scan.ID != f.info.ID {
		t.Errorf("asked for reading %d and got %d", f.info.ID, scan.ID)
	}
	// A reading asked for by its own id never changes again, so it may be
	// held far longer than the newest, which scanning again replaces.
	if cc := one.Header().Get("Cache-Control"); cc != freshByID {
		t.Errorf("Cache-Control = %q, want %q for a reading asked for by its id", cc, freshByID)
	}
	if cc := askStored(http.MethodGet, "/api/stored?login=octocat").Header().Get("Cache-Control"); cc != freshNewest {
		t.Errorf("Cache-Control = %q, want %q for the newest reading", cc, freshNewest)
	}
}

// TestAnIdThatNamesNothingIsSaidToNameNothing. Handing back the newest
// instead would be a different photograph under the name of the one asked
// for, which is the thing this whole route exists not to do.
func TestAnIdThatNamesNothingIsSaidToNameNothing(t *testing.T) {
	quiet(t)
	f := storedFixture(t, "octocat", true)
	useStore(t, f, nil)
	rec := askStored(http.MethodGet, "/api/stored?login=octocat&id=999999")
	if rec.Code != http.StatusNotFound {
		t.Errorf("status = %d, want 404 for an id the store does not hold (body: %s)", rec.Code, rec.Body.String())
	}
	for _, bad := range []string{"0", "-1", "nine", "9e9", " "} {
		rec := askStored(http.MethodGet, "/api/stored?login=octocat&id="+url.QueryEscape(bad))
		if rec.Code != http.StatusBadRequest && rec.Code != http.StatusNotFound {
			t.Errorf("id=%q gave %d, want it refused", bad, rec.Code)
		}
		if rec.Code == http.StatusOK {
			t.Errorf("id=%q was answered with a scan", bad)
		}
	}
}

// TestAnUnpublishedScanIsNotCachedAtTheEdge. A page that carries noindex is
// one nobody decided to publish, and it must not be held anywhere.
func TestAnUnpublishedScanIsNotCachedAtTheEdge(t *testing.T) {
	quiet(t)
	useStore(t, storedFixture(t, "octocat", false), nil)
	rec := askStored(http.MethodGet, "/api/stored?login=octocat")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body: %s)", rec.Code, rec.Body.String())
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store on a scan nobody published", cc)
	}
	if rec.Header().Get("X-Robots-Tag") != "noindex" {
		t.Error("a dossier served at a stable address must not be indexed by a crawler's own decision")
	}
}

// TestAnUnknownLoginIsSaidInWords is the one that matters most on the read
// side: an empty report would read as an account with nothing to find.
func TestAnUnknownLoginIsSaidInWords(t *testing.T) {
	quiet(t)
	f := newFakeDB()
	f.readErr = pgstore.ErrNoRow
	useStore(t, f, nil)

	rec := askStored(http.MethodGet, "/api/stored?login=octocat")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404 (body: %s)", rec.Code, rec.Body.String())
	}
	got := storedBody(t, rec)
	if got["code"] != "not_scanned" || got["login"] != "octocat" {
		t.Errorf("the page branches on this: %v", got)
	}
	msg, _ := got["error"].(string)
	if !strings.Contains(msg, "has not been scanned here") {
		t.Errorf("the refusal does not say why there is nothing: %q", msg)
	}
	if _, isReport := got["report"]; isReport {
		t.Error("a login nothing is stored for came back with a report in the body")
	}
}

// A link to a reading the store no longer keeps is an ordinary thing to
// follow: this deployment keeps a limited number of them and the oldest go.
// Answering that the account has never been scanned here is false whenever
// its own page is one click away, and twenty links started saying exactly
// that the day twenty readings were removed at once.
func TestAReadingThatHasGoneIsNotAnAccountNobodyRead(t *testing.T) {
	quiet(t)
	f := newFakeDB()
	// The account is kept, as its newest reading: the one asked for by id
	// is not that one.
	f.report = finished("octocat")
	f.info = pgstore.ScanInfo{ID: 161, Login: "octocat", Published: true}
	useStore(t, f, nil)

	rec := askStored(http.MethodGet, "/api/stored?login=octocat&id=159")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404 (body: %s)", rec.Code, rec.Body.String())
	}
	got := storedBody(t, rec)
	if got["code"] != "reading_gone" {
		t.Errorf("the page branches on this: %v", got)
	}
	msg, _ := got["error"].(string)
	if strings.Contains(msg, "has not been scanned here") {
		t.Errorf("it says the account was never read, with its page one click away: %q", msg)
	}
	if !strings.Contains(msg, "not kept here any more") {
		t.Errorf("it does not say what happened to the reading: %q", msg)
	}
}

// The other half of the same question: an account with nothing kept at all
// still gets the plain answer, whatever id was asked for.
func TestAnIdForAnAccountNobodyReadIsStillSaidPlainly(t *testing.T) {
	quiet(t)
	f := newFakeDB()
	f.readErr = pgstore.ErrNoRow
	useStore(t, f, nil)

	rec := askStored(http.MethodGet, "/api/stored?login=octocat&id=159")
	got := storedBody(t, rec)
	if got["code"] != "not_scanned" {
		t.Errorf("an account nothing is kept for came back as %v", got)
	}
}

func TestADeploymentThatKeepsNothingSaysSoRatherThanFailing(t *testing.T) {
	quiet(t)
	useStore(t, nil, pgstore.ErrNotConfigured)

	one := askStored(http.MethodGet, "/api/stored?login=octocat")
	if one.Code != http.StatusNotFound {
		t.Errorf("status = %d, want 404 (body: %s)", one.Code, one.Body.String())
	}
	// The listing is a list, and an empty one is an answer: the cover draws
	// nothing and says nothing.
	list := askStored(http.MethodGet, "/api/stored")
	if list.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body: %s)", list.Code, list.Body.String())
	}
	var got StoredList
	if err := json.Unmarshal(list.Body.Bytes(), &got); err != nil {
		t.Fatalf("the listing is not JSON: %s", list.Body.String())
	}
	if got.Profiles == nil || len(got.Profiles) != 0 {
		t.Errorf("profiles = %v, want an empty list and never null", got.Profiles)
	}
}

func TestTheListingHoldsOnlyWhatWasPublished(t *testing.T) {
	quiet(t)
	useStore(t, storedFixture(t, "octocat", true), nil)
	rec := askStored(http.MethodGet, "/api/stored")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body: %s)", rec.Code, rec.Body.String())
	}
	var got StoredList
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("the listing is not JSON: %s", rec.Body.String())
	}
	if len(got.Profiles) != 1 || got.Profiles[0].Login != "octocat" {
		t.Fatalf("profiles = %+v, want only the published account", got.Profiles)
	}
	if !got.Profiles[0].Published {
		t.Error("the listing holds an account nobody published")
	}
}

// TestTheListingIsTheNewestFewAndCannotBeWalked. Each published account has
// a page at an address of its own, and that is the thing a reader came for.
// The roll of everybody ever scanned here is not: a directory of people is
// worth more to somebody collecting them than the sum of its entries, and
// this route is the only place that would have handed one over.
//
// So the cap is on the server, there is no offset and no cursor, and nothing
// in the query string moves it.
func TestTheListingIsTheNewestFewAndCannotBeWalked(t *testing.T) {
	quiet(t)
	f := storedFixture(t, "octocat", true)
	// Far more published accounts than the cover shows.
	f.profiles = nil
	for i := 0; i < publishedShown*5; i++ {
		f.profiles = append(f.profiles, pgstore.Profile{
			Login: "account-" + strconv.Itoa(i), ScanCount: 1, Published: true,
			UpdatedAt: f.info.CreatedAt, LastScanned: f.info.FinishedAt,
		})
	}
	useStore(t, f, nil)

	// Every shape of asking for more, including the ones a paging route
	// would answer and the ones this one answered before.
	for _, query := range []string{
		"", "?limit=500", "?limit=0", "?limit=-1", "?offset=10", "?page=2",
		"?cursor=account-9", "?all=1", "?count=1", "?publishedShown=100",
	} {
		rec := askStored(http.MethodGet, "/api/stored"+query)
		if rec.Code != http.StatusOK {
			t.Fatalf("%q: status = %d, want 200 (body: %s)", query, rec.Code, rec.Body.String())
		}
		var got StoredList
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatalf("%q: the listing is not JSON: %s", query, rec.Body.String())
		}
		if len(got.Profiles) > publishedShown {
			t.Errorf("%q listed %d accounts, and the cap is %d", query, len(got.Profiles), publishedShown)
		}
		if f.listLimit != publishedShown {
			t.Errorf("%q asked the store for %d, and the cap is %d", query, f.listLimit, publishedShown)
		}
	}

	// And the answer carries no total, under any name: a count of everybody
	// held here is the same disclosure one row at a time.
	rec := askStored(http.MethodGet, "/api/stored")
	var loose map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &loose); err != nil {
		t.Fatal(err)
	}
	for key := range loose {
		switch strings.ToLower(key) {
		case "total", "count", "profile_count", "more", "next", "cursor", "offset":
			t.Errorf("the listing carries %q, which says how many accounts are held here", key)
		}
	}
}

/* -------------------------------------------------------------- removal --- */

func TestRemovalNeedsTheDeploymentsOwnToken(t *testing.T) {
	quiet(t)
	t.Setenv("GOSINT_ADMIN_TOKEN", "the-owners-token")
	f := storedFixture(t, "octocat", true)
	f.published["octocat"] = true
	useStore(t, f, nil)

	bearer := func(v string) func(*http.Request) {
		return func(r *http.Request) { r.Header.Set("Authorization", v) }
	}
	for _, c := range []struct {
		name string
		edit func(*http.Request)
		want int
	}{
		{"no token at all", func(*http.Request) {}, http.StatusUnauthorized},
		{"the wrong token", bearer("Bearer not-the-token"), http.StatusUnauthorized},
		{"a prefix of the token", bearer("Bearer the-owners"), http.StatusUnauthorized},
	} {
		t.Run(c.name, func(t *testing.T) {
			rec := askStored(http.MethodDelete, "/api/stored?login=octocat", c.edit)
			if rec.Code != c.want {
				t.Fatalf("status = %d, want %d (body: %s)", rec.Code, c.want, rec.Body.String())
			}
			if !f.published["octocat"] {
				t.Error("the account was removed by a request that carried no working token")
			}
		})
	}

	rec := askStored(http.MethodDelete, "/api/stored?login=octocat", bearer("Bearer the-owners-token"))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body: %s)", rec.Code, rec.Body.String())
	}
	if f.published["octocat"] {
		t.Error("removal has to really remove, and the account is still there")
	}
	if got := storedBody(t, rec); got["removed"] != "octocat" {
		t.Errorf("the answer does not say what was removed: %v", got)
	}
}

func TestRemovalRefusesWhenNoTokenIsConfigured(t *testing.T) {
	quiet(t)
	f := storedFixture(t, "octocat", true)
	useStore(t, f, nil)
	rec := askStored(http.MethodDelete, "/api/stored?login=octocat",
		func(r *http.Request) { r.Header.Set("Authorization", "Bearer anything") })
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403 (body: %s)", rec.Code, rec.Body.String())
	}
	if got := storedBody(t, rec); !strings.Contains(got["error"].(string), "not configured") {
		t.Errorf("the refusal does not say why: %v", got)
	}
}

func TestRemovingAnAccountThatIsNotThere(t *testing.T) {
	quiet(t)
	t.Setenv("GOSINT_ADMIN_TOKEN", "the-owners-token")
	f := newFakeDB()
	f.deleteErr = pgstore.ErrNoRow
	useStore(t, f, nil)
	rec := askStored(http.MethodDelete, "/api/stored?login=octocat",
		func(r *http.Request) { r.Header.Set("Authorization", "Bearer the-owners-token") })
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404 (body: %s)", rec.Code, rec.Body.String())
	}
}

/* ---------------------------------------------- a database that is down --- */

// TestNoDatabaseErrorReachingAVisitorCarriesAHost is the credential rule, on
// every route that can answer with a database error. The transport writes the
// address it was asking into its own error text, and those errors reach a
// visitor, so everything built from one goes through pgstore.Safe.
func TestNoDatabaseErrorReachingAVisitorCarriesAHost(t *testing.T) {
	quiet(t)
	t.Setenv("GOSINT_ADMIN_TOKEN", "the-owners-token")
	// What a real failure looks like when nothing cleans it: the driver puts
	// the address in, and the database quotes the whole string back.
	down := errors.New("pgstore: the database could not be reached: Post \"https://" + secretHost +
		"/sql\": dial tcp: lookup " + secretHost + ": no such host, using " + secret)

	f := newFakeDB()
	f.readErr, f.listErr, f.deleteErr, f.saveErr, f.publishErr = down, down, down, down, down

	for _, c := range []struct {
		name  string
		store scanStore
		err   error
	}{
		{"the database answers with its own address", f, nil},
		{"the database could not be opened at all", nil, down},
	} {
		t.Run(c.name, func(t *testing.T) {
			useStore(t, c.store, c.err)
			for _, call := range []struct {
				method, url string
			}{
				{http.MethodGet, "/api/stored"},
				{http.MethodGet, "/api/stored?login=octocat"},
				{http.MethodDelete, "/api/stored?login=octocat"},
			} {
				rec := askStored(call.method, call.url,
					func(r *http.Request) { r.Header.Set("Authorization", "Bearer the-owners-token") })
				for _, part := range []string{secret, secretHost, "hunter2", "db_owner", "neon.tech", "sslmode"} {
					if strings.Contains(rec.Body.String(), part) {
						t.Errorf("%s %s answered with %q in the body: %s", call.method, call.url, part, rec.Body.String())
					}
				}
				if rec.Code == http.StatusOK && call.method == http.MethodDelete {
					t.Errorf("%s %s reported success while the database was down", call.method, call.url)
				}
			}
		})
	}

	// And the same on the write path, where the message is carried in the
	// report rather than in a status.
	t.Setenv("GOSINT_HOSTED_WRITE", "1")
	t.Setenv("GOSINT_PUBLISH", "octocat")
	useStore(t, f, nil)
	report := finished("octocat")
	keepScan(context.Background(), report, false)
	for _, note := range notesOf(report, "hosted") {
		for _, part := range []string{secret, secretHost, "hunter2", "db_owner", "neon.tech"} {
			if strings.Contains(note, part) {
				t.Errorf("a remark the visitor reads carries %q: %q", part, note)
			}
		}
	}
}

// TestASaveThatCannotBePublishedIsStillSaved. The page carries noindex until
// a page is published, so a failed publish leaves things the safe way round.
func TestASaveThatCannotBePublishedIsStillSaved(t *testing.T) {
	quiet(t)
	t.Setenv("GOSINT_HOSTED_WRITE", "1")
	t.Setenv("GOSINT_PUBLISH", "octocat")
	f := newFakeDB()
	f.publishErr = errors.New("pgstore: the database answered 500")
	useStore(t, f, nil)

	report := finished("octocat")
	keepScan(context.Background(), report, false)
	if len(f.saved) != 1 {
		t.Fatalf("%d scan(s) stored, want the one that finished", len(f.saved))
	}
	notes := notesOf(report, "hosted")
	if len(notes) != 1 || !strings.Contains(notes[0], "noindex") {
		t.Errorf("the visitor is not told the page was not published: %v", notes)
	}
}

// TestThePageCannotWriteUnlessItIsTurnedOn is the gate that matters most
// here. A scan on this deployment runs a collector at a time and the page
// hands the report back between steps, so nothing on this side can tell a
// report a scan produced from one a visitor wrote. An address like /{login}
// reads as what this tool found, so the page may not fill it by default.
func TestThePageCannotWriteUnlessItIsTurnedOn(t *testing.T) {
	for _, tc := range []struct {
		name, hostedWrite string
		wantStored        int
	}{
		{"unset", "", 0},
		{"off", "0", 0},
		{"no", "no", 0},
		{"nonsense", "maybe", 0},
		{"on", "1", 1},
		{"true", "true", 1},
		{"yes, in capitals", "YES", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			quiet(t)
			t.Setenv("GOSINT_PUBLISH", "octocat")
			t.Setenv("GOSINT_HOSTED_WRITE", tc.hostedWrite)
			fake := newFakeDB()
			useStore(t, fake, nil)
			report := finished("octocat")
			keepScan(context.Background(), report, false)
			if got := len(fake.saved); got != tc.wantStored {
				t.Fatalf("%d scan(s) stored, want %d", got, tc.wantStored)
			}
			if tc.wantStored == 0 {
				// The owner named this account and has a database, so the
				// report has to say why nothing was kept.
				said := strings.Join(notesOf(report, "hosted"), " ")
				if !strings.Contains(said, "gosint publish") {
					t.Errorf("nothing says why the scan was not kept: %v", report.Warnings)
				}
				if report.Gaps() != 0 {
					t.Errorf("not keeping a copy was recorded as a gap in the report itself")
				}
			}
		})
	}
}

// TestADeploymentWithNoDatabaseIsSilentWhicheverWayTheGateIsSet: an off
// switch is not news. A deployment with no database says nothing about
// storing to anybody, whatever else is configured.
func TestADeploymentWithNoDatabaseIsSilentWhicheverWayTheGateIsSet(t *testing.T) {
	for _, hostedWrite := range []string{"", "1"} {
		quiet(t)
		t.Setenv("GOSINT_PUBLISH", "octocat")
		t.Setenv("GOSINT_HOSTED_WRITE", hostedWrite)
		useStore(t, nil, pgstore.ErrNotConfigured)
		report := finished("octocat")
		keepScan(context.Background(), report, false)
		if len(report.Warnings) != 0 {
			t.Errorf("GOSINT_HOSTED_WRITE=%q: a deployment with no database said %v", hostedWrite, report.Warnings)
		}
	}
}

/* ------------------------------------------- what may be held, and where --- */

// TestEveryHeaderOnEveryRoute is issue #45 written out. The difference
// between a public document and one nobody published has to be in the
// headers, not only in the robots meta, so every route is asked twice.
func TestEveryHeaderOnEveryRoute(t *testing.T) {
	for _, c := range []struct {
		name      string
		url       string
		published bool
		want      string
		etag      bool
	}{
		{"the newest scan of a published account", "/api/stored?login=octocat", true, "public, max-age=60, stale-while-revalidate=600", true},
		{"the newest scan of an account nobody published", "/api/stored?login=octocat", false, "no-store", false},
		{"the published listing", "/api/stored", true, "public, max-age=60, stale-while-revalidate=600", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			quiet(t)
			useStore(t, storedFixture(t, "octocat", c.published), nil)
			rec := askStored(http.MethodGet, c.url)
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200 (body: %s)", rec.Code, rec.Body.String())
			}
			if got := rec.Header().Get("Cache-Control"); got != c.want {
				t.Errorf("Cache-Control = %q, want %q", got, c.want)
			}
			if got := rec.Header().Get("ETag"); (got != "") != c.etag {
				t.Errorf("ETag = %q, want one: %v", got, c.etag)
			}
			// A dossier at a stable address is not something a crawler
			// should index on its own initiative, published or not.
			if got := rec.Header().Get("X-Robots-Tag"); got != "noindex" {
				t.Errorf("X-Robots-Tag = %q, want noindex", got)
			}
			// Nothing here may vary on anything a visitor controls: it would
			// give nearly every request its own cache entry and undo the lot.
			if got := rec.Header().Get("Vary"); got != "" {
				t.Errorf("Vary = %q, want nothing", got)
			}
		})
	}
}

// TestNothingThatIsNotAnAnswerIsCached: a refusal, a 404 and a removal are
// no-store, so a mistake is never held at the edge.
func TestNothingThatIsNotAnAnswerIsCached(t *testing.T) {
	down := errors.New("pgstore: the database answered 500")

	for _, c := range []struct {
		name   string
		method string
		url    string
		setup  func(t *testing.T)
		want   int
	}{
		{"a login nothing is stored for", http.MethodGet, "/api/stored?login=octocat",
			func(t *testing.T) { f := newFakeDB(); f.readErr = pgstore.ErrNoRow; useStore(t, f, nil) }, http.StatusNotFound},
		{"a name that cannot be a login", http.MethodGet, "/api/stored?login=not--valid",
			func(t *testing.T) { useStore(t, newFakeDB(), nil) }, http.StatusBadRequest},
		{"an id that is not one", http.MethodGet, "/api/stored?login=octocat&id=seven",
			func(t *testing.T) { useStore(t, newFakeDB(), nil) }, http.StatusBadRequest},
		{"a database that is down", http.MethodGet, "/api/stored?login=octocat",
			func(t *testing.T) { f := newFakeDB(); f.readErr = down; useStore(t, f, nil) }, http.StatusServiceUnavailable},
		{"a listing that could not be read", http.MethodGet, "/api/stored",
			func(t *testing.T) { f := newFakeDB(); f.listErr = down; useStore(t, f, nil) }, http.StatusServiceUnavailable},
		{"a method this route does not serve", http.MethodPut, "/api/stored?login=octocat",
			func(t *testing.T) { useStore(t, newFakeDB(), nil) }, http.StatusMethodNotAllowed},
		{"a removal that worked", http.MethodDelete, "/api/stored?login=octocat",
			func(t *testing.T) { useStore(t, storedFixture(t, "octocat", true), nil) }, http.StatusOK},
		{"a removal of an account that is not there", http.MethodDelete, "/api/stored?login=octocat",
			func(t *testing.T) { f := newFakeDB(); f.deleteErr = pgstore.ErrNoRow; useStore(t, f, nil) }, http.StatusNotFound},
	} {
		t.Run(c.name, func(t *testing.T) {
			quiet(t)
			t.Setenv("GOSINT_ADMIN_TOKEN", "the-owners-token")
			c.setup(t)
			rec := askStored(c.method, c.url, func(r *http.Request) {
				r.Header.Set("Authorization", "Bearer the-owners-token")
			})
			if rec.Code != c.want {
				t.Fatalf("status = %d, want %d (body: %s)", rec.Code, c.want, rec.Body.String())
			}
			if got := rec.Header().Get("Cache-Control"); got != "no-store" {
				t.Errorf("Cache-Control = %q, want no-store", got)
			}
			if got := rec.Header().Get("ETag"); got != "" {
				t.Errorf("ETag = %q, want none: there is nothing here to hold", got)
			}
			if got := rec.Header().Get("X-Robots-Tag"); got != "noindex" {
				t.Errorf("X-Robots-Tag = %q, want noindex", got)
			}
		})
	}
}

/* ------------------------------------------ a copy the reader already has --- */

// TestACopyThatIsStillCurrentCostsNoReport is the point of the whole thing:
// a 1.8 MB row is not read to tell a reader that what they hold is current.
func TestACopyThatIsStillCurrentCostsNoReport(t *testing.T) {
	quiet(t)
	f := storedFixture(t, "octocat", true)
	useStore(t, f, nil)

	first := askStored(http.MethodGet, "/api/stored?login=octocat")
	tag := first.Header().Get("ETag")
	if tag == "" {
		t.Fatal("the answer carries no ETag, so a reader has nothing to come back with")
	}
	if f.reads != 1 {
		t.Fatalf("the first read made %d reads of the report, want one", f.reads)
	}

	again := askStored(http.MethodGet, "/api/stored?login=octocat",
		func(r *http.Request) { r.Header.Set("If-None-Match", tag) })
	if again.Code != http.StatusNotModified {
		t.Fatalf("status = %d, want 304 (body: %s)", again.Code, again.Body.String())
	}
	if f.reads != 1 {
		t.Errorf("the report was read %d times, want the 304 to have read none of it", f.reads)
	}
	if f.heads != 1 {
		t.Errorf("%d heads were asked for, want the one that answered the 304", f.heads)
	}
	if again.Body.Len() != 0 {
		t.Errorf("the 304 carries a body of %d bytes", again.Body.Len())
	}
	// A 304 stands in for the answer it would have sent, so it carries the
	// same headers: a reader must not be told to stop caching by it.
	if got := again.Header().Get("Cache-Control"); got != "public, max-age=60, stale-while-revalidate=600" {
		t.Errorf("Cache-Control on the 304 = %q", got)
	}
	if got := again.Header().Get("ETag"); got != tag {
		t.Errorf("ETag on the 304 = %q, want %q", got, tag)
	}
	if got := again.Header().Get("X-Robots-Tag"); got != "noindex" {
		t.Errorf("X-Robots-Tag on the 304 = %q", got)
	}
	// And nothing is written down about a read that never reached a report.
	if len(f.marked) != 1 {
		t.Errorf("reads written down: %v, want only the one that sent a report", f.marked)
	}
}

// TestATagThatDoesNotMatchGetsTheWholeScan covers a reader holding an older
// scan, a reader holding a copy from before the page was published, and a
// header that is not a list of tags at all. None of them is an error: the
// answer is simply the whole thing.
func TestATagThatDoesNotMatchGetsTheWholeScan(t *testing.T) {
	quiet(t)
	f := storedFixture(t, "octocat", true)
	useStore(t, f, nil)
	current := askStored(http.MethodGet, "/api/stored?login=octocat").Header().Get("ETag")

	for _, c := range []struct {
		name string
		tag  string
	}{
		{"a copy of an older scan", `"6-p-1765440000000000"`},
		{"a copy from before the page was published", `"7-u-1765440000000000"`},
		{"a copy from before the display name changed", `"7-p-1765430000000000"`},
		{"a tag somebody made up", `"nonsense"`},
		{"a tag that is not quoted", "7-p-1765440000000000"},
		{"an empty header value", "   "},
		{"a header that is not tags at all", "<<<>>>, ,,"},
		{"a tag with the wrong shape of weakness", `WW/` + current},
		{"a list of tags, none of them ours", `"a", W/"b", "c"`},
	} {
		t.Run(c.name, func(t *testing.T) {
			before := f.reads
			rec := askStored(http.MethodGet, "/api/stored?login=octocat",
				func(r *http.Request) { r.Header.Set("If-None-Match", c.tag) })
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200 and the whole scan (body: %s)", rec.Code, rec.Body.String())
			}
			if f.reads != before+1 {
				t.Errorf("the report was not read for a tag that does not match")
			}
			if rec.Header().Get("ETag") != current {
				t.Errorf("the answer carries %q, want the tag it is current at, %q", rec.Header().Get("ETag"), current)
			}
		})
	}
}

// TestACopyIsAcceptedHoweverACacheSpellsItBack. A cache may send the tag back
// weak, or send several, or ask about whatever is there.
func TestACopyIsAcceptedHoweverACacheSpellsItBack(t *testing.T) {
	quiet(t)
	f := storedFixture(t, "octocat", true)
	useStore(t, f, nil)
	tag := askStored(http.MethodGet, "/api/stored?login=octocat").Header().Get("ETag")

	for _, header := range []string{tag, "W/" + tag, `"other", ` + tag, tag + ` , "other"`, "*"} {
		rec := askStored(http.MethodGet, "/api/stored?login=octocat",
			func(r *http.Request) { r.Header.Set("If-None-Match", header) })
		if rec.Code != http.StatusNotModified {
			t.Errorf("If-None-Match %q gave %d, want 304", header, rec.Code)
		}
	}
}

// TestAnUnpublishedPageAnswersNoConditionalRequest. It is no-store, so a
// reader has no copy to hold, and it must never be told one is current.
func TestAnUnpublishedPageAnswersNoConditionalRequest(t *testing.T) {
	quiet(t)
	f := storedFixture(t, "octocat", false)
	useStore(t, f, nil)

	for _, header := range []string{`"7-u-1765440000000000"`, `"7-p-1765440000000000"`, "*"} {
		rec := askStored(http.MethodGet, "/api/stored?login=octocat",
			func(r *http.Request) { r.Header.Set("If-None-Match", header) })
		if rec.Code != http.StatusOK {
			t.Errorf("If-None-Match %q on an unpublished page gave %d, want the whole answer", header, rec.Code)
		}
		if got := rec.Header().Get("Cache-Control"); got != "no-store" {
			t.Errorf("Cache-Control = %q, want no-store", got)
		}
		if got := rec.Header().Get("ETag"); got != "" {
			t.Errorf("an unpublished page handed out the tag %q", got)
		}
	}
}

// TestAConditionalRequestForSomethingThatIsNotThere: the 404 is the answer,
// and it says so in words rather than answering 304 about a copy of nothing.
func TestAConditionalRequestForSomethingThatIsNotThere(t *testing.T) {
	quiet(t)
	f := newFakeDB()
	f.readErr = pgstore.ErrNoRow
	useStore(t, f, nil)

	rec := askStored(http.MethodGet, "/api/stored?login=octocat",
		func(r *http.Request) { r.Header.Set("If-None-Match", `"7-p-1"`) })
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404 (body: %s)", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", got)
	}
}

// TestAHeadThatFailsFallsBackToTheWholeAnswer. The cheap question is an
// optimisation, and one that cannot be made is not a failure the reader
// needs to hear about.
func TestAHeadThatFailsFallsBackToTheWholeAnswer(t *testing.T) {
	quiet(t)
	f := storedFixture(t, "octocat", true)
	f.headErr = errors.New("pgstore: the database answered 500")
	useStore(t, f, nil)

	rec := askStored(http.MethodGet, "/api/stored?login=octocat",
		func(r *http.Request) { r.Header.Set("If-None-Match", `"7-p-1765440000000000"`) })
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want the whole scan (body: %s)", rec.Code, rec.Body.String())
	}
	if f.reads != 1 {
		t.Errorf("the report was read %d times", f.reads)
	}
}

/* ------------------------------------------------- when a page was read --- */

func TestAReadIsWrittenDownAndA304IsNot(t *testing.T) {
	quiet(t)
	f := storedFixture(t, "octocat", true)
	useStore(t, f, nil)

	askStored(http.MethodGet, "/api/stored?login=octocat")
	if len(f.marked) != 1 {
		t.Errorf("reads written down: %v, want the one read that sent a report", f.marked)
	}
	tag := askStored(http.MethodGet, "/api/stored?login=octocat").Header().Get("ETag")
	before := len(f.marked)
	askStored(http.MethodGet, "/api/stored?login=octocat",
		func(r *http.Request) { r.Header.Set("If-None-Match", tag) })
	if len(f.marked) != before {
		t.Errorf("a 304 was written down as a read: %v", f.marked)
	}
	// The published listing is not a read of any one account either.
	askStored(http.MethodGet, "/api/stored")
	if len(f.marked) != before {
		t.Errorf("a listing was written down as a read of the account: %v", f.marked)
	}
}

func TestAnUnpublishedPageIsStillARead(t *testing.T) {
	quiet(t)
	f := storedFixture(t, "octocat", false)
	useStore(t, f, nil)
	askStored(http.MethodGet, "/api/stored?login=octocat")
	// Being unpublished is about who may link to it, not about whether
	// anybody opened it: the store orders what it would drop by both.
	if len(f.marked) != 1 {
		t.Errorf("reads written down: %v, want the one that was made", f.marked)
	}
}

/* --------------------------------------------------- a store that is full --- */

// TestAScanThatDoesNotFitIsSaidInWords. The full store is the one failure on
// this path somebody can do something about, and nothing was lost.
func TestAScanThatDoesNotFitIsSaidInWords(t *testing.T) {
	quiet(t)
	t.Setenv("GOSINT_HOSTED_WRITE", "1")
	t.Setenv("GOSINT_PUBLISH", "octocat")
	f := newFakeDB()
	f.saveErr = &pgstore.FullError{Held: 400 << 20, Ceiling: 384 << 20, Asked: 370362}
	useStore(t, f, nil)

	report := finished("octocat")
	keepScan(context.Background(), report, false)

	notes := notesOf(report, "hosted")
	if len(notes) != 1 {
		t.Fatalf("the report says %v", notes)
	}
	for _, want := range []string{"full", "Nothing was removed", "--prune", pgstore.EnvMaxMB} {
		if !strings.Contains(notes[0], want) {
			t.Errorf("the remark does not say %q: %q", want, notes[0])
		}
	}
	// A store that is full is not a gap in the report: nothing is missing
	// from what the scan collected.
	if report.Gaps() != 0 {
		t.Errorf("a scan that was not kept reads as having %d gap(s)", report.Gaps())
	}
	if f.published["octocat"] {
		t.Error("a scan that was not stored was published anyway")
	}
}

// TestNoConditionalPathLeaksTheCredential: the same rule as everywhere else,
// on the routes this change added.
func TestNoConditionalPathLeaksTheCredential(t *testing.T) {
	quiet(t)
	down := errors.New("pgstore: the database could not be reached: Post \"https://" + secretHost +
		"/sql\": dial tcp: lookup " + secretHost + ": no such host, using " + secret)
	f := storedFixture(t, "octocat", true)
	f.headErr, f.readErr, f.listErr = down, down, down
	useStore(t, f, nil)

	for _, url := range []string{
		"/api/stored?login=octocat",
		"/api/stored?login=octocat&id=7",
		"/api/stored?login=octocat&scans=1",
		"/api/stored",
	} {
		rec := askStored(http.MethodGet, url, func(r *http.Request) {
			r.Header.Set("If-None-Match", `"7-p-1765440000000000"`)
		})
		for _, part := range []string{secret, secretHost, "hunter2", "db_owner", "neon.tech", "sslmode"} {
			if strings.Contains(rec.Body.String(), part) {
				t.Errorf("%s answered with %q in the body: %s", url, part, rec.Body.String())
			}
			for _, values := range rec.Header() {
				for _, v := range values {
					if strings.Contains(v, part) {
						t.Errorf("%s answered with %q in a header: %q", url, part, v)
					}
				}
			}
		}
	}
}

/* ------------------------------------------- the cap on one account --- */

// askRoom runs the check a scan makes before it starts, through a recorder.
func askRoom(t *testing.T, target string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	ok := roomForAnother(rec, httptest.NewRequest(http.MethodGet, "/api/scan?target="+target, nil), target)
	if ok != (rec.Code == http.StatusOK) {
		t.Fatalf("roomForAnother returned %v and wrote %d", ok, rec.Code)
	}
	return rec
}

// TestAnAccountAtItsCapIsTurnedAwayBeforeTheScanAndNotAfterIt.
//
// The write makes the same check under a lock and is the one that decides.
// Without this one the visitor spends twenty six steps of the deployment's
// GitHub allowance on a report that cannot be kept, and is told so at the
// very end, which is the worst moment to tell anybody anything.
func TestAnAccountAtItsCapIsTurnedAwayBeforeTheScanAndNotAfterIt(t *testing.T) {
	quiet(t)
	t.Setenv("GOSINT_PUBLISH_ALL", "1")
	f := newFakeDB()
	f.dayUsed = pgstore.ScansPerDay
	f.dayNext = time.Now().UTC().Add(5 * time.Hour)
	useStore(t, f, nil)

	rec := askRoom(t, "octocat")
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("status = %d, want 429 (body: %s)", rec.Code, rec.Body.String())
	}
	var said map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &said); err != nil {
		t.Fatalf("the refusal is not JSON: %s", rec.Body.String())
	}
	if said["code"] != "account_limit" {
		t.Errorf("code = %v, want account_limit so the page can tell this from every other refusal", said["code"])
	}
	// The refusal says when, in words and in the header a machine reads.
	if msg, _ := said["error"].(string); !strings.Contains(msg, "UTC") {
		t.Errorf("the refusal does not say when another is possible: %q", msg)
	}
	if rec.Header().Get("Retry-After") == "" {
		t.Error("a 429 with no Retry-After leaves a client guessing")
	}
	// And it is never cached: the answer stops being true the moment the
	// window moves.
	if cc := rec.Header().Get("Cache-Control"); cc != freshNever {
		t.Errorf("Cache-Control = %q, want %q", cc, freshNever)
	}

	// One below the cap is let through.
	f.dayUsed = pgstore.ScansPerDay - 1
	if rec := askRoom(t, "octocat"); rec.Code != http.StatusOK {
		t.Errorf("an account below its cap was refused with %d", rec.Code)
	}
}

// TestTheCapOnlyBindsWhereTheScanWouldBeKept. The cap exists to bound what
// the store holds. A deployment that keeps nothing holds nothing, so there
// is nothing to bound, and refusing a scan there would be a limit for its
// own sake.
func TestTheCapOnlyBindsWhereTheScanWouldBeKept(t *testing.T) {
	quiet(t)
	f := newFakeDB()
	f.dayUsed = pgstore.ScansPerDay * 10
	useStore(t, f, nil)
	// Nothing is published or stored here: GOSINT_PUBLISH and
	// GOSINT_PUBLISH_ALL are both empty, which is the default.
	if rec := askRoom(t, "octocat"); rec.Code != http.StatusOK {
		t.Errorf("a deployment that keeps nothing refused a scan with %d", rec.Code)
	}
}

// TestADatabaseThatCannotBeCountedDoesNotRefuseTheScan. The write is the
// guard; this check is the courtesy. A store that cannot answer must not
// turn into a deployment that will not scan.
func TestADatabaseThatCannotBeCountedDoesNotRefuseTheScan(t *testing.T) {
	quiet(t)
	t.Setenv("GOSINT_PUBLISH_ALL", "1")
	f := newFakeDB()
	f.dayUsed, f.dayErr = pgstore.ScansPerDay, errors.New("the store is unreachable")
	useStore(t, f, nil)
	if rec := askRoom(t, "octocat"); rec.Code != http.StatusOK {
		t.Errorf("a store that could not be counted refused the scan with %d", rec.Code)
	}
	// And a deployment with no store at all is the same answer.
	useStore(t, nil, errors.New("no database is configured"))
	if rec := askRoom(t, "octocat"); rec.Code != http.StatusOK {
		t.Errorf("a deployment with no store refused the scan with %d", rec.Code)
	}
}

// TestAScanThatTheCapTurnedAwayAtTheWriteSaysSoInItsOwnWords. The store's
// refusal is the one a reader can act on and the one that is not a fault, so
// it must not read as a database that would not take the scan.
func TestAScanThatTheCapTurnedAwayAtTheWriteSaysSoInItsOwnWords(t *testing.T) {
	report := finished("octocat")
	notKept(report, &pgstore.TooSoonError{Login: "octocat", Used: pgstore.ScansPerDay, Limit: pgstore.ScansPerDay})
	if len(report.Warnings) != 1 {
		t.Fatalf("the report carries %d notice(s), want one", len(report.Warnings))
	}
	said := report.Warnings[0].Message
	for _, want := range []string{"readings of an account a day", "Nothing is missing from the report"} {
		if !strings.Contains(said, want) {
			t.Errorf("the note does not say %q: %q", want, said)
		}
	}
	// A note and not a gap: nothing is missing from the report itself.
	if report.Warnings[0].Kind != model.KindNote {
		t.Errorf("the cap was recorded as %q, want a note", report.Warnings[0].Kind)
	}
}

// TestTheListOfReadingsIsNotHeldAnywhere. It carries how the cap stands, and
// that changes the moment anybody scans. A held copy of it tells a reader
// who has just been refused a scan, on the same page, that another reading
// may still be taken today. Measured on the deployment before it was fixed.
func TestTheListOfReadingsIsNotHeldAnywhere(t *testing.T) {
	quiet(t)
	f := storedFixture(t, "octocat", true)
	f.scans = []pgstore.ScanInfo{f.info, {ID: 6, Login: "octocat", Published: true}}
	f.dayUsed = pgstore.ScansPerDay
	useStore(t, f, nil)

	rec := askStored(http.MethodGet, "/api/stored?login=octocat&scans=1")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body: %s)", rec.Code, rec.Body.String())
	}
	if cc := rec.Header().Get("Cache-Control"); cc != freshNever {
		t.Errorf("Cache-Control = %q, want %q: the cap it carries goes stale the moment anybody scans", cc, freshNever)
	}
	// The reading itself is still cached, because it does not carry the cap
	// and is the expensive one.
	if cc := askStored(http.MethodGet, "/api/stored?login=octocat").Header().Get("Cache-Control"); cc != freshNewest {
		t.Errorf("the reading itself is %q, want %q: this change must not have turned caching off everywhere", cc, freshNewest)
	}
	// And the answer says the cap is reached, not what it was a minute ago.
	var got StoredScans
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Used != pgstore.ScansPerDay || got.Limit != pgstore.ScansPerDay {
		t.Errorf("the list says %d of %d used, want %d of %d", got.Used, got.Limit, pgstore.ScansPerDay, pgstore.ScansPerDay)
	}
}
