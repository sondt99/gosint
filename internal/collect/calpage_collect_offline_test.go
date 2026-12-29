package collect

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/sondt99/gosint/internal/model"
)

// The other file holds this collector to reading one page correctly. This one
// holds it to the decisions it makes around those pages: which years it asks
// about at all, what it does with a year the page will not serve, and what it
// refuses to put in the report. Coverage said those decisions had never been
// run: Collect, year and Name were at 0%, so every rule written into them was
// a comment and nothing more.

const calPath = "/users/target/contributions"

// servePageFor answers one year's request with a page carrying the days given.
func servePageFor(gh *fakeGitHub, year int, cells ...string) {
	gh.web(calPath).where("from", fmt.Sprintf("%d-01-01", year)).reply(http.StatusOK, page(cells...))
}

// yearsAsked is the from year of every contributions request made, in order.
func yearsAsked(gh *fakeGitHub) []string {
	var out []string
	for _, r := range gh.requestsTo(calPath) {
		out = append(out, strings.SplitN(r.param("from"), "-", 2)[0])
	}
	return out
}

func calendarOf(report model.Report) map[string]int {
	out := make(map[string]int, len(report.Calendar))
	for _, d := range report.Calendar {
		out[d.Date] = d.Count
	}
	return out
}

// The contributions collector reads the calendar from GraphQL as part of work
// it is doing anyway. Reading it again from a page would be a second answer to
// a question already answered, and the two could disagree. The cheapest way to
// prove it is not asked is that no request is made at all.
func TestACalendarAlreadyReadIsNotReadAgainFromThePage(t *testing.T) {
	gh := newFakeGitHub(t)
	task := NewTask(tokenClient(t, gh), "target", DefaultOptions())
	task.SetCalendar([]model.CalendarDay{{Date: "2024-04-12", Count: 54}})

	if err := runCollector(task, Calendar{}); err != nil {
		t.Fatalf("Collect: %v", err)
	}
	if got := gh.requestsTo(calPath); len(got) != 0 {
		t.Errorf("the page was asked %d time(s) for a calendar the scan already had", len(got))
	}
	if got := calendarOf(task.Report()); len(got) != 1 || got["2024-04-12"] != 54 {
		t.Errorf("the calendar already read was changed: %v", got)
	}
}

// The page draws the whole of the year it was asked for, including the days of
// it that have not happened. A day in the future carrying no contributions is
// not a quiet day, it is a day nobody has had yet, and leaving it in pushes the
// calendar's last date past today.
func TestADayThatHasNotHappenedYetIsNotACalendarDay(t *testing.T) {
	now := time.Now().UTC()
	today := now.Format("2006-01-02")
	tomorrow := now.AddDate(0, 0, 1).Format("2006-01-02")
	if now.Month() == time.December && now.Day() == 31 {
		t.Skip("the next day is next year, which this year's page is not asked for")
	}

	gh := newFakeGitHub(t)
	servePageFor(gh, now.Year(),
		cell(0, today, "4 contributions on today."),
		cell(1, tomorrow, "No contributions on tomorrow."),
	)
	for y := now.Year() - calendarYears + 1; y < now.Year(); y++ {
		servePageFor(gh, y)
	}

	task := NewTask(tokenClient(t, gh), "target", DefaultOptions())
	if err := runCollector(task, Calendar{}); err != nil {
		t.Fatalf("Collect: %v", err)
	}
	got := calendarOf(task.Report())
	if _, ok := got[tomorrow]; ok {
		t.Errorf("%s has not happened yet and is in the calendar: %v", tomorrow, got)
	}
	if got[today] != 4 {
		t.Errorf("today = %d, want 4: %v", got[today], got)
	}
}

