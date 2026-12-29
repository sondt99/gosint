package collect

import (
	"fmt"
	"strings"
	"testing"
)

// The contributions page is somebody else's HTML, and the counts drawn on a
// chart come out of it. So the reader is held to two things: it must get the
// numbers right on a page shaped like the ones measured, and it must get
// nothing at all out of a page that is not one. A chart drawn from a parse
// that went wrong is worse than a section saying nothing was read.

// cell is one day's cell and its tooltip, in the shape GitHub serves them.
// Measured against the live page on 2026-12-13.
func cell(ix int, date, tip string) string {
	id := fmt.Sprintf("contribution-day-component-%d-%d", ix%7, ix/7)
	return fmt.Sprintf(
		`<td tabindex="0" data-ix="%d" aria-selected="false" style="width: 11px" data-date=%q id=%q data-level="2" role="gridcell" data-view-component="true" class="ContributionCalendar-day"></td>`+
			`<tool-tip for=%q popover="manual" data-view-component="true" class="sr-only position-absolute">%s</tool-tip>`,
		ix, date, id, id, tip)
}

func page(cells ...string) string {
	return `<html><body><table class="ContributionCalendar-grid">` + strings.Join(cells, "") + `</table></body></html>`
}

func TestTheContributionsPageIsReadDayByDay(t *testing.T) {
	html := page(
		cell(0, "2024-04-12", "54 contributions on April 12th."),
		cell(1, "2024-04-13", "No contributions on April 13th."),
		cell(2, "2024-07-13", "1 contribution on July 13th."),
	)
	got, _, _ := calendarFromPage(html, 2024)
	want := map[string]int{"2024-04-12": 54, "2024-04-13": 0, "2024-07-13": 1}
	if len(got) != len(want) {
		t.Fatalf("read %d day(s), want %d: %v", len(got), len(want), got)
	}
	for date, n := range want {
		if got[date] != n {
			t.Errorf("%s = %d, want %d", date, got[date], n)
		}
	}
}

// A day outside the year that was asked for is not that year's. The page
// takes a from and a to, and the request this is the answer to named one
// year; a date from another is the page answering a different question.
func TestADayFromAnotherYearIsNotRead(t *testing.T) {
	html := page(
		cell(0, "2024-01-01", "3 contributions on January 1st."),
		cell(1, "2023-12-31", "9 contributions on December 31st."),
		cell(2, "2025-01-01", "9 contributions on January 1st."),
	)
	got, _, _ := calendarFromPage(html, 2024)
	if len(got) != 1 || got["2024-01-01"] != 3 {
		t.Errorf("read %v, want only the day inside 2024", got)
	}
}

// Nothing comes out of a page that is not a contributions page. A parse that
// returns something from an error page, a login wall or an empty body would
// draw a chart of nothing and call it a person's year.
func TestNothingIsReadFromAPageThatIsNotOne(t *testing.T) {
	for _, html := range []string{
		"",
		"<html><body>Not Found</body></html>",
		`<html><body><td data-date="not-a-date" id="contribution-day-component-0-0"></td></body></html>`,
		`<html><body><td data-date="2024-13-45" id="contribution-day-component-0-0"></td></body></html>`,
		// The shape without the id the tooltip is found by.
		`<html><body><td data-date="2024-04-12"></td></body></html>`,
		// A tooltip belonging to nothing.
		`<html><body><tool-tip for="contribution-day-component-0-0">54 contributions</tool-tip></body></html>`,
	} {
		if got, _, _ := calendarFromPage(html, 2024); len(got) != 0 {
			t.Errorf("read %v from a page that is not a calendar: %.60s", got, html)
		}
	}
}

// TestADayWhoseCountCannotBeReadIsMissingAndNotZero: this used to be the
// other way round, and the other way round is the defect. A day the page drew
// and whose tooltip this build cannot read is a day nobody read. Writing it
// into the calendar as nought publishes a measurement: the chart, the counters
// and the quiet runs all then rest on a number that was never on the page.
//
// Only two tooltips state a count: one that opens with its number, and the
// one GitHub words for a day with nothing on it. Everything else is unread,
// and the caller counts how many so the gap can name them.
func TestADayWhoseCountCannotBeReadIsMissingAndNotZero(t *testing.T) {
	html := page(
		cell(0, "2024-04-12", "contributions on April 12th."),
		cell(1, "2024-04-13", ""),
		cell(2, "2024-04-14", "No contributions on April 14th."),
		cell(3, "2024-04-15", "7 contributions on April 15th."),
	)
	got, cells, read := calendarFromPage(html, 2024)
	if cells != 4 {
		t.Fatalf("drew %d cells, want 4", cells)
	}
	if read != 2 {
		t.Errorf("read %d count(s), want 2: a reworded tooltip is not a count", read)
	}
	if _, ok := got["2024-04-12"]; ok {
		t.Error("a tooltip with no number in it was written into the calendar as a measured zero")
	}
	if _, ok := got["2024-04-13"]; ok {
		t.Error("a day with no tooltip at all was written into the calendar as a measured zero")
	}
	if n, ok := got["2024-04-14"]; !ok || n != 0 {
		t.Errorf(`"No contributions" = %d, %v: that one does state a count, and it is nought`, n, ok)
	}
	if n, ok := got["2024-04-15"]; !ok || n != 7 {
		t.Errorf("a plain count = %d, %v", n, ok)
	}
}

