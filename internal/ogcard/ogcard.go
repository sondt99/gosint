// Package ogcard draws the picture a link to a stored scan shows when it is
// pasted somewhere: a chat, a post, a message.
//
// Why this exists as Go that rasterises a PNG, which is not a small thing to
// own. Every platform that unfurls a link reads the page's meta tags with a
// crawler that does not run JavaScript and fetches one image by URL, and the
// ones that matter refuse SVG. So the picture cannot be the page's own
// rendering, cannot be built in the browser, and cannot be a vector. It has
// to be a raster image this server produces, which means drawing text, which
// means a font.
//
// The font is the page's own. The woff files the page already serves were
// unwrapped to the SFNT inside them and are embedded here, so the card is set
// in the same typeface a reader sees when they follow the link, and nothing
// was downloaded to make that true.
//
// They arrive as subsets and not as one file, because that is how a web font
// is shipped: the browser is handed latin, or vietnamese, or greek, and loads
// only the ones a page actually needs. A browser stitches those back together
// by itself, which is why the page was always right; this package has to do
// it by hand. So every subset is embedded and a rune is looked up in each in
// turn, and a line of text is drawn as a run per subset. The first version
// embedded latin alone and it was wrong the moment somebody with a Vietnamese
// name was scanned: the name came out with holes in it.
//
// A name holding a letter no subset has, which is most of the world's
// scripts, is left off the card rather than drawn with holes. An account's
// login is always there, so what remains is true and simply says less.
//
// What the card says is deliberately almost nothing: the account's own face
// and its own name. No count of repositories or commits, and not even the
// date the scan was read.
//
// That is a decision about people and not about design. A card is unfurled
// into a chat by the platform itself, so it is shown to everybody in the
// room whether or not any of them follows the link. A number of repositories
// or of commits is a finding about a person, and putting findings on a card
// publishes them to readers who never asked for them and never opened the
// page. The page is where the findings are, behind a deliberate click.
//
// The date went the same way. It is the one thing here that was about the
// report rather than about the person, and it was kept for a while on the
// grounds that without it a card reads as the account NOW. That is still
// true, and it is answered in the words beside the card instead: the
// description says what the account HAD left in public, so the card claims
// nothing about the present without putting a date on anybody.
package ogcard

import (
	"bytes"
	"embed"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"math"
	"strings"
	"sync"
	"time"

	"golang.org/x/image/font"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/font/sfnt"
	"golang.org/x/image/math/fixed"
)

//go:embed faces
var faceFiles embed.FS

// subsets names the pieces one weight of the typeface was shipped in, in the
// order a rune is looked for in them. Latin first because nearly every rune
// drawn is in it, and the rest after in no order that matters: the subsets do
// not overlap, so whichever holds a rune is the only one that does.
var subsets = []string{"latin", "latin-ext", "vietnamese", "greek", "cyrillic", "cyrillic-ext"}

// The card's size is the one every platform scales from: 1200 by 630 is the
// 1.91 to 1 that Open Graph asks for, and what Slack, Discord, Facebook and
// X all crop towards.
const (
	Width  = 1200
	Height = 630
)

// The page's own colours, dark theme, because a card is shown against a chat
// window more often than against paper and the dark one holds up on both.
var (
	paper     = color.RGBA{0x15, 0x17, 0x1c, 0xff}
	paperSoft = color.RGBA{0x1c, 0x1f, 0x26, 0xff}
	ink       = color.RGBA{0xe4, 0xe7, 0xec, 0xff}
	inkSoft   = color.RGBA{0x9a, 0xa2, 0xb1, 0xff}
	inkFaint  = color.RGBA{0x6d, 0x75, 0x85, 0xff}
	signal    = color.RGBA{0x8a, 0xa6, 0xff, 0xff}
)

// Card is what one picture says. Every field is something the stored scan
// already holds; nothing here is worked out from anything else.
type Card struct {
	// Login is the account, and is the only field that must be set.
	Login string
	// Name is the display name, empty when the account publishes none.
	Name string
	// Avatar is the account's picture, already decoded. Nil draws the ring
	// mark in its place rather than a hole.
	Avatar image.Image
	// ScannedAt is when the scan finished. It is NOT drawn: it is carried
	// only for og:updated_time, which no reader sees and which the platforms
	// use to decide whether a page is worth reading again.
	ScannedAt time.Time
}

