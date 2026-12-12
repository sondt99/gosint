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
// What the card says is deliberately little: the account, its name, when it
// was scanned and how many gaps the scan recorded. A card is read in a second
// at the size of a postage stamp, and a card that tried to summarise a
// dossier would say nothing legibly. The gaps are on it because a reader who
// opens the page is owed the same warning as a reader who does not.
package ogcard

import (
	"bytes"
	_ "embed"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"math"
	"strings"
	"time"

	"golang.org/x/image/font"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/font/sfnt"
	"golang.org/x/image/math/fixed"
)

//go:embed plex-400.ttf
var plexRegular []byte

//go:embed plex-600.ttf
var plexSemibold []byte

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
	rule      = color.RGBA{0x32, 0x38, 0x45, 0xff}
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
	// ScannedAt is when the scan finished. A zero time leaves the line off.
	ScannedAt time.Time
	// Gaps is how many parts of the scan fell short.
	Gaps int
	// Repos and Commits are the two counts worth a glance. Negative leaves
	// the pair off, which is how a card for a scan that read neither avoids
	// claiming it found nothing.
	Repos, Commits int
}

// faces holds the two sizes of the two weights the card uses. Building a face
// is parsing work, so they are built once per process and shared: a crawler
// fetching a card is on a cold serverless instance often enough that this is
// most of the time the drawing takes.
type faces struct {
	login, name, line, small font.Face
}

var built *faces

func load() (*faces, error) {
	if built != nil {
		return built, nil
	}
	reg, err := sfnt.Parse(plexRegular)
	if err != nil {
		return nil, fmt.Errorf("ogcard: the regular face could not be read: %w", err)
	}
	semi, err := sfnt.Parse(plexSemibold)
	if err != nil {
		return nil, fmt.Errorf("ogcard: the semibold face could not be read: %w", err)
	}
	face := func(f *sfnt.Font, size float64) (font.Face, error) {
		return opentype.NewFace(f, &opentype.FaceOptions{Size: size, DPI: 72, Hinting: font.HintingFull})
	}
	out := &faces{}
	if out.login, err = face(semi, 86); err != nil {
		return nil, err
	}
	if out.name, err = face(reg, 36); err != nil {
		return nil, err
	}
	if out.line, err = face(reg, 30); err != nil {
		return nil, err
	}
	if out.small, err = face(semi, 26); err != nil {
		return nil, err
	}
	built = out
	return out, nil
}

// PNG draws the card and encodes it.
func (c Card) PNG() ([]byte, error) {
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
	avatarAt := image.Point{X: left, Y: 150}
	const avatarSize = 160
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
	at := fixed.P(textLeft, 268)
	at = drawText(img, f.login, inkFaint, at, "@")
	drawText(img, f.login, ink, at, fit(f.login, c.Login, room-font.MeasureString(f.login, "@").Round()))

	y := 330
	if name := strings.TrimSpace(c.Name); name != "" {
		drawText(img, f.name, inkSoft, fixed.P(textLeft, y), fit(f.name, name, room))
		y += 54
	}

	// The scan's own date, because a card is a photograph of a photograph
	// and a reader who takes it for the present is being misled twice.
	if !c.ScannedAt.IsZero() {
		drawText(img, f.line, inkFaint, fixed.P(textLeft, y),
			"Scanned "+c.ScannedAt.UTC().Format("02 Jan 2006, 15:04")+" UTC")
	}

	// The counts, and the gaps beside them, along the bottom.
	drawRow(img, f, c)

	// The tool's name, bottom right, small.
	w := font.MeasureString(f.small, "gosint")
	drawText(img, f.small, inkFaint, fixed.P(Width-92-w.Round(), Height-60), "gosint")

	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, fmt.Errorf("ogcard: the card could not be encoded: %w", err)
	}
	return buf.Bytes(), nil
}

// drawRow writes the counts along the bottom, above a rule.
func (c Card) rowText() []string {
	var out []string
	if c.Repos >= 0 {
		out = append(out, plural(c.Repos, "repository", "repositories"))
	}
	if c.Commits >= 0 {
		out = append(out, plural(c.Commits, "commit", "commits"))
	}
	if c.Gaps > 0 {
		out = append(out, plural(c.Gaps, "recorded gap", "recorded gaps"))
	}
	return out
}

func drawRow(img *image.RGBA, f *faces, c Card) {
	parts := c.rowText()
	if len(parts) == 0 {
		return
	}
	const y = Height - 110
	draw.Draw(img, image.Rect(92, y-46, Width-92, y-45), &image.Uniform{rule}, image.Point{}, draw.Src)
	at := fixed.P(92, y)
	for i, part := range parts {
		if i > 0 {
			at = drawText(img, f.line, inkFaint, at, "  ·  ")
		}
		at = drawText(img, f.line, inkSoft, at, part)
	}
}

func plural(n int, one, many string) string {
	if n == 1 {
		return fmt.Sprintf("1 %s", one)
	}
	return fmt.Sprintf("%s %s", commas(n), many)
}

// commas groups thousands the way the page does, so a number on the card and
// the same number on the page are written alike.
func commas(n int) string {
	s := fmt.Sprintf("%d", n)
	if n < 0 {
		return s
	}
	var b strings.Builder
	for i, r := range s {
		if i > 0 && (len(s)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(r)
	}
	return b.String()
}

// drawText writes a string and returns where the next one would start.
func drawText(dst *image.RGBA, face font.Face, c color.Color, at fixed.Point26_6, text string) fixed.Point26_6 {
	d := &font.Drawer{Dst: dst, Src: &image.Uniform{c}, Face: face, Dot: at}
	d.DrawString(text)
	return d.Dot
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
func fit(face font.Face, s string, width int) string {
	s = strings.TrimSpace(s)
	limit := fixed.I(width)
	if font.MeasureString(face, s) <= limit {
		return s
	}
	r := []rune(s)
	for n := len(r) - 1; n > 0; n-- {
		cut := strings.TrimSpace(string(r[:n])) + "…"
		if font.MeasureString(face, cut) <= limit {
			return cut
		}
	}
	return "…"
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
			c := src.At(sx, sy)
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