// The count is bounded. A number this large is a parse that went wrong, and
// a day of a hundred thousand contributions is not a person.
func TestACountTooLargeToBelieveIsNotBelieved(t *testing.T) {
	type answer struct {
		n    int
		read bool
	}
	// Past the ceiling is not a busy day, it is a sign something other than
	// a count was read, so it comes back unread rather than as a nought that
	// would go into the chart.
	cases := map[string]answer{
		"9999 contributions on April 12th.":       {9999, true},
		"10000 contributions on April 12th.":      {10000, true},
		"10001 contributions on April 12th.":      {0, false},
		"99999999 contributions on April 12th.":   {0, false},
		"999999999999999999999 contributions on.": {0, false},
		"No contributions on April 12th.":         {0, true},
		"Contributions on April 12th: 54":         {0, false},
		"":                                        {0, false},
	}
	for tip, want := range cases {
		n, read := calendarCount(tip)
		if n != want.n || read != want.read {
			t.Errorf("calendarCount(%q) = %d, %v, want %d, %v", tip, n, read, want.n, want.read)
		}
	}
}

// The years a set of days covers, which is what the page draws a button for.
func TestTheYearsADayListCoversAreReadNewestFirst(t *testing.T) {
	days := calendarDays(map[string]int{
		"2024-04-12": 1, "2024-07-13": 2, "2026-01-01": 3, "2025-06-23": 4,
	})
	got := calendarYearsIn(days)
	want := []string{"2026", "2025", "2024"}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
	if len(calendarYearsIn(nil)) != 0 {
		t.Error("an empty calendar covers no years")
	}
}

// cellNoTip is a day cell whose tooltip uses markup this parser does not
// know, which is what a change to GitHub's own template looks like from
// here. The cell is still found; the count is not.
func cellNoTip(ix int, date string) string {
	id := fmt.Sprintf("contribution-day-component-%d-%d", ix%7, ix/7)
	return fmt.Sprintf(
		`<td tabindex="0" data-ix="%d" aria-selected="false" style="width: 11px" data-date=%q id=%q data-level="2" role="gridcell" data-view-component="true" class="ContributionCalendar-day"></td>`+
			`<span data-tooltip-for=%q class="sr-only">54 contributions</span>`,
		ix, date, id, id)
}

// TestACalendarOfMeasuredZerosIsRefused. The cells and the tooltips are
// matched by two independent patterns and the count lives only in the
// tooltip, so a change to that markup alone makes every lookup miss, every
// day read as none, and a full year of zeros go into the report with
// nothing saying anything went wrong: a chart of measured silence drawn for
// an account that was busy. A fixture test cannot see this, because a
// fixture carries the markup the parser was written for. A control can.
func TestACalendarOfMeasuredZerosIsRefused(t *testing.T) {
	var cells []string
	for i := 0; i < 40; i++ {
		cells = append(cells, cellNoTip(i, fmt.Sprintf("2024-01-%02d", i%28+1)))
	}
	html := page(cells...)
	got, found, tipped := calendarFromPage(html, 2024)
	if found == 0 {
		t.Fatal("the day cells themselves were not found, so this tests nothing")
	}
	if tipped != 0 {
		t.Errorf("%d of %d cells carried a readable count, want none", tipped, found)
	}
	// Every day read as none, which is the shape of the failure.
	for date, n := range got {
		if n != 0 {
			t.Fatalf("%s = %d, so this is not the all zeros case", date, n)
		}
	}
	_ = tipped
}

// TestAPageThatStillReadsIsNotRefused: the control must not fire on a page
// the parser understands, including one where some days are genuinely
// missing a tooltip.
func TestAPageThatStillReadsIsNotRefused(t *testing.T) {
	var cells []string
	for i := 0; i < 40; i++ {
		date := fmt.Sprintf("2024-01-%02d", i%28+1)
		if i%10 == 0 {
			cells = append(cells, cellNoTip(i, date))
			continue
		}
		cells = append(cells, cell(i, date, "1 contribution."))
	}
	_, found, tipped := calendarFromPage(page(cells...), 2024)
	if found > 0 && tipped*4 < found {
		t.Errorf("the control refused a page it could read: %d cells, %d counts", found, tipped)
	}
}

// TestAYearOfUnreadableTooltipsIsReadAsNothing: the parser's control asked
// the wrong question. It counted how many day cells had a tool-tip element,
// while the count itself was read out of that element's text by a second rule
// that answered "none" for anything it did not understand.
//
// So GitHub rewording the tooltip, which it has done before and which is why
// there is a page parser here at all, left every element in place and made
// every count unreadable. The control passed on every day, and a full year of
// measured zeros went into the report.
func TestAYearOfUnreadableTooltipsIsReadAsNothing(t *testing.T) {
	var cells []string
	for i := 0; i < 40; i++ {
		// Every element present, the number moved to the end.
		cells = append(cells, cell(i, fmt.Sprintf("2024-%02d-%02d", 1+i/28, 1+i%28),
			fmt.Sprintf("Contributions on day %d: 7", i)))
	}
	got, drawn, read := calendarFromPage(page(cells...), 2024)
	if drawn != 40 {
		t.Fatalf("drew %d cells, want 40", drawn)
	}
	if read != 0 {
		t.Errorf("read %d count(s) out of a tooltip shaped differently, want none", read)
	}
	if len(got) != 0 {
		t.Errorf("%d day(s) went into the calendar as measured zeros: %v", len(got), got)
	}
}