// text is one weight at one size: the subsets of that weight, a face built
// from each, and the scratch buffer a rune is looked up through.
//
// This is the piece that replaces a bare font.Face everywhere, because a
// face can only draw the subset it came from and a name does not politely
// stay inside one.
type text struct {
	fonts []*sfnt.Font
	faces []font.Face
	buf   sfnt.Buffer
}

// faceFor is the subset that holds r, or nil when none of them does.
//
// GlyphIndex answers 0 with no error for a rune a font has no glyph for,
// which is the whole question being asked here: 0 is .notdef, the empty box
// that was being drawn before.
func (t *text) faceFor(r rune) font.Face {
	for i, f := range t.fonts {
		if g, err := f.GlyphIndex(&t.buf, r); err == nil && g != 0 {
			return t.faces[i]
		}
	}
	return nil
}

// run is a stretch of a string that one face can draw.
type run struct {
	face font.Face
	s    string
}

// split breaks a string into the longest runs each single face can draw, and
// reports whether every rune of it found a face. A rune none of them has is
// left out of the runs: callers that must not quietly change what a string
// says check whole before using them.
func (t *text) split(s string) (runs []run, whole bool) {
	whole = true
	for _, r := range s {
		f := t.faceFor(r)
		if f == nil {
			whole = false
			continue
		}
		if n := len(runs); n > 0 && runs[n-1].face == f {
			runs[n-1].s += string(r)
			continue
		}
		runs = append(runs, run{face: f, s: string(r)})
	}
	return runs, whole
}

// drawable reports whether this weight can draw every rune of s.
func (t *text) drawable(s string) bool {
	_, whole := t.split(s)
	return whole
}

// measure is how wide s is once drawn.
//
// Kerning across a run boundary is lost, because the pair straddles two
// fonts and neither knows the other. That is a fraction of a pixel at the
// one place in a string where the script changes, and it is only ever read
// to decide whether something fits.
func (t *text) measure(s string) fixed.Int26_6 {
	runs, _ := t.split(s)
	var w fixed.Int26_6
	for _, r := range runs {
		w += font.MeasureString(r.face, r.s)
	}
	return w
}

// draw writes a string and returns where the next one would start.
func (t *text) draw(dst *image.RGBA, c color.Color, at fixed.Point26_6, s string) fixed.Point26_6 {
	runs, _ := t.split(s)
	for _, r := range runs {
		d := &font.Drawer{Dst: dst, Src: &image.Uniform{c}, Face: r.face, Dot: at}
		d.DrawString(r.s)
		at = d.Dot
	}
	return at
}

// fit shortens a string until it is drawn inside the width given.
//
// Measured and not counted. Counting characters was the first attempt and it
// put "@a-very-long-account-" off the right edge of the card: a login may be
// thirty nine characters, the face is proportional, and "mmmmm" and "iiiii"
// are not the same width. So the face is asked, a rune at a time from the
// end, which costs nothing at this length and cannot be wrong.
//
// Runes and not bytes throughout: a display name is text somebody chose and
// is often not ASCII.
func (t *text) fit(s string, width int) string {
	s = strings.TrimSpace(s)
	limit := fixed.I(width)
	r := []rune(s)
	// The cap comes before the first measurement, and used to come after
	// it. measure splits the whole string into font runs and walks every
	// rune of it, so asking whether a hundred thousand rune name fits cost
	// more than everything the halving below does, and it was asked every
	// time. A string longer than this cannot fit a line whatever its
	// glyphs, which is what the cap means, so there is nothing to learn by
	// measuring it. PNG holds a package wide lock for the whole call, so
	// that measurement stalled every other card on the instance.
	if len(r) > maxFitRunes {
		r = r[:maxFitRunes]
	} else if t.measure(s) <= limit {
		return s
	}
	// Binary search, not a walk: width grows with length, so the longest
	// prefix that fits can be found in a handful of measurements instead of
	// one per rune.
	lo, hi := 0, len(r)
	for lo < hi {
		mid := (lo + hi + 1) / 2
		if t.measure(strings.TrimSpace(string(r[:mid]))+"…") <= limit {
			lo = mid
		} else {
			hi = mid - 1
		}
	}
	if lo == 0 {
		return "…"
	}
	return strings.TrimSpace(string(r[:lo])) + "…"
}

