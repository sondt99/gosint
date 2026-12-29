package collect

import (
	"net/http"
	"strings"
	"testing"

	"github.com/sondt99/gosint/internal/model"
)

// An address goes into a GitHub code search query whole, between quotes. The
// report it comes from is not always one this process built: the hosted
// server is handed a report in a request body and seeds a scan with it, and
// its cleaning never looked at the addresses. An address carrying a quote
// closed the quote and the rest was read by GitHub as qualifiers, run on the
// deployment's own token, which turned the collector into an oracle for
// whether a string appears in somebody's private code.
func TestAnAddressThatIsNotOneNeverReachesASearchQuery(t *testing.T) {
	crafted := []string{
		`x" org:acme path:/ "`,
		`a@b.c" org:acme "`,
		`x" "`,
		`a@b.c org:acme`,
		`a@b.c AND secret`,
		"a@b.c\norg:acme",
		`"@acme"`,
		`a@b.c"`,
		`a@b`,
		`@b.c`,
		`not an address`,
		`a b@c.d`,
	}
	good := "real.person@example.com"

	task := NewTask(nil, "target", DefaultOptions())
	emails := []model.Email{{Address: good, Count: 9}}
	for _, c := range crafted {
		emails = append(emails, model.Email{Address: c, Count: 99})
	}
	task.SetEmails(emails)

	for _, addr := range codeAddresses(task) {
		if !plainAddress.MatchString(addr) {
			t.Errorf("codeAddresses returned %q, which is not the shape of an address", addr)
		}
		for _, bad := range []string{`"`, " ", "\n", "\t", ":"} {
			if strings.Contains(addr, bad) {
				t.Errorf("codeAddresses returned %q, which carries %q and would be read as a qualifier", addr, bad)
			}
		}
	}

	// The real address must survive: the guard has to refuse the crafted
	// ones without refusing the collector's whole reason to run. It is
	// ranked by count, and every crafted one claims a higher count, so a
	// guard that let any of them through would show up here too.
	got := codeAddresses(task)
	if len(got) != 1 || got[0] != good {
		t.Errorf("codeAddresses = %v, want only %q", got, good)
	}
}

// Begin writes a collector into the plan when it starts, not when it
// finishes, so "the repository collector is part of this scan" was being
// read as "the repository list was read". A repository list that could not
// be read then came out as the account owning no public repository, and as
// having no Python repository of its own: settled answers, both of them,
// standing in for a read that failed.
func TestAFailedRepositoryListIsNotAnAccountWithNoRepositories(t *testing.T) {
	gh := newFakeGitHub(t)
	task := NewTask(tokenClient(t, gh), "target", DefaultOptions())

	// Nothing has run: there is no list and nobody claims there is one.
	if planEmptyListWasRead(task, Repos{}.Name()) {
		t.Error("a scan that never ran the repository collector says its empty list was read")
	}

	// The collector began, which is all Begin records, and then failed.
	task.Begin(Repos{}.Name())
	if !planEmptyListWasRead(task, Repos{}.Name()) {
		t.Error("a collector that began and recorded nothing should still count as having read an empty list")
	}
	task.Warn(Repos{}.Name(), "collector failed: %v", http.ErrServerClosed)
	if planEmptyListWasRead(task, Repos{}.Name()) {
		t.Error("a repository list that could not be read was reported as a list that is genuinely empty")
	}

	// And the two collectors that asked the question get the same answer.
	if own := readOwnRepos(task); own.listed {
		t.Error("the footprint collector was told the repositories were listed")
	}
}

// A note is for a result that is complete as it stands and a gap is for one
// that is not, and the difference is what a reader is shown. The failure
// above would have been published as a note.
func TestAFailedReadIsAGapAndNotANote(t *testing.T) {
	task := NewTask(nil, "target", DefaultOptions())
	task.Warn("repos", "collector failed: nothing came back")
	task.Note("repos", "the account owns no public repository")

	report := task.Report()
	var gaps, notes int
	for _, w := range report.Warnings {
		if w.IsGap() {
			gaps++
		}
		if w.Kind == model.KindNote {
			notes++
		}
	}
	if gaps != 1 || notes != 1 {
		t.Fatalf("%d gap(s) and %d note(s), want one of each: %v", gaps, notes, report.Warnings)
	}
	if report.Gaps() != 1 {
		t.Errorf("Gaps() counted %d, want only the failure", report.Gaps())
	}
}
