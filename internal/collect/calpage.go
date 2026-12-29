package collect

import (
	"context"
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/sondt99/gosint/internal/model"
)

// Calendar reads the account's contribution calendar from the page GitHub
// serves it on, for the scans that cannot ask GraphQL for it.
//
// Why this exists. The day by day calendar rides on the contributions query,
// which is GraphQL, and GitHub gives a caller with no token a GraphQL
// allowance of zero. Every scan run from a deployment with no token of its
// own is such a caller, so on those deployments the calendar section was
// always the sentence saying it could not be read. Measured on the live
// deployment: ten accounts stored, zero with a single day of calendar
// between them. A section that is empty for everybody is a section that does
// not exist.
//
// GitHub also serves the same counts as a page, at
// /users/{login}/contributions, to anybody at all. It takes a from and a to,
// so a year is one request, and every day in it carries its own date and its
// own number. That is the same figure the GraphQL calendar returns, from the
// same place, and it costs no API allowance because it is not the API.
//
// What it is not. It does not replace the contributions collector, which
// reads which repositories were contributed to and how much, and which has
// no equivalent here. This fills the calendar and nothing else.
type Calendar struct{}

// Name identifies this collector in warnings and progress output.
func (Calendar) Name() string { return "calendar" }

const (
	// calendarSource is written into warnings so a reader of the report can
	// see where the days came from, which is not where they usually do.
	calendarSource = "GET https://github.com/users/{login}/contributions?from=&to="

	// calendarYears is how many years back the page is read.
	//
	// Each year is one request of about 220 KB, so this is the whole cost of
	// the collector: five requests and about a megabyte. Five years is what
	// a reader of a profile is looking at when they ask what somebody has
	// been doing, and an account's first year bounds it from the other side,
	// so a young account costs less rather than being asked about years it
	// did not exist in.
	calendarYears = 5

	// calendarMaxDay is the largest count a day is believed to carry. The
	// page is somebody else's HTML and the number is parsed out of it, so it
	// is bounded: a day of a hundred thousand contributions is a parse that
	// went wrong, not a person.
	calendarMaxDay = 10000

	// calendarPage caps what is read of one year's page. The pages measured
	// were 220 KB; this is room for them to grow several times over and a
	// refusal to read a response that is not one of them at all.
	calendarPage = 4 << 20
)

// calendarCell matches one day's cell: its date and the id its tooltip
// points at. Both attributes are on the same tag, in this order, in every
// page measured.
var calendarCell = regexp.MustCompile(`data-date="(\d{4}-\d{2}-\d{2})"[^>]*id="(contribution-day-component-\d+-\d+)"`)

// calendarTip matches one tooltip: the id it is for, and its text. The text
// begins with the count, or with "No" on a day with none.
var calendarTip = regexp.MustCompile(`<tool-tip[^>]*for="(contribution-day-component-\d+-\d+)"[^>]*>([^<]*)</tool-tip>`)

// Collect implements Collector.
func (c Calendar) Collect(ctx context.Context, t *Task) error {
	// The calendar is already there, which is every scan with a token: the
	// contributions collector read it from GraphQL as part of work it was
	// doing anyway. Reading it again from a page would be a second answer to
	// a question already answered, and the two could disagree.
	if len(t.SnapshotCalendar()) > 0 {
		return nil
	}
	login := strings.TrimSpace(t.Target)
	if login == "" {
		return nil
	}

	now := time.Now().UTC()
	today := now.Format("2006-01-02")
	first := now.Year() - calendarYears + 1
	// An account cannot have contributed before it existed, and asking about
	// those years would be requests spent to be told nothing.
	if p := t.Report().Profile; p != nil && !p.CreatedAt.IsZero() {
		if born := p.CreatedAt.UTC().Year(); born > first {
			first = born
		}
	}

	days := make(map[string]int)
	// bad is the day cells that were drawn and carried no count this build
	// could read. It used to be handed to calendarReport as a literal nought,
	// so the gap that names unread days could never fire on this path, and a
	// third of a year could be missing from the chart with nothing saying so.
	bad := 0
	var read, failed []string
	for year := first; year <= now.Year(); year++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		got, unread, err := c.year(ctx, t, login, year)
		if err != nil {
			failed = append(failed, strconv.Itoa(year))
			continue
		}
		bad += unread
		if len(got) == 0 {
			failed = append(failed, strconv.Itoa(year))
			continue
		}
		read = append(read, strconv.Itoa(year))
		for date, n := range got {
			// The page draws the whole of the year it was asked for,
			// including the days of it that have not happened. A day in the
			// future carrying no contributions is not a quiet day: it is a
			// day nobody has had yet, and leaving it in would push the
			// calendar's last date past today and make every run of quiet
			// days at the end of it longer than it was.
			if date > today {
				continue
			}
			days[date] = n
		}
	}

	if len(days) == 0 {
		t.Warn(c.Name(), "the contribution calendar could not be read from %s either, so this scan has no day by day record",
			calendarSource)
		return nil
	}
	// Through the same door the GraphQL calendar goes through, so a page
	// read gets the longest run, the longest quiet run, the busiest day and
	// the weekend share as well as the days. Those stats used to exist only
	// on the GraphQL path, which is the path this collector exists because
	// an anonymous scan does not have: the reader who most needed the
	// summary was the one who never got it.
	//
	// The missing years are reported below in this collector's own words,
	// which name the years, so none is handed over here.
	calendarReport(t, c.Name(), days, bad, nil)
	// Said plainly, because the reader is owed the difference. These are the
	// same counts GraphQL returns and they are bounded by what this
	// collector asked for, which is not the account's whole life.
	// A gap and not a note. The calendar is capped at calendarYears, and the
	// sentence itself says years are missing; Task.Note is for a result that
	// is complete as it stands, and Task.Warn's own contract names "capped".
	// Filed as a note, a twelve year old account read for five years was
	// counted in neither the gap count nor the comparison between two scans.
	// The GraphQL side caps the same way and warns.
	t.Warn(c.Name(), "the day by day calendar was read from the account's own contributions page (%s) rather than from GraphQL, "+
		"which this scan had no allowance for. It covers %s and no earlier year, so a quiet stretch before %s is a year nobody asked about",
		calendarSource, strings.Join(read, ", "), read[0])
	if len(failed) > 0 {
		t.Warn(c.Name(), "the contributions page did not return a calendar for %s, so those years are missing from the day by day record",
			strings.Join(failed, ", "))
	}
	return nil
}