// maxFitRunes is more runes than any line of this card can hold at its
// smallest size, so cutting here changes no card that would have rendered.
const maxFitRunes = 256

// faces holds the sizes the card uses. Building one is parsing work across
// every subset, so they are built once per process and shared: a crawler
// fetching a card is on a cold serverless instance often enough that this is
// most of the time the drawing takes.
type faces struct {
	login, name, small *text
}

var (
	// mu guards both building the faces and drawing with them. Everything
	// inside a text is scratch space that the font package writes through
	// while it works, so two cards drawn at once would be two goroutines
	// sharing one buffer. Drawing a card is a few milliseconds and a card is
	// fetched once per link, so there is nothing here worth the complication
	// of a pool.
	mu    sync.Mutex
	built *faces
)

// family parses one weight: every subset of it, in the order they are tried.
func family(weight string) ([]*sfnt.Font, error) {
	out := make([]*sfnt.Font, 0, len(subsets))
	for _, sub := range subsets {
		name := "faces/plex-" + weight + "-" + sub + ".ttf"
		blob, err := faceFiles.ReadFile(name)
		if err != nil {
			return nil, fmt.Errorf("ogcard: %s is missing: %w", name, err)
		}
		f, err := sfnt.Parse(blob)
		if err != nil {
			return nil, fmt.Errorf("ogcard: %s could not be read: %w", name, err)
		}
		out = append(out, f)
	}
	return out, nil
}

func load() (*faces, error) {
	if built != nil {
		return built, nil
	}
	reg, err := family("400")
	if err != nil {
		return nil, err
	}
	semi, err := family("600")
	if err != nil {
		return nil, err
	}
	size := func(fonts []*sfnt.Font, points float64) (*text, error) {
		t := &text{fonts: fonts}
		for _, f := range fonts {
			face, err := opentype.NewFace(f, &opentype.FaceOptions{Size: points, DPI: 72, Hinting: font.HintingFull})
			if err != nil {
				return nil, fmt.Errorf("ogcard: a face at %gpt could not be built: %w", points, err)
			}
			t.faces = append(t.faces, face)
		}
		return t, nil
	}
	out := &faces{}
	if out.login, err = size(semi, 86); err != nil {
		return nil, err
	}
	if out.name, err = size(reg, 36); err != nil {
		return nil, err
	}
	if out.small, err = size(semi, 26); err != nil {
		return nil, err
	}
	built = out
	return out, nil
}

// PNG draws the card and encodes it.
func (c Card) PNG() ([]byte, error) {
	mu.Lock()
	defer mu.Unlock()
	f, err := load()
	if err != nil {
		return nil, err
	}
	img := image.NewRGBA(image.Rect(0, 0, Width, Height))
	draw.Draw(img, img.Bounds(), &image.Uniform{paper}, image.Point{}, draw.Src)

	// A band down the left in the signal colour, which is the one piece of
	// the page's furniture that survives being shrunk to a thumbnail.
	draw.Draw(img, image.Rect(0, 0, 14, Height), &image.Uniform{signal}, image.Point{}, draw.Src)

	const left = 92
	const avatarSize = 176
	// Centred down the card, now there is nothing along the bottom to
	// balance against.
	avatarAt := image.Point{X: left, Y: (Height - avatarSize) / 2}
	if c.Avatar != nil {
		drawAvatar(img, c.Avatar, avatarAt, avatarSize)
	} else {
		drawMark(img, avatarAt, avatarSize)
	}

	textLeft := left + avatarSize + 44
	// What is left of the card once the band, the avatar and the right hand
	// margin are taken out. Every line is fitted to this.
	room := Width - textLeft - left

	// The account, at the size the page gives it, with the @ in the faint
	// ink the page uses so the login itself is what the eye lands on.
	at := fixed.P(textLeft, 300)
	at = f.login.draw(img, inkFaint, at, "@")
	// Drawable, like the name below. draw drops a rune no subset holds, and
	// a login with runes removed is not a shorter login, it is a DIFFERENT
	// account: the same reasoning the name is guarded by. GitHub logins are
	// ASCII, so this only bites on stored data.
	login := f.login.fit(c.Login, room-f.login.measure("@").Round())
	if !f.login.drawable(login) {
		login = ""
	}
	f.login.draw(img, ink, at, login)

	// A name is drawn only when every letter of it can be. Half a name is
	// not a shorter name, it is a different one, and a name in a script
	// nothing here holds would come out as a row of empty boxes. Leaving it
	// off says less and says nothing untrue.
	if name := strings.TrimSpace(c.Name); name != "" && f.name.drawable(name) {
		f.name.draw(img, inkSoft, fixed.P(textLeft, 362), f.name.fit(name, room))
	}

	// The tool's name, bottom right, small.
	w := f.small.measure("gosint")
	f.small.draw(img, inkFaint, fixed.P(Width-92-w.Round(), Height-60), "gosint")

	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, fmt.Errorf("ogcard: the card could not be encoded: %w", err)
	}
	return buf.Bytes(), nil
}

