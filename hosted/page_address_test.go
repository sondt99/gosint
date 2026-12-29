package hosted

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// TestPageAddressReadsAnAccountAndAReading. The page at /{login} shows the
// newest reading of an account; the page at /{login}/{id} shows one
// particular reading. Which of the two is being asked for is decided here,
// and getting it wrong means serving a different scan than the address
// names, with that address printed on it as its own.
func TestPageAddressReadsAnAccountAndAReading(t *testing.T) {
	for _, c := range []struct {
		url       string
		wantLogin string
		wantID    int64
		why       string
	}{
		{"/octocat", "octocat", 0, "an account alone means its newest reading"},
		{"/octocat/7", "octocat", 7, "a reading of its own"},
		{"/octocat/", "octocat", 0, "a trailing slash is not a second segment"},
		{"/api/page?login=octocat", "octocat", 0, "the query form"},
		{"/api/page?login=@octocat", "octocat", 0, "an at sign is not part of a login"},
		{"/api/page?login=octocat&id=12", "octocat", 12, "the query form with a reading"},

		// A second segment that is not a reading is not an address this
		// page serves. Falling back to the account's newest would answer a
		// request for something that does not exist with something that
		// does, and print the asked-for address on it.
		{"/octocat/latest", "", 0, "a word is not a reading"},
		{"/octocat/0", "", 0, "zero is not an id"},
		{"/octocat/-1", "", 0, "a negative is not an id"},
		{"/octocat/7/8", "", 0, "three segments are not an address here"},
		{"/", "", 0, "no account at all"},

		// An unreadable id in the query falls back to the newest, which is
		// the documented behaviour of the query form and differs from the
		// path form on purpose: there the id is part of the address.
		{"/api/page?login=octocat&id=later", "octocat", 0, "an unreadable id in the query"},
		{"/api/page?login=octocat&id=0", "octocat", 0, "zero in the query"},
	} {
		login, id := pageAddress(httptest.NewRequest(http.MethodGet, c.url, nil))
		if login != c.wantLogin || id != c.wantID {
			t.Errorf("%s -> (%q, %d), want (%q, %d): %s", c.url, login, id, c.wantLogin, c.wantID, c.why)
		}
	}
}

// TestAPageNeverServesOneReadingUnderAnothersAddress. The two halves have to
// agree: whatever address is read out is the address the page names as its
// own, or a crawler is told two addresses are one page and keeps whichever
// it saw last.
func TestAPageNeverServesOneReadingUnderAnothersAddress(t *testing.T) {
	const origin = "https://example.test"
	if got := pageURL(origin, "octocat", 0); got != origin+"/octocat" {
		t.Errorf("the newest reading lives at %q", got)
	}
	if got := pageURL(origin, "octocat", 7); got != origin+"/octocat/7" {
		t.Errorf("a particular reading lives at %q", got)
	}
	// A login is escaped into the path, so nothing in it can add a segment.
	if got := pageURL(origin, "a/b", 0); got != origin+"/a%2Fb" {
		t.Errorf("a login with a slash in it built %q", got)
	}
}
