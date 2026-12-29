package hosted

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/sondt99/gosint/internal/ogcard"
	"github.com/sondt99/gosint/internal/pgstore"
)

// Every platform that unfurls a link caches the picture by its address,
// several of them for a long time and one or two for good. So the address
// has to change when the card does, or a card drawn from a scan weeks old
// keeps being shown long after the account was scanned again.

func TestACardsAddressCarriesTheScanItWasDrawnFrom(t *testing.T) {
	a := cardURL("https://example.test", "octocat", 42)
	b := cardURL("https://example.test", "octocat", 43)
	if a == b {
		t.Fatal("two different scans of one account share a card address, so a cache would never fetch the second")
	}
	if !strings.Contains(a, "v=42") {
		t.Errorf("the address does not carry the scan's id: %s", a)
	}
	// The same scan is the same address, which is what keeps a cache useful.
	if a != cardURL("https://example.test", "octocat", 42) {
		t.Error("the same scan produced two addresses")
	}
	// A login that needs escaping is escaped, since it reaches a query.
	if got := cardURL("https://example.test", "a-b", 1); !strings.Contains(got, "login=a-b") {
		t.Errorf("address = %s", got)
	}
}

func TestTheTagsPointAtTheVersionedCard(t *testing.T) {
	card := ogcard.Card{
		Login: "octocat", Name: "The Octocat",
		ScannedAt: time.Date(2026, 12, 12, 10, 5, 0, 0, time.UTC),
	}
	tags := OGTags(card, 139, true, "https://example.test", 0)
	for _, want := range []string{
		`content="https://example.test/api/og?login=octocat&amp;v=139"`,
		`property="og:title" content="The Octocat (@octocat)"`,
		`property="og:updated_time" content="2026-12-12T10:05:00Z"`,
		`name="twitter:card" content="summary_large_image"`,
	} {
		if !strings.Contains(tags, want) {
			t.Errorf("the tags do not carry %s\n%s", want, tags)
		}
	}
	// A description is unfurled into a chat beside the picture, so it
	// reaches exactly the people the picture does, and carries no finding
	// about the account for the same reason the card does not.
	for _, said := range []string{
		"86", "1072", "1,072", "10 recorded", "repositories", "commits",
		// And no date either. og:updated_time carries one, which is machine
		// readable and never shown; the description is shown, so it says
		// what the account HAD left rather than when it was read.
		"12 Dec", "2026,", "10:05",
	} {
		if strings.Contains(describedBy(tags), said) {
			t.Errorf("the description carries %q, which is shown in a chat beside the picture\n%s", said, tags)
		}
	}
	if !strings.Contains(tags, "og:updated_time") {
		t.Error("og:updated_time is gone, and the platforms use it to decide whether to read a page again")
	}
	// An account nothing is stored for gets nothing at all: a link that
	// unfurls into an empty frame is worse than one that stays a link.
	if got := OGTags(ogcard.Card{}, 0, false, "https://example.test", 0); got != "" {
		t.Errorf("tags for an account with no scan: %q", got)
	}
}

// TestADisplayNameCannotBreakOutOfAnAttribute. The name is text the scanned
// account chose and it is going into an attribute on a page.
// describedBy pulls out just the description, which is the part a reader
// sees beside the picture.
func describedBy(tags string) string {
	const key = `property="og:description" content="`
	at := strings.Index(tags, key)
	if at < 0 {
		return ""
	}
	rest := tags[at+len(key):]
	end := strings.Index(rest, `"`)
	if end < 0 {
		return rest
	}
	return rest[:end]
}

func TestADisplayNameCannotBreakOutOfAnAttribute(t *testing.T) {
	card := ogcard.Card{Login: "octocat", Name: `" /><script>alert(1)</script><meta x="`}
	tags := OGTags(card, 1, true, "https://example.test", 0)
	if strings.Contains(tags, "<script") {
		t.Fatalf("a script survived into the tags:\n%s", tags)
	}
	if strings.Count(tags, "<meta") != strings.Count(tags, "/>") {
		t.Errorf("the tags do not balance, so one of them was broken open:\n%s", tags)
	}
}