// year reads one year of the page and returns the day counts in it, and how
// many of its day cells carried no count this build could read.
func (c Calendar) year(ctx context.Context, t *Task, login string, year int) (map[string]int, int, error) {
	page := fmt.Sprintf("https://github.com/users/%s/contributions?from=%d-01-01&to=%d-12-31",
		url.PathEscape(login), year, year)
	body, err := t.Client.GetRaw(ctx, page)
	if err != nil {
		return nil, 0, err
	}
	if len(body) > calendarPage {
		return nil, 0, fmt.Errorf("the contributions page for %d is %d bytes, which is not one", year, len(body))
	}
	got, cells, read := calendarFromPage(string(body), year)
	// A control, in the way the advisories collector runs one. The cells
	// and the tooltips are matched by two independent patterns, and the
	// count lives only in the tooltip. If that markup alone changes, every
	// lookup misses, every day reads as none, and a full year of zeros goes
	// into the report with nothing saying anything went wrong: a chart of
	// measured silence for an account that was busy. GitHub has moved this
	// text before, which is why there is a page parser here at all.
	//
	// Nothing was ever read wrongly here that a test could catch, because a
	// test carries the markup the parser was written for.
	//
	// read, and not merely "the tooltip element is still there". The control
	// used to count the element, while the count was read out of its text by
	// a second rule that answered none for anything it did not understand. So
	// a reworded tooltip, "Contributions on April 12: 54", passed the control
	// on every day and published a year of measured zeros anyway.
	if cells > 0 && read*4 < cells {
		return nil, 0, fmt.Errorf("the contributions page for %d drew %d days and only %d of them carried a readable count, so its markup has changed and the counts on it cannot be read", year, cells, read)
	}
	return got, cells - read, nil
}

// calendarFromPage reads the day counts out of one contributions page.
//
// Everything it returns is checked rather than trusted: the date has to be a
// date and has to fall in the year that was asked for, and the count has to
// be a number inside calendarMaxDay. This is somebody else's HTML, and the
// only thing worse than failing to read it would be reading it wrongly and
// drawing a chart of the result.
// It also returns how many day cells of the asked for year were found and
// how many of those had a tooltip to read a count from. The caller compares
// the two: a day with no tooltip counts as none, so a change to the tooltip
// markup alone would otherwise publish a year of measured zeros.
func calendarFromPage(page string, year int) (out map[string]int, cells, read int) {
	tips := make(map[string]string)
	for _, m := range calendarTip.FindAllStringSubmatch(page, -1) {
		tips[m[1]] = m[2]
	}
	out = make(map[string]int)
	for _, m := range calendarCell.FindAllStringSubmatch(page, -1) {
		date, id := m[1], m[2]
		if !calendarDate(date) || !strings.HasPrefix(date, strconv.Itoa(year)+"-") {
			continue
		}
		cells++
		n, ok := calendarCount(tips[id])
		if !ok {
			// Not a measured zero. The day is left out of the map entirely,
			// so it is a day nobody read rather than a day with nothing on
			// it, and the caller counts how many there were.
			continue
		}
		read++
		out[date] = n
	}
	return out, cells, read
}

// calendarCount reads the number a tooltip opens with, and says whether it
// read one at all.
//
// "54 contributions on April 12th." is a readable fifty four. "No
// contributions on December 14th." is a readable none. Anything else is not a
// count this build can read, and the second return value is the whole point
// of the function: it used to answer none for both of the last two cases, so
// a tooltip that still existed but no longer opened with its number was read
// as a measured zero, on every day of every year.
func calendarCount(tip string) (int, bool) {
	tip = strings.TrimSpace(tip)
	if tip == "" {
		return 0, false
	}
	end := 0
	for end < len(tip) && tip[end] >= '0' && tip[end] <= '9' {
		end++
	}
	if end > 0 {
		n, err := strconv.Atoi(tip[:end])
		// A number past the ceiling is not a busy day, it is a sign that
		// something other than a count was read.
		if err != nil || n < 0 || n > calendarMaxDay {
			return 0, false
		}
		return n, true
	}
	// The wording GitHub uses for a day with nothing on it. It is the one
	// tooltip that carries no digits and still states a count.
	if strings.HasPrefix(strings.ToLower(tip), "no contribution") {
		return 0, true
	}
	return 0, false
}

// calendarYearsIn lists the years a set of days covers, newest first. It is
// here rather than in the page reader so that the one place that knows what
// a day looks like is calendarDate.
func calendarYearsIn(days []model.CalendarDay) []string {
	seen := make(map[string]struct{})
	var out []string
	for _, d := range days {
		if len(d.Date) < 4 {
			continue
		}
		y := d.Date[:4]
		if _, ok := seen[y]; ok {
			continue
		}
		seen[y] = struct{}{}
		out = append(out, y)
	}
	sort.Sort(sort.Reverse(sort.StringSlice(out)))
	return out
}
