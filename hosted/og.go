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
	"strings"
	"time"

	"github.com/sondt99/gosint/internal/ogcard"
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
func cardFor(ctx context.Context, login string) (ogcard.Card, bool) {
	s, err := storeFor(ctx)
	if err != nil {
		return ogcard.Card{}, false
	}
	ctx, cancel := context.WithTimeout(ctx, ogTimeout)
	defer cancel()
	info, report, err := s.Latest(ctx, login)
	if err != nil || report == nil {
		return ogcard.Card{}, false
	}
	card := ogcard.Card{
		Login:     info.Login,
		Name:      info.DisplayName,
		ScannedAt: info.FinishedAt,
		Gaps:      info.Gaps,
		Repos:     len(report.Repos),
		Commits:   len(report.Commits),
	}
	if report.Profile != nil {
		if report.Profile.Name != "" {
			card.Name = report.Profile.Name
		}
		card.Avatar = avatarOf(ctx, report.Profile.AvatarURL)
	}
	return card, true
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
	card, ok := cardFor(r.Context(), login)
	if !ok {
		// No picture for an account nothing is stored for. A 404 is what the
		// crawlers expect and what stops them caching an empty frame.
		fail(w, http.StatusNotFound, "nothing is stored for that account, so there is no card for it")
		return
	}
	blob, err := card.PNG()
	if err != nil {
		fail(w, http.StatusInternalServerError, "that card could not be drawn")
		return
	}
	w.Header().Set("Content-Type", "image/png")
	// A card changes only when the account is scanned again. The crawlers
	// fetch it once and cache it hard, so a short life at the edge is enough
	// to make a burst of shares cheap without serving a stale picture for
	// long.
	cacheAs(w, "public, max-age=300, stale-while-revalidate=3600")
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
func OGTags(card ogcard.Card, ok bool, origin string) string {
	if !ok {
		return ""
	}
	who := "@" + card.Login
	if name := strings.TrimSpace(card.Name); name != "" {
		who = name + " (@" + card.Login + ")"
	}
	said := "What this account has left in public on GitHub"
	if !card.ScannedAt.IsZero() {
		said = fmt.Sprintf("Scanned %s UTC. %d repositories, %d commits read.",
			card.ScannedAt.UTC().Format("02 Jan 2006, 15:04"), card.Repos, card.Commits)
	}
	page := origin + "/" + url.PathEscape(card.Login)
	img := origin + "/api/og?login=" + url.QueryEscape(card.Login)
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
	login := strings.TrimSpace(strings.TrimPrefix(r.URL.Query().Get("login"), "@"))
	if login == "" {
		login = strings.Trim(r.URL.Path, "/")
	}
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
	card, ok := cardFor(r.Context(), login)
	_, _ = w.Write(withOG(index, OGTags(card, ok, originOf(r))))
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