// TestACardIsHeldOnlyAsLongAsTheRemovalPromiseAllows: a card does not change
// once its reading is named, so an unbounded cache looks free. It is not. The
// page behind the card can be taken down, and storedRemove promises that a
// removed account's newest reading outlives the removal by a minute fresh and
// ten more stale, saying in as many words that this is why those numbers are
// minutes and not hours. This route sent a day fresh with a week stale behind
// it and nothing purges the edge, so a removed page's card went on being
// served for a week.
func TestACardIsHeldOnlyAsLongAsTheRemovalPromiseAllows(t *testing.T) {
	quiet(t)
	f := newFakeDB()
	f.info.ID, f.info.Login, f.info.Published = 7, "octocat", true
	f.report = finished("octocat")
	f.scans = []pgstore.ScanInfo{f.info}
	useStore(t, f, nil)

	// Asked for by its own id: that reading never changes again.
	rec := httptest.NewRecorder()
	OGImage(rec, httptest.NewRequest(http.MethodGet, "/api/og?login=octocat&v=7", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body: %s)", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Content-Type"); got != "image/png" {
		t.Errorf("content type = %q", got)
	}
	if got := rec.Header().Get("Cache-Control"); got != freshByID {
		t.Errorf("Cache-Control = %q, want the window a named reading gets, %q", got, freshByID)
	}
	// Asked for without one: the newest, which scanning again replaces.
	rec = httptest.NewRecorder()
	OGImage(rec, httptest.NewRequest(http.MethodGet, "/api/og?login=octocat", nil))
	if got := rec.Header().Get("Cache-Control"); got != freshNewest {
		t.Errorf("Cache-Control = %q, want the window the newest reading gets, %q", got, freshNewest)
	}
}

// TestAnUnreadableVersionIsNotAFreeReadOfTheWholeReport: v used to be
// accepted and discarded. Every spelling of it was therefore a separate
// address that always missed the edge cache, and every miss pulled the
// account's whole compressed report out of Postgres, inflated it, fetched the
// avatar from GitHub and drew a PNG. No route here charges anything, so
// asking for v=1, v=2, v=3 was unbounded database egress and function time
// from one address, through the most expensive read in the package.
func TestAnUnreadableVersionIsNotAFreeReadOfTheWholeReport(t *testing.T) {
	quiet(t)
	f := newFakeDB()
	f.info.ID, f.info.Login, f.info.Published = 7, "octocat", true
	f.report = finished("octocat")
	f.scans = []pgstore.ScanInfo{f.info}
	useStore(t, f, nil)

	for _, v := range []string{"1", "99999", "0", "-3", "abc", "7x"} {
		before := f.reads
		rec := httptest.NewRecorder()
		OGImage(rec, httptest.NewRequest(http.MethodGet, "/api/og?login=octocat&v="+v, nil))
		if rec.Code == http.StatusOK {
			t.Errorf("v=%s was served a card drawn from a reading it did not ask for", v)
		}
		if v == "abc" || v == "7x" || v == "0" || v == "-3" {
			if f.reads != before {
				t.Errorf("v=%s read a report before noticing it is not an id", v)
			}
		}
	}
}

