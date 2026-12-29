package hosted

import (
	"net/http"
	"net/http/httptest"
	neturl "net/url"
	"strings"
	"testing"
	"time"

	"github.com/sondt99/gosint/internal/ogcard"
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

// TestTheCardIsHeldLongBecauseItsAddressChanges: the two decisions are one,
// and a long life would be wrong without the version in the address.
func TestTheCardIsHeldLongBecauseItsAddressChanges(t *testing.T) {
	quiet(t)
	f := newFakeDB()
	f.info.ID, f.info.Login = 7, "octocat"
	f.report = finished("octocat")
	useStore(t, f, nil)

	rec := httptest.NewRecorder()
	OGImage(rec, httptest.NewRequest(http.MethodGet, "/api/og?login=octocat&v=7", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body: %s)", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Content-Type"); got != "image/png" {
		t.Errorf("content type = %q", got)
	}
	if got := rec.Header().Get("Cache-Control"); !strings.Contains(got, "max-age=86400") {
		t.Errorf("Cache-Control = %q, want a day", got)
	}
	// An older address is answered with the current card rather than a
	// refusal: a crawler holding one should see a picture, not a broken
	// image.
	rec = httptest.NewRecorder()
	OGImage(rec, httptest.NewRequest(http.MethodGet, "/api/og?login=octocat&v=1", nil))
	if rec.Code != http.StatusOK {
		t.Errorf("an older address gave %d, want the current card", rec.Code)
	}
}

func TestNoCardForAnAccountNothingIsStoredFor(t *testing.T) {
	quiet(t)
	useStore(t, newFakeDB(), nil)
	rec := httptest.NewRecorder()
	OGImage(rec, httptest.NewRequest(http.MethodGet, "/api/og?login=octocat", nil))
	if rec.Code != http.StatusNotFound {
		t.Errorf("status = %d, want 404", rec.Code)
	}
}

func TestTheCardRouteRefusesANameThatCannotBeALogin(t *testing.T) {
	quiet(t)
	useStore(t, newFakeDB(), nil)
	for _, bad := range []string{"", "not a login", "a--b", "-x", "x/y", "'; DROP TABLE scans; --"} {
		rec := httptest.NewRecorder()
		OGImage(rec, httptest.NewRequest(http.MethodGet, "/api/og?login="+neturl.QueryEscape(bad), nil))
		if rec.Code != http.StatusBadRequest {
			t.Errorf("login %q gave %d, want 400", bad, rec.Code)
		}
	}
}

// TestThePageCarriesItsTagsAndNothingElseChanges: the HTML handed in comes
// back whole, with the tags spliced into its head.
func TestThePageCarriesItsTagsAndNothingElseChanges(t *testing.T) {
	quiet(t)
	f := newFakeDB()
	f.info.ID, f.info.Login = 7, "octocat"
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
