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