// TestNoCardForAPageNobodyPublished: a card is a picture of a page, and a page
// nobody published is nobody's public document. On a deployment that stores
// every scan and publishes none, this route drew the login, the display name
// and the avatar of a quiet account for anyone who asked, and marked the
// answer publicly cacheable, while the route that serves the report itself
// answered the same account no-store.
func TestNoCardForAPageNobodyPublished(t *testing.T) {
	quiet(t)
	f := newFakeDB()
	f.info.ID, f.info.Login, f.info.Published = 7, "octocat", false
	f.report = finished("octocat")
	f.scans = []pgstore.ScanInfo{f.info}
	useStore(t, f, nil)

	rec := httptest.NewRecorder()
	OGImage(rec, httptest.NewRequest(http.MethodGet, "/api/og?login=octocat&v=7", nil))
	if rec.Code != http.StatusNotFound {
		t.Errorf("status = %d, want 404: a card was drawn for a page nobody published", rec.Code)
	}
	if got := rec.Header().Get("Cache-Control"); strings.Contains(got, "public") {
		t.Errorf("Cache-Control = %q: the refusal is publicly cacheable", got)
	}
	// And the tags, which turn a pasted link into an unfurled card in any
	// chat window it is posted to, are not emitted either.
	index := []byte("<!doctype html><html><head><title>gosint</title></head><body>page</body></html>")
	rec = httptest.NewRecorder()
	Page(rec, httptest.NewRequest(http.MethodGet, "/api/page?login=octocat", nil), index)
	if out := rec.Body.String(); strings.Contains(out, "og:title") {
		t.Errorf("an unpublished account carries meta tags:\n%s", out)
	}
}

func TestThePageCarriesItsTagsAndNothingElseChanges(t *testing.T) {
	quiet(t)
	f := newFakeDB()
	f.info.ID, f.info.Login, f.info.Published = 7, "octocat", true
	f.report = finished("octocat")
	useStore(t, f, nil)

	index := []byte("<!doctype html><html><head><title>gosint</title></head><body>page</body></html>")
	rec := httptest.NewRecorder()
	Page(rec, httptest.NewRequest(http.MethodGet, "/api/page?login=octocat", nil), index)
	out := rec.Body.String()
	if !strings.Contains(out, "og:title") {
		t.Error("the page carries no tags for an account that has a scan")
	}
	if !strings.Contains(out, "<body>page</body>") || !strings.Contains(out, "<title>gosint</title>") {
		t.Errorf("the page itself did not survive:\n%s", out)
	}
	if strings.Index(out, "og:title") > strings.Index(out, "</head>") {
		t.Error("the tags landed outside the head")
	}

	// And an account with nothing stored gets the page back untouched.
	useStore(t, newFakeDB(), nil)
	rec = httptest.NewRecorder()
	Page(rec, httptest.NewRequest(http.MethodGet, "/api/page?login=torvalds", nil), index)
	if rec.Body.String() != string(index) {
		t.Errorf("the page was changed for an account with no scan:\n%s", rec.Body.String())
	}
}

// TestThePageDoesNotReadAWholeReportToPrintAName. The meta tags need a
// login, a name and a date. Getting them used to mean fetching the stored
// report, gunzipping it and decoding megabytes of JSON, then fetching the
// account's picture over the network, on every request from every crawler
// to every account page. The picture is never looked at here: what goes in
// a meta tag is the card's address, and the card is drawn at /api/og when
// something asks for it.
func TestThePageDoesNotReadAWholeReportToPrintAName(t *testing.T) {
	quiet(t)
	f := newFakeDB()
	f.info.ID, f.info.Login, f.info.DisplayName = 7, "octocat", "The Octocat"
	f.info.Published = true
	// No report in the fake at all. The page must still carry its tags,
	// which it cannot do if it is reading one.
	f.report = nil
	useStore(t, f, nil)

	index := []byte("<!doctype html><html><head><title>gosint</title></head><body>page</body></html>")
	rec := httptest.NewRecorder()
	Page(rec, httptest.NewRequest(http.MethodGet, "/api/page?login=octocat", nil), index)
	out := rec.Body.String()
	if !strings.Contains(out, "og:title") || !strings.Contains(out, "The Octocat") {
		t.Errorf("the page carries no tags without a report to read:\n%s", out)
	}
	if f.reads != 0 {
		t.Errorf("the report was read %d time(s) to print three fields", f.reads)
	}
	if f.infoReads != 1 {
		t.Errorf("rows read without the report = %d, want 1", f.infoReads)
	}
}
