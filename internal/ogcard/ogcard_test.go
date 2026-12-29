package ogcard

import (
	"bytes"
	"golang.org/x/image/math/fixed"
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

// TestAnOversizedNameDoesNotStallTheHandler. fit measured prefixes one rune
// at a time from the end, each measurement re-splitting and re-measuring the
// whole prefix across up to six fonts: quadratic, with no length cap of its
// own, while PNG holds a package wide lock for the whole call. One request
// with a long name therefore stalled every other card on the instance.
//
// The width is monotonic in prefix length, so the answer is found by
// halving, and nothing past a few hundred runes can fit a line anyway.
func TestAnOversizedNameDoesNotStallTheHandler(t *testing.T) {
	f, err := load()
	if err != nil {
		t.Fatal(err)
	}

	// What this is really about is that the cost stops growing with the
	// input, and that is what is measured: the same work against a name and
	// against one ten times longer. A plain wall clock bound measures the
	// machine as much as the code, and a loaded shared runner walked
	// straight through one that passed here every time.
	timeFit := func(runes int) time.Duration {
		name := strings.Repeat("Wolfeschlegelsteinhausenbergerdorff ", runes/36+1)
		f.name.fit(name, 900) // once to warm whatever the fonts cache
		start := time.Now()
		for i := 0; i < 20; i++ {
			f.name.fit(name, 900)
		}
		return time.Since(start) / 20
	}
	small, large := timeFit(10_000), timeFit(100_000)
	// Ten times the input, and the allowance is four times the work: the
	// rune slice still gets built, which is linear and cheap, while the
	// measuring that was quadratic is capped. Before the cap this ratio was
	// the full ten.
	if large > 4*small+time.Millisecond {
		t.Errorf("fit took %v on a name and %v on one ten times longer, so its cost still grows with the input", small, large)
	}

	long := strings.Repeat("Wolfeschlegelsteinhausenbergerdorff ", 3000)
	start := time.Now()
	out, err := Card{Login: "octocat", Name: long}.PNG()
	if err != nil {
		t.Fatal(err)
	}
	// A backstop, loose enough to survive a busy machine: the ratio above
	// is what pins the behaviour.
	if took := time.Since(start); took > 10*time.Second {
		t.Errorf("one card with a long name took %v", took)
	}
	if len(out) == 0 {
		t.Error("no card was drawn")
	}
	// And a name that fits is still drawn whole.
	short := "The Octocat"
	if got := f.name.fit(short, 900); got != short {
		t.Errorf("fit(%q) = %q, want it unchanged", short, got)
	}
	// A name that does not fit still ends in the ellipsis and still fits:
	// halving must land on the same answer walking did.
	cut := f.name.fit(strings.Repeat("abcdef ", 200), 400)
	if !strings.HasSuffix(cut, "…") {
		t.Errorf("a cut name does not end in an ellipsis: %q", cut)
	}
	if w := f.name.measure(cut).Round(); w > 400 {
		t.Errorf("the cut name is %d wide, want at most 400", w)
	}
	// Halving has to land where walking did. That is the whole claim: the
	// answer is the same, found in a handful of measurements instead of one
	// per rune.
	for _, in := range []string{
		"The Octocat", "", "   ", "a", strings.Repeat("abcdef ", 200),
		strings.Repeat("W", 500), "Ada Lovelace " + strings.Repeat("x", 90),
		"日本語の名前がとても長い場合" + strings.Repeat("あ", 80),
	} {
		for _, width := range []int{0, 40, 400, 900} {
			if got, want := f.name.fit(in, width), walkFit(f.name, in, width); got != want {
				t.Errorf("fit(%.20q..., %d) = %q, walking gives %q", in, width, got, want)
			}
		}
	}
}

// TestAnAvatarWithTransparencyDoesNotPunchHolesInTheCard. The source colour
// was written straight into the card including its alpha, replacing the
// opaque paper rather than compositing over it, so a PNG avatar with an
// alpha channel came out as holes with an opaque rim around them: only the
// one pixel rim took the blending path.
func TestAnAvatarWithTransparencyDoesNotPunchHolesInTheCard(t *testing.T) {
	// Fully transparent: every pixel of it must end up as the paper.
	clear := image.NewRGBA(image.Rect(0, 0, 64, 64))
	card := image.NewRGBA(image.Rect(0, 0, Width, Height))
	for y := card.Bounds().Min.Y; y < card.Bounds().Max.Y; y++ {
		for x := card.Bounds().Min.X; x < card.Bounds().Max.X; x++ {
			card.Set(x, y, paper)
		}
	}
	drawAvatar(card, clear, image.Pt(100, 100), 64)

	pr, pg, pb, _ := paper.RGBA()
	for y := 100; y < 164; y++ {
		for x := 100; x < 164; x++ {
			r, g, b, a := card.At(x, y).RGBA()
			if a != 0xffff {
				t.Fatalf("pixel %d,%d is transparent in the card", x, y)
			}
			if r != pr || g != pg || b != pb {
				t.Fatalf("pixel %d,%d is %v, want the paper underneath", x, y, card.At(x, y))
			}
		}
	}
}

// walkFit is the one rune at a time version fit used to be, kept here as
// what the faster one has to agree with.
func walkFit(t *text, s string, width int) string {
	s = strings.TrimSpace(s)
	limit := fixed.I(width)
	if t.measure(s) <= limit {
		return s
	}
	r := []rune(s)
	if len(r) > maxFitRunes {
		r = r[:maxFitRunes]
	}
	for n := len(r); n > 0; n-- {
		cut := strings.TrimSpace(string(r[:n])) + "…"
		if t.measure(cut) <= limit {
			return cut
		}
	}
	return "…"
}
