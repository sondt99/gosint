package hosted

import (
	"context"
	"fmt"
	"html"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/sondt99/gosint/internal/model"
	"github.com/sondt99/gosint/internal/ogcard"
	"github.com/sondt99/gosint/internal/pgstore"
)

// What a link to a stored scan looks like when it is pasted somewhere.
//
// Two things are needed and neither can be done in the browser. The meta
// tags have to be in the HTML the server returns, because the crawlers that
// unfurl a link do not run JavaScript, and the picture has to be a raster
// image at a URL, because those crawlers fetch one by address and refuse
// SVG. So this file serves both: the image at /api/og, and the page itself
// with its tags already in it.
//
// An account this deployment holds nothing for gets no tags at all. A card
// for an account nobody has scanned would be a picture of nothing, and a
// link that unfurls into an empty frame is worse than one that stays a link.

// ogTimeout bounds everything one card needs: the stored scan, and the
// account's picture from GitHub.
const ogTimeout = 12 * time.Second

// avatarLimit caps what is read from GitHub for one avatar. A profile
// picture at the size asked for is tens of kilobytes; anything past this is
// not one, and reading it would be a serverless function's whole memory
// spent on somebody else's choice of file.
const avatarLimit = 4 << 20

// avatarHost is the one host GitHub serves avatars from. The address comes
// out of a stored report, so it is input: see the same check in the page's
// own avatarSrc.
const avatarHost = "avatars.githubusercontent.com"

// cardFor builds the card for one account, or reports that there is nothing
// to draw.
// cardTagsFor is cardFor without the report and without the picture: the
// fields the meta tags use, read from the scan's own row.
//
// The name is the one the listing holds rather than the one on the profile
// inside the report. They are written from the same place and agree; this
// one costs a column instead of a whole document.
func cardTagsFor(ctx context.Context, login string, id int64) (ogcard.Card, int64, bool) {
	s, err := storeFor(ctx)
	if err != nil {
		return ogcard.Card{}, 0, false
	}
	ctx, cancel := context.WithTimeout(ctx, ogTimeout)
	defer cancel()
	// The same branch as the page's own read: the store refuses One with no
	// id rather than answering with the newest, so zero asks for the newest.
	if id < 0 {
		return ogcard.Card{}, 0, false
	}
	info, err := s.Info(ctx, login, id)
	if err != nil {
		return ogcard.Card{}, 0, false
	}
	// Tags for an unpublished account turn a link to it into an unfurled card
	// in any chat window it is pasted into. See cardFor.
	if !info.Published {
		return ogcard.Card{}, 0, false
	}
	return ogcard.Card{
		Login:     info.Login,
		Name:      info.DisplayName,
		ScannedAt: info.FinishedAt,
	}, info.ID, true
}

func cardFor(ctx context.Context, login string, id int64) (card ogcard.Card, version int64, ok bool) {
	s, err := storeFor(ctx)
	if err != nil {
		return ogcard.Card{}, 0, false
	}
	ctx, cancel := context.WithTimeout(ctx, ogTimeout)
	defer cancel()
	// The same branch as the page's own read, and for the same reason: the
	// store refuses One with no id rather than answering with the newest.
	var (
		info   pgstore.ScanInfo
		report *model.Report
		err2   error
	)
	if id > 0 {
		info, report, err2 = s.One(ctx, login, id)
	} else {
		info, report, err2 = s.Latest(ctx, login)
	}
	err = err2
	if err != nil || report == nil {
		return ogcard.Card{}, 0, false
	}
	// A card is a picture of a page, and a page nobody published is nobody's
	// public document. This route used to draw one anyway: on a deployment
	// that stores every scan and publishes none, the login, the display name
	// and the avatar of a quiet account were served to anyone who asked, with
	// a public cache header on them, while the route that serves the report
	// itself answered the same account no-store.
	if !info.Published {
		return ogcard.Card{}, 0, false
	}
	card = ogcard.Card{
		Login:     info.Login,
		Name:      info.DisplayName,
		ScannedAt: info.FinishedAt,
	}
	if report.Profile != nil {
		if report.Profile.Name != "" {
			card.Name = report.Profile.Name
		}
		card.Avatar = avatarOf(ctx, report.Profile.AvatarURL)
	}
	// The reading's own id, which is exactly what a cache key needs: a
	// reading is written once and never changes, and scanning again makes a
	// new one. See cardURL for why the picture's address carries it.
	return card, info.ID, true
}

// cardVersion reads the v parameter: which stored reading the card is of.
// Empty asks for the newest. Anything that is not a positive whole number is
// refused rather than quietly read as the newest, so a crawler holding a
// mangled address is told so instead of being handed a different picture
// under the address of the one it asked for.
func cardVersion(raw string) (int64, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, nil
	}
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("v is not the id of a stored reading")
	}
	return n, nil
}

