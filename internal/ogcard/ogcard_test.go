package ogcard

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"strings"
	"testing"
	"time"

	"golang.org/x/image/font"
)

// A card is the one picture a link to a stored scan shows when it is pasted
// somewhere, so it has to be drawn from whatever a scan holds, including the
// parts that are missing, and it must never run off its own edges.

func TestACardIsAPNGOfTheSizeEveryPlatformCropsFrom(t *testing.T) {
	blob, err := Card{Login: "octocat"}.PNG()
	if err != nil {
		t.Fatalf("PNG: %v", err)
	}
	if !bytes.HasPrefix(blob, []byte("\x89PNG\r\n\x1a\n")) {
		t.Fatal("what came back is not a PNG")
	}
	img, err := png.Decode(bytes.NewReader(blob))
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if got := img.Bounds().Size(); got.X != Width || got.Y != Height {
		t.Errorf("size = %v, want %dx%d", got, Width, Height)
	}
}

// TestACardIsDrawnForWhateverTheScanHas. A scan with no display name, no
// date and nothing counted still has to produce a picture: a link that
// unfurls to a broken image is worse than one that does not unfurl.
func TestACardIsDrawnForWhateverTheScanHas(t *testing.T) {
	for _, c := range []Card{
		{Login: "octocat"},
		{Login: "a"},
		{Login: strings.Repeat("a", 39)},
		{Login: "octocat", Name: strings.Repeat("name ", 40)},
		{Login: "octocat", Name: "Tên Có Dấu Tiếng Việt"},
		{Login: "octocat", ScannedAt: time.Now().UTC(), Repos: -1, Commits: -1},
		{Login: "octocat", Gaps: 1, Repos: 1, Commits: 1},
		{Login: "octocat", Repos: 1234567, Commits: 7654321},
	} {
		blob, err := c.PNG()
		if err != nil {
			t.Fatalf("PNG for %+v: %v", c, err)
		}
		if len(blob) == 0 {
			t.Fatalf("no bytes for %+v", c)
		}
	}
}

// TestNothingIsDrawnPastTheCardsEdge is the fault the first version had: the
// login was cut by counting characters, and a long one ran off the right
// hand side. A login may be thirty nine characters and the face is
// proportional, so the only sound answer is to measure.
func TestNothingIsDrawnPastTheCardsEdge(t *testing.T) {
	f, err := load()
	if err != nil {
		t.Fatal(err)
	}
	const room = 700
	for _, s := range []string{
		strings.Repeat("m", 39),
		strings.Repeat("W", 39),
		strings.Repeat("i", 39),
		"a-very-long-account-name-here",
		"Tên Có Dấu Rất Là Dài Và Còn Dài Hơn Nữa",
	} {
		got := fit(f.login, s, room)
		if w := font.MeasureString(f.login, got).Round(); w > room {
			t.Errorf("fit(%q) = %q, which is %d wide and the room is %d", s, got, w, room)
		}
	}
	// Something that already fits comes back untouched, ellipsis and all.
	if got := fit(f.login, "octocat", room); got != "octocat" {
		t.Errorf("a string that fits was changed to %q", got)
	}
	// And a width nothing fits in still returns something drawable.
	if got := fit(f.login, "octocat", 1); got != "…" {
		t.Errorf("fit into no room = %q, want the ellipsis alone", got)
	}
}

// TestTheCardIsDarkAndCarriesTheBand: the one piece of the page's furniture
// that survives being shrunk to a thumbnail.
func TestTheCardIsDarkAndCarriesTheBand(t *testing.T) {
	blob, err := Card{Login: "octocat"}.PNG()
	if err != nil {
		t.Fatal(err)
	}
	img, err := png.Decode(bytes.NewReader(blob))
	if err != nil {
		t.Fatal(err)
	}
	same := func(a color.Color, b color.RGBA) bool {
		r, g, bb, _ := a.RGBA()
		return uint8(r>>8) == b.R && uint8(g>>8) == b.G && uint8(bb>>8) == b.B
	}
	if !same(img.At(4, Height/2), signal) {
		t.Errorf("the left band is %v, want the signal colour", img.At(4, Height/2))
	}
	if !same(img.At(Width-4, 8), paper) {
		t.Errorf("the background is %v, want the dark paper", img.At(Width-4, 8))
	}
}

// TestAnAvatarThatIsNotOneDoesNotLeaveAHole: a picture GitHub served that
// decoded to nothing must leave the project's own mark, not a gap.
func TestAnAvatarThatIsNotOneDoesNotLeaveAHole(t *testing.T) {
	empty := image.NewRGBA(image.Rect(0, 0, 0, 0))
	blob, err := Card{Login: "octocat", Avatar: empty}.PNG()
	if err != nil {
		t.Fatalf("PNG: %v", err)
	}
	img, _ := png.Decode(bytes.NewReader(blob))
	// Somewhere in the avatar's square is the signal colour, which is the
	// mark; a hole would be the background throughout.
	found := false
	for y := 150; y < 310 && !found; y++ {
		for x := 92; x < 252; x++ {
			r, g, b, _ := img.At(x, y).RGBA()
			if uint8(r>>8) == signal.R && uint8(g>>8) == signal.G && uint8(b>>8) == signal.B {
				found = true
				break
			}
		}
	}
	if !found {
		t.Error("an avatar that decoded to nothing left no mark in its place")
	}
}

func TestCountsAreWrittenTheWayThePageWritesThem(t *testing.T) {
	for _, c := range []struct {
		n    int
		want string
	}{{0, "0"}, {7, "7"}, {999, "999"}, {1000, "1,000"}, {1234567, "1,234,567"}} {
		if got := commas(c.n); got != c.want {
			t.Errorf("commas(%d) = %q, want %q", c.n, got, c.want)
		}
	}
	if got := plural(1, "repository", "repositories"); got != "1 repository" {
		t.Errorf("one = %q", got)
	}
	if got := plural(0, "repository", "repositories"); got != "0 repositories" {
		t.Errorf("none = %q", got)
	}
}

// TestACountThatWasNotReadIsNotShownAsZero. A scan that read no commits and
// a scan that found none are different claims, and the card has room for
// neither explanation, so the first simply says nothing.
func TestACountThatWasNotReadIsNotShownAsZero(t *testing.T) {
	got := Card{Login: "octocat", Repos: -1, Commits: -1, Gaps: 0}.rowText()
	if len(got) != 0 {
		t.Errorf("rowText = %v, want nothing at all", got)
	}
	got = Card{Login: "octocat", Repos: 0, Commits: -1}.rowText()
	if len(got) != 1 || got[0] != "0 repositories" {
		t.Errorf("rowText = %v, want only the count that was read", got)
	}
}
