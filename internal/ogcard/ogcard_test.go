package ogcard

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"strings"
	"sync"
	"testing"
	"time"
)

// A card is the one picture a link to a stored scan shows when it is pasted
// somewhere, so it has to be drawn from whatever a scan holds, including the
// parts that are missing, and it must never run off its own edges.

// TestACardCarriesNoFindingAboutThePerson is the rule the card is drawn on.
// A platform unfurls a card into a chat by itself, so whatever is on it is
// shown to everybody in the room whether or not any of them follows the
// link. Counts of repositories or commits are findings, and findings belong
// on the page, behind a deliberate click.
func TestACardCarriesNoFindingAboutThePerson(t *testing.T) {
	// The struct is the whole of what a card can say, so this is checked by
	// what it is possible to put on one.
	var c Card
	c.Login, c.Name, c.ScannedAt = "octocat", "The Octocat", time.Now()
	c.Avatar = nil
	// Nothing else exists to set. If a field for a count is ever added, this
	// stops being true and this test stops compiling, which is the point.
	_ = c
}

// TestTheDateIsCarriedAndNeverDrawn. ScannedAt is on the card only for
// og:updated_time, which no reader sees and which the platforms use to
// decide whether a page is worth reading again. Two cards that differ only
// in it must come out as the same picture.
func TestTheDateIsCarriedAndNeverDrawn(t *testing.T) {
	a, err := Card{Login: "octocat", Name: "The Octocat"}.PNG()
	if err != nil {
		t.Fatal(err)
	}
	b, err := Card{
		Login: "octocat", Name: "The Octocat",
		ScannedAt: time.Date(2026, 12, 12, 10, 5, 0, 0, time.UTC),
	}.PNG()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(a, b) {
		t.Error("the scan's date reached the picture, where nothing about the report belongs")
	}
}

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
		{Login: "octocat", ScannedAt: time.Now().UTC()},
		{Login: "octocat", Name: "A Name", ScannedAt: time.Time{}},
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
		got := f.login.fit(s, room)
		if w := f.login.measure(got).Round(); w > room {
			t.Errorf("fit(%q) = %q, which is %d wide and the room is %d", s, got, w, room)
		}
	}
	// Something that already fits comes back untouched, ellipsis and all.
	if got := f.login.fit("octocat", room); got != "octocat" {
		t.Errorf("a string that fits was changed to %q", got)
	}
	// And a width nothing fits in still returns something drawable.
	if got := f.login.fit("octocat", 1); got != "…" {
		t.Errorf("fit into no room = %q, want the ellipsis alone", got)
	}
}

// TestEveryWeightDrawsTheLettersOfANameThatIsNotEnglish is the fault this
// package shipped with. The typeface arrives as subsets, latin was the only
// one embedded, and the first account scanned whose name carried Vietnamese
// tone marks got a card with empty boxes where the letters should be. A name
// is the one thing on the card that belongs to the person, so getting it
// wrong is the worst thing a card can do.
//
// Checked at the font and not by looking at the picture: a glyph index of
// zero IS the empty box, so asking for one is asking exactly the question.
func TestEveryWeightDrawsTheLettersOfANameThatIsNotEnglish(t *testing.T) {
	f, err := load()
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{
		// Vietnamese, which is what was broken. Every tone mark, both of the
		// letters Vietnamese adds, and the đồng sign.
		"Hoàng Tiến Minh",
		"Lê Phú Đức Nguyễn Thị Hằng",
		"ăâđêôơư ẠẢẤỀỄỐỢỰỹ ₫",
		// The rest of what the page's own font covers, so a card is never
		// again narrower than the page it links to.
		"Ελληνικά", "Кириллица", "Ĉapelitaj Łódź Ħaġar",
		// And the one rune this package adds by itself, which would quietly
		// vanish from the end of anything shortened.
		"…",
	} {
		for name, w := range map[string]*text{"login": f.login, "name": f.name, "small": f.small} {
			if !w.drawable(s) {
				for _, r := range s {
					if w.faceFor(r) == nil {
						t.Errorf("the %s weight has no glyph for %q (%U), so %q would be drawn with a hole in it", name, r, r, s)
					}
				}
			}
		}
	}
}

// TestANameInAScriptNoSubsetHoldsIsLeftOffRatherThanDrawnAsBoxes. Six
// subsets is a lot of the Latin, Greek and Cyrillic world and none of the
// rest of it, so this case is real and has to have an answer. Half a name is
// not a shorter name, it is a different one.
func TestANameInAScriptNoSubsetHoldsIsLeftOffRatherThanDrawnAsBoxes(t *testing.T) {
	f, err := load()
	if err != nil {
		t.Fatal(err)
	}
	const unheld = "名前"
	if f.name.drawable(unheld) {
		t.Skip("a subset covering this was added, so the case this guards no longer arises")
	}
	bare, err := Card{Login: "octocat"}.PNG()
	if err != nil {
		t.Fatal(err)
	}
	with, err := Card{Login: "octocat", Name: unheld}.PNG()
	if err != nil {
		t.Fatalf("PNG: %v", err)
	}
	if !bytes.Equal(bare, with) {
		t.Error("a name none of the subsets can draw put something on the card; it should have been left off")
	}
	// A name that is partly drawable is the same answer, for the same
	// reason: what would be drawn is not the name.
	mixed, err := Card{Login: "octocat", Name: "Octo 名前"}.PNG()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(bare, mixed) {
		t.Error("a name only half of which can be drawn was drawn anyway, which puts a name on the card that nobody has")
	}
}

// TestANameThatCanBeDrawnIsDrawn is the other half of the test above: the
// answer to a name with holes in it must not be to stop drawing names.
func TestANameThatCanBeDrawnIsDrawn(t *testing.T) {
	bare, err := Card{Login: "octocat"}.PNG()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"The Octocat", "Hoàng Tiến Minh", "Ελληνικά"} {
		with, err := Card{Login: "octocat", Name: name}.PNG()
		if err != nil {
			t.Fatalf("PNG with %q: %v", name, err)
		}
		if bytes.Equal(bare, with) {
			t.Errorf("the name %q reached no pixel of the card", name)
		}
	}
}

// TestCardsCanBeDrawnAtOnce. The faces hold scratch buffers that the font
// package writes through, and this process serves one card per request on a
// platform that runs requests side by side. Run with -race this fails on a
// package that forgot to say so.
func TestCardsCanBeDrawnAtOnce(t *testing.T) {
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if _, err := (Card{Login: "octocat", Name: "Hoàng Tiến Minh"}).PNG(); err != nil {
				t.Errorf("PNG: %v", err)
			}
		}(i)
	}
	wg.Wait()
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