// cardURL is where a card lives, and it carries the id of the scan it was
// drawn from.
//
// This is the whole answer to the one thing that would otherwise make these
// cards wrong over time. Every platform that unfurls a link caches the
// picture by its address, several of them for a very long time and one or
// two of them for good. An address that never changed would keep showing a
// scan from weeks ago, with its date and its counts, long after the account
// had been scanned again.
//
// With the id in the address, the same scan is the same address and stays
// cached, which is what a cache is for, and a new scan is a new address that
// no cache has ever seen.
//
// What this cannot fix, and nothing on a server can: a link already posted
// in a chat is usually rendered into that message once and frozen there.
// Those cards stay as they were, and a reader following the link still
// arrives at the page as it is now.
func cardURL(origin, login string, version int64) string {
	u := origin + "/api/og?login=" + url.QueryEscape(login)
	if version > 0 {
		u += "&v=" + strconv.FormatInt(version, 10)
	}
	return u
}

// pageURL is the address a page carries as its own: the account, or one of
// its readings. A page at /{login}/{id} that named /{login} as its address
// would be telling every crawler that the two are one page, and whichever it
// kept would be the wrong one half the time.
func pageURL(origin, login string, id int64) string {
	u := origin + "/" + url.PathEscape(login)
	if id > 0 {
		u += "/" + strconv.FormatInt(id, 10)
	}
	return u
}

// avatarOf fetches and decodes the account's picture, and returns nil for
// every way that can fail. A card without a picture is drawn with the
// project's own mark instead, so none of these is worth failing the request
// over.
func avatarOf(ctx context.Context, raw string) image.Image {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme != "https" || u.Host != avatarHost || u.User != nil {
		return nil
	}
	// Asked for at the size the card draws, so GitHub sends a small image
	// rather than the original.
	q := u.Query()
	q.Set("s", "320")
	u.RawQuery = q.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil
	}
	req.Header.Set("User-Agent", "gosint")
	resp, err := (&http.Client{Timeout: ogTimeout}).Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil
	}
	img, _, err := image.Decode(io.LimitReader(resp.Body, avatarLimit))
	if err != nil {
		return nil
	}
	return img
}

// OGImage serves GET /api/og?login=<login>: the picture a link to that
// account's page unfurls into.
//
// It spends no GitHub quota worth counting: one request for a profile
// picture, and the scan itself comes from the store. So it is not charged
// against the visitor's share of the deployment's allowance, which exists to
// share out a GitHub allowance for scanning.
func OGImage(w http.ResponseWriter, r *http.Request) {
	setHeaders(w)
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		fail(w, http.StatusMethodNotAllowed, "use GET")
		return
	}
	login := strings.TrimSpace(strings.TrimPrefix(r.URL.Query().Get("login"), "@"))
	if !ValidTarget(login) {
		fail(w, http.StatusBadRequest, "login must be a valid GitHub username")
		return
	}
	// v names the reading the card was drawn from, and it is read, not
	// ignored. Ignoring it meant every spelling of v was a separate address
	// that always missed the cache, and every miss fetched the account's whole
	// compressed report out of Postgres, inflated it, fetched the avatar from
	// GitHub and drew a PNG. Nothing counted those, so one address asking for
	// v=1, v=2, v=3 drove unbounded database egress and function time through
	// the most expensive read this package has.
	//
	// The cost of reading it: a crawler holding the address of a reading that
	// has since been replaced now gets a refusal rather than the current
	// card. The page's own tags always carry the current address, so a
	// crawler that re-reads the page recovers on its own.
	want, err := cardVersion(r.URL.Query().Get("v"))
	if err != nil {
		fail(w, http.StatusBadRequest, "v must be the id of a stored reading")
		return
	}
	card, _, ok := cardFor(r.Context(), login, want)
	if !ok {
		// No picture for an account nothing is published for. A 404 is what
		// the crawlers expect and what stops them caching an empty frame.
		fail(w, http.StatusNotFound, "no published reading of that account, so there is no card for it")
		return
	}
	blob, err := card.PNG()
	if err != nil {
		fail(w, http.StatusInternalServerError, "that card could not be drawn")
		return
	}
	w.Header().Set("Content-Type", "image/png")
	// The same windows the stored report is held for, and for the same
	// reason. A card does not change once its reading is named, but the page
	// behind it can be taken down, and taking a page down has to mean
	// something. storedRemove promises that a removed account's newest
	// reading outlives the removal by a minute fresh and ten more stale, and
	// says in as many words that this is why those numbers are minutes and
	// not hours. A day fresh with a week stale behind it, which is what this
	// route sent, broke that promise by two orders of magnitude: the card of
	// a page somebody had removed went on being served from the edge for a
	// week, and there is nothing here that purges it.
	cacheAs(w, freshFor(true, want))
	w.Header().Set("Content-Length", fmt.Sprint(len(blob)))
	if r.Method == http.MethodHead {
		return
	}
	_, _ = w.Write(blob)
}