// A year the page will not serve is a hole in the record, and the reader is
// owed its name. The years that did come back must still be kept: one year
// failing is not the collector failing.
func TestAYearThePageWillNotServeIsNamedAndTheRestAreKept(t *testing.T) {
	now := time.Now().UTC()
	last := now.Year() - 1
	gh := newFakeGitHub(t)
	for y := now.Year() - calendarYears + 1; y <= now.Year(); y++ {
		if y == last {
			gh.web(calPath).where("from", fmt.Sprintf("%d-01-01", y)).reply(http.StatusInternalServerError, "Unicorn!")
			continue
		}
		servePageFor(gh, y, cell(0, fmt.Sprintf("%d-03-04", y), "7 contributions on March 4th."))
	}

	task := NewTask(tokenClient(t, gh), "target", DefaultOptions())
	if err := runCollector(task, Calendar{}); err != nil {
		t.Fatalf("Collect: %v", err)
	}
	report := task.Report()
	if !hasWarning(report, "calendar", fmt.Sprintf("%d", last)) {
		t.Errorf("the year that failed must be named, got %v", report.Warnings)
	}
	got := calendarOf(report)
	if got[fmt.Sprintf("%d-03-04", now.Year())] != 7 {
		t.Errorf("a year that did come back was dropped with the one that did not: %v", got)
	}
	if _, ok := got[fmt.Sprintf("%d-03-04", last)]; ok {
		t.Errorf("a day was invented for the year that failed: %v", got)
	}
}

// With no year readable there is no calendar, and the report says so rather
// than leaving an empty section to speak for itself.
func TestNoYearReadLeavesNoCalendarAndSaysWhy(t *testing.T) {
	gh := newFakeGitHub(t)
	gh.web(calPath).reply(http.StatusNotFound, "no")

	task := NewTask(tokenClient(t, gh), "target", DefaultOptions())
	if err := runCollector(task, Calendar{}); err != nil {
		t.Fatalf("Collect must not fail the scan over a page it could not read: %v", err)
	}
	report := task.Report()
	if len(report.Calendar) != 0 {
		t.Errorf("a calendar was published from nothing: %v", report.Calendar)
	}
	if !hasWarning(report, "calendar", "no day by day record") {
		t.Errorf("the report must say it has no day by day record, got %v", report.Warnings)
	}
}

// An account cannot have contributed before it existed, and asking about those
// years is requests spent to be told nothing.
func TestYearsBeforeTheAccountExistedAreNotAskedFor(t *testing.T) {
	now := time.Now().UTC()
	born := now.Year() - 1
	gh := newFakeGitHub(t)
	for y := born; y <= now.Year(); y++ {
		servePageFor(gh, y, cell(0, fmt.Sprintf("%d-05-06", y), "2 contributions on May 6th."))
	}

	task := NewTask(tokenClient(t, gh), "target", DefaultOptions())
	task.SetProfile(model.Profile{CreatedAt: time.Date(born, time.June, 1, 0, 0, 0, 0, time.UTC)})
	if err := runCollector(task, Calendar{}); err != nil {
		t.Fatalf("Collect: %v", err)
	}

	asked := yearsAsked(gh)
	want := []string{fmt.Sprintf("%d", born), fmt.Sprintf("%d", now.Year())}
	if strings.Join(asked, ",") != strings.Join(want, ",") {
		t.Errorf("asked about %v, want only %v: the years before the account existed cost a request each", asked, want)
	}
}

// The name is what every warning and every line of progress output calls this
// collector, and the report's own sections are keyed on it.
func TestTheCalendarCollectorIsNamedForTheSectionItFills(t *testing.T) {
	if got := (Calendar{}).Name(); got != "calendar" {
		t.Errorf("Name() = %q, want %q", got, "calendar")
	}
}