// drawAvatar paints the account's picture as a circle.
//
// Scaled by sampling rather than by a resampling library: the source is a
// square image from GitHub at a size this asks for, so it is a small
// reduction, and one more dependency to round the corners of a 160 pixel
// circle is not worth carrying.
func drawAvatar(dst *image.RGBA, src image.Image, at image.Point, size int) {
	b := src.Bounds()
	if b.Dx() == 0 || b.Dy() == 0 {
		drawMark(dst, at, size)
		return
	}
	r := float64(size) / 2
	cx, cy := float64(at.X)+r, float64(at.Y)+r
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			px, py := float64(at.X+x)+0.5, float64(at.Y+y)+0.5
			d := math.Hypot(px-cx, py-cy)
			if d > r {
				continue
			}
			sx := b.Min.X + x*b.Dx()/size
			sy := b.Min.Y + y*b.Dy()/size
			// Over the paper, not onto it. An avatar can carry an alpha
			// channel, and writing the source colour straight in put its
			// transparency into the card: holes punched through the
			// background, with an opaque rim around them because only the
			// rim took the blend path below.
			c := over(src.At(sx, sy), paper)
			// The last pixel of the radius is blended with the background so
			// the circle does not come out with a staircase edge.
			if edge := r - d; edge < 1 {
				c = blend(c, paper, edge)
			}
			dst.Set(at.X+x, at.Y+y, c)
		}
	}
}

// drawMark paints the project's own ring where an avatar would go, for an
// account whose picture could not be read. It is the favicon's two shapes.
func drawMark(dst *image.RGBA, at image.Point, size int) {
	r := float64(size) / 2
	cx, cy := float64(at.X)+r, float64(at.Y)+r
	ring, bowl := r*0.86, r*0.34
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			px, py := float64(at.X+x)+0.5, float64(at.Y+y)+0.5
			dx, dy := px-cx, py-cy
			d := math.Hypot(dx, dy)
			// The ring, open at the lower right, and the bowl up and left of
			// the centre: the same shape as the icon.
			inRing := d < ring && d > ring-r*0.22 && !(dx > 0 && dy > 0 && math.Abs(dx-dy) < r*0.9)
			bx, by := px-(cx-r*0.1), py-(cy-r*0.1)
			inBowl := math.Hypot(bx, by) < bowl && math.Hypot(bx, by) > bowl-r*0.22
			if inRing || inBowl {
				dst.Set(at.X+x, at.Y+y, signal)
			} else if d < ring {
				dst.Set(at.X+x, at.Y+y, paperSoft)
			}
		}
	}
}

func blend(a, b color.Color, t float64) color.Color {
	if t < 0 {
		t = 0
	}
	ar, ag, ab, _ := a.RGBA()
	br, bg, bb, _ := b.RGBA()
	mix := func(x, y uint32) uint8 {
		return uint8((float64(x>>8)*t + float64(y>>8)*(1-t)))
	}
	return color.RGBA{mix(ar, br), mix(ag, bg), mix(ab, bb), 0xff}
}

// over composites src onto an opaque background, so a source pixel's own
// transparency shows the background through instead of being written into
// the card as a hole.
//
// RGBA() returns alpha premultiplied values, which is exactly the form the
// source-over operator wants.
func over(src, bg color.Color) color.Color {
	sr, sg, sb, sa := src.RGBA()
	if sa == 0xffff {
		return src
	}
	br, bg2, bb, _ := bg.RGBA()
	inv := 0xffff - sa
	mix := func(s, b uint32) uint8 { return uint8((s + b*inv/0xffff) >> 8) }
	return color.RGBA{mix(sr, br), mix(sg, bg2), mix(sb, bb), 0xff}
}