// OGTags is the block of meta tags a page carries for one stored scan, or
// the empty string for an account this deployment holds nothing for.
//
// Everything in it is escaped. A display name is text the scanned account
// chose, and it is going into an attribute.
func OGTags(card ogcard.Card, version int64, ok bool, origin string, id int64) string {
	if !ok {
		return ""
	}
	who := "@" + card.Login
	if name := strings.TrimSpace(card.Name); name != "" {
		who = name + " (@" + card.Login + ")"
	}
	// No count of anything and no date: see the note on the card itself. A
	// description is unfurled into a chat beside the picture, so it reaches
	// exactly the people the picture does and is held to the same rule.
	//
	// The past tense is doing the work the date used to. "Had left" says the
	// card is a photograph without saying when it was taken, so a reader is
	// not told that this is the account as it stands now.
	said := "What this account had left in public on GitHub, when it was scanned."
	page := pageURL(origin, card.Login, id)
	img := cardURL(origin, card.Login, version)
	e := html.EscapeString
	var b strings.Builder
	for _, tag := range [][2]string{
		{"og:type", "profile"},
		{"og:site_name", "gosint"},
		{"og:title", who},
		{"og:description", said},
		{"og:url", page},
		{"og:image", img},
		{"og:image:width", fmt.Sprint(ogcard.Width)},
		{"og:image:height", fmt.Sprint(ogcard.Height)},
		{"og:image:alt", "A card for " + who},
		// Read by the platforms that decide whether to scrape a page again.
		{"og:updated_time", card.ScannedAt.UTC().Format(time.RFC3339)},
	} {
		fmt.Fprintf(&b, `<meta property=%q content=%q />`+"\n    ", e(tag[0]), e(tag[1]))
	}
	for _, tag := range [][2]string{
		{"twitter:card", "summary_large_image"},
		{"twitter:title", who},
		{"twitter:description", said},
		{"twitter:image", img},
	} {
		fmt.Fprintf(&b, `<meta name=%q content=%q />`+"\n    ", e(tag[0]), e(tag[1]))
	}
	return b.String()
}

// originOf works out the address this deployment answers on, for the
// absolute URLs the meta tags need. A relative one is not read by any of the
// crawlers that matter.
//
// The forwarded headers are believed only behind the platform's own proxy,
// which is the same rule the visitor throttle applies: anywhere else a
// client sets them, and a card would be fetched from wherever they said.
func originOf(r *http.Request) string {
	host := r.Host
	scheme := "https"
	if onPlatform() {
		if v := strings.TrimSpace(r.Header.Get("X-Forwarded-Host")); v != "" {
			host = v
		}
		if v := strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")); v != "" {
			scheme = v
		}
	} else if r.TLS == nil {
		scheme = "http"
	}
	if host == "" {
		return ""
	}
	return scheme + "://" + host
}

// Page serves the page at /{login}, with the meta tags for that account
// already in it.
//
// The HTML is handed in rather than read here, because the built page lives
// in the assets the web package embeds and this package is below it.
func Page(w http.ResponseWriter, r *http.Request, index []byte) {
	login, id := pageAddress(r)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	// Whether this page may be indexed is a decision the page itself makes
	// from what /api/stored says, and nothing is cached in between.
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")

	if !ValidTarget(login) {
		_, _ = w.Write(index)
		return
	}
	// The tags need a login, a name and a date. Reading the whole report
	// for them meant gunzipping and decoding megabytes of JSON, and
	// fetching the account's picture over the network, on every request to
	// every account page: the picture is never looked at here, because
	// what goes in a meta tag is the card's address and the card is drawn
	// at /api/og when something asks for it.
	card, version, ok := cardTagsFor(r.Context(), login, id)
	_, _ = w.Write(withOG(index, OGTags(card, version, ok, originOf(r), id)))
}

// pageAddress reads which account, and which of its readings, a request is
// for.
//
// From the query where the deployment's rewrite put it, and from the path
// otherwise, because the server this package shares with the command line
// rewrites nothing and hands the path through as it stands. Two sources and
// one rule: see loginPath in web, which is the same rule in the same words.
func pageAddress(r *http.Request) (login string, id int64) {
	q := r.URL.Query()
	login = strings.TrimSpace(strings.TrimPrefix(q.Get("login"), "@"))
	if raw := strings.TrimSpace(q.Get("id")); raw != "" {
		if n, err := strconv.ParseInt(raw, 10, 64); err == nil && n > 0 {
			id = n
		}
	}
	if login != "" {
		return login, id
	}
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	if len(parts) == 0 || len(parts) > 2 {
		return "", 0
	}
	login = parts[0]
	if len(parts) == 2 {
		n, err := strconv.ParseInt(parts[1], 10, 64)
		if err != nil || n <= 0 {
			// A second segment that is not a reading is not an address this
			// page serves, and must not fall back to the account's newest.
			return "", 0
		}
		id = n
	}
	return login, id
}

// withOG puts a block of tags into the page's head.
//
// It is a splice at the closing tag and not a template: the page is built by
// Vite and the only thing known about its head is that it has an end.
func withOG(index []byte, tags string) []byte {
	if tags == "" {
		return index
	}
	const head = "</head>"
	at := strings.Index(string(index), head)
	if at < 0 {
		return index
	}
	out := make([]byte, 0, len(index)+len(tags))
	out = append(out, index[:at]...)
	out = append(out, tags...)
	out = append(out, index[at:]...)
	return out
}