// TestThePageCalendarGetsTheSameSummaryAsGraphQL. The longest run, the
// longest quiet run, the busiest day and the weekend share came from
// calendarReport, and the page path wrote the days straight into the report
// instead. So the summary existed only on the GraphQL path, which is the
// path this collector exists because an anonymous scan does not have it:
// the reader who most needed it was the one who never got it.
func TestThePageCalendarGetsTheSameSummaryAsGraphQL(t *testing.T) {
	gh := newFakeGitHub(t)
	year := time.Now().UTC().Year()
	var cells []string
	// Five days running, then a quiet stretch, then one more day.
	for i := 1; i <= 5; i++ {
		cells = append(cells, cell(i, fmt.Sprintf("%d-01-%02d", year, i), "3 contributions."))
	}
	for i := 6; i <= 9; i++ {
		cells = append(cells, cell(i, fmt.Sprintf("%d-01-%02d", year, i), "No contributions."))
	}
	cells = append(cells, cell(10, fmt.Sprintf("%d-01-10", year), "9 contributions."))
	// Every year the collector walks, so no request goes unanswered. Only
	// this one carries days.
	for y := year - calendarYears + 1; y < year; y++ {
		servePageFor(gh, y)
	}
	servePageFor(gh, year, cells...)

	task := NewTask(tokenClient(t, gh), "target", DefaultOptions())
	if err := runCollector(task, Calendar{}); err != nil {
		t.Fatalf("Collect: %v", err)
	}
	report := task.Report()

	if len(report.Calendar) == 0 {
		t.Fatal("no calendar was written")
	}
	for _, label := range []string{
		"Days of contribution calendar",
		"Days with a contribution",
		"Longest run of consecutive days",
		"Longest quiet run",
		"Busiest single day",
	} {
		if _, ok := statOf(report, label); !ok {
			t.Errorf("%q is missing from a calendar read off the page", label)
		}
	}
	if s, _ := statOf(report, "Longest run of consecutive days"); s.Value != 5 {
		t.Errorf("longest run = %d, want 5", s.Value)
	}
	if s, _ := statOf(report, "Busiest single day"); s.Value != 9 {
		t.Errorf("busiest day = %d, want 9", s.Value)
	}
}

// TestTheCollectorRefusesAYearOfMeasuredZeros runs the control through the
// collector rather than restating it. A page whose day cells are found and
// whose tooltips are not produces a full year of zeros, and the year must
// come back named as one that could not be read, with no zeros written for
// it: a chart of measured silence for an account that was busy is the
// failure this whole tool is built to avoid.
func TestTheCollectorRefusesAYearOfMeasuredZeros(t *testing.T) {
	now := time.Now().UTC()
	year := now.Year()
	gh := newFakeGitHub(t)
	var broken []string
	for i := 0; i < 40; i++ {
		broken = append(broken, cellNoTip(i, fmt.Sprintf("%d-01-%02d", year, i%28+1)))
	}
	// The newest year is unreadable; an earlier one reads fine, so the
	// collector itself is working.
	for y := year - calendarYears + 1; y < year-1; y++ {
		servePageFor(gh, y)
	}
	servePageFor(gh, year-1, cell(0, fmt.Sprintf("%d-03-04", year-1), "7 contributions on March 4th."))
	servePageFor(gh, year, broken...)

	task := NewTask(tokenClient(t, gh), "target", DefaultOptions())
	if err := runCollector(task, Calendar{}); err != nil {
		t.Fatalf("Collect: %v", err)
	}
	report := task.Report()

	if !hasWarning(report, "calendar", fmt.Sprintf("%d", year)) {
		t.Errorf("the unreadable year is not named: %v", report.Warnings)
	}
	got := calendarOf(report)
	for date := range got {
		if strings.HasPrefix(date, fmt.Sprintf("%d-", year)) {
			t.Errorf("a day of the unreadable year was written: %s = %d", date, got[date])
			break
		}
	}
	// And the year that did read is still there.
	if got[fmt.Sprintf("%d-03-04", year-1)] != 7 {
		t.Errorf("the readable year was lost with the unreadable one: %v", got)
	}
}

// TestAPageOfUnreadableCountsIsNotAYearOfSilence: the control that refuses a
// page whose markup has moved is the only thing standing between a reworded
// tooltip and a chart of measured silence for an account that committed
// daily. It is the tokenless path, which is the one this collector exists for.
func TestAPageOfUnreadableCountsIsNotAYearOfSilence(t *testing.T) {
	now := time.Now().UTC().Year()
	gh := newFakeGitHub(t)
	for year := now - calendarYears + 1; year <= now; year++ {
		var cells []string
		for i := 0; i < 40; i++ {
			cells = append(cells, cell(i, fmt.Sprintf("%d-%02d-%02d", year, 1+i/28, 1+i%28),
				fmt.Sprintf("Contributions on day %d: 7", i)))
		}
		servePageFor(gh, year, cells...)
	}
	task := NewTask(anonymousClient(t, gh), "target", DefaultOptions())
	task.SetProfile(model.Profile{CreatedAt: time.Date(now-3, time.June, 1, 0, 0, 0, 0, time.UTC)})
	if err := runCollector(task, Calendar{}); err != nil {
		t.Fatalf("Collect: %v", err)
	}
	report := task.Report()

	for date, n := range calendarOf(report) {
		if n == 0 {
			t.Fatalf("%s was published as a measured zero off a tooltip nobody could read", date)
		}
	}
	if report.Gaps() == 0 {
		t.Error("every count on every page was unreadable and the report records no gap")
	}
}

// TestThePageCapIsAGapAndNotANote: Task.Warn's own contract names "capped"
// among the things it is for, and Task.Note says in as many words that
// anything the section should hold and may be missing is a Warn, not a Note.
// The page calendar stops at calendarYears, and the sentence it filed said so
// itself, as a note.
//
// Filed that way, a twelve year old account read for five years was counted
// in neither the gap count nor the heading listing what could not be read.
// The GraphQL side caps the same way and warns.
func TestThePageCapIsAGapAndNotANote(t *testing.T) {
	now := time.Now().UTC().Year()
	gh := newFakeGitHub(t)
	for year := now - calendarYears + 1; year <= now; year++ {
		servePageFor(gh, year, cell(0, fmt.Sprintf("%d-03-04", year), "5 contributions on March 4th."))
	}
	task := NewTask(anonymousClient(t, gh), "target", DefaultOptions())
	task.SetProfile(model.Profile{CreatedAt: time.Date(now-12, time.January, 1, 0, 0, 0, 0, time.UTC)})
	if err := runCollector(task, Calendar{}); err != nil {
		t.Fatalf("Collect: %v", err)
	}
	if report := task.Report(); !hasGap(report, "calendar", "and no earlier year") {
		t.Errorf("a calendar capped at five years of twelve is not recorded as a gap: %v", report.Warnings)
	}
}

// TestDaysDrawnWithNoReadableCountAreCounted: the control refuses a page only
// when three quarters of its days cannot be read, which is right: it is there
// to catch markup that moved, not a handful of odd cells. Below that line the
// page is used, and the days that could not be read are simply absent from
// the chart.
//
// How many there were was handed to calendarReport as a literal nought on
// this path, so the gap that names unread days could never fire from a page
// read. A quarter of a year could be missing from the calendar with the
// report saying nothing at all.
func TestDaysDrawnWithNoReadableCountAreCounted(t *testing.T) {
	now := time.Now().UTC().Year()
	gh := newFakeGitHub(t)
	for year := now - calendarYears + 1; year <= now; year++ {
		var cells []string
		for i := 0; i < 40; i++ {
			date := fmt.Sprintf("%d-%02d-%02d", year, 1+i/28, 1+i%28)
			// Ten of the forty carry a tooltip whose number cannot be read,
			// which leaves the control well satisfied: thirty readable days
			// is more than a quarter of forty.
			if i < 10 {
				cells = append(cells, cell(i, date, fmt.Sprintf("Contributions on day %d: 7", i)))
				continue
			}
			cells = append(cells, cell(i, date, "7 contributions on that day."))
		}
		servePageFor(gh, year, cells...)
	}
	task := NewTask(anonymousClient(t, gh), "target", DefaultOptions())
	task.SetProfile(model.Profile{CreatedAt: time.Date(now-3, time.June, 1, 0, 0, 0, 0, time.UTC)})
	if err := runCollector(task, Calendar{}); err != nil {
		t.Fatalf("Collect: %v", err)
	}
	report := task.Report()

	// The readable days are there, so the page was used.
	if len(report.Calendar) == 0 {
		t.Fatal("a page the control accepted produced no days at all")
	}
	if !hasGap(report, "calendar", "could not be read") {
		t.Errorf("days were drawn that nobody could read a count from, and no gap names them: %v", report.Warnings)
	}
}
