package collect

import (
	"strings"
	"testing"

	"github.com/sondt99/gosint/internal/model"
)

// TestAnonymousKeepsACollectorTurnedOff. Two kinds of option share one
// shape. "0 means no cap" asks for everything, and an anonymous scan gives
// it the anonymous ceiling. "0 turns the collector off" is an answer, and
// clamping it to a positive page budget ran a collector the caller had
// switched off, spending the allowance they were trying to save.
func TestAnonymousKeepsACollectorTurnedOff(t *testing.T) {
	var o Options
	o.CommitSearchPages = 0
	o.PRSearchPages = 0
	o.StarPages = 0
	o.MentionPages = 0
	o.DiscussionPages = 0
	o.IssuePages = 0
	o.RemovedLookups = 0
	o.UnlinkedRepos = 0
	// And one of the other kind, left at zero meaning no cap.
	o.MaxRepos = 0

	a := o.Anonymous()
	for _, c := range []struct {
		what string
		got  int
	}{
		{"CommitSearchPages", a.CommitSearchPages},
		{"PRSearchPages", a.PRSearchPages},
		{"StarPages", a.StarPages},
		{"MentionPages", a.MentionPages},
		{"DiscussionPages", a.DiscussionPages},
		{"IssuePages", a.IssuePages},
		{"RemovedLookups", a.RemovedLookups},
		{"UnlinkedRepos", a.UnlinkedRepos},
	} {
		if c.got != 0 {
			t.Errorf("%s was switched off and came back as %d", c.what, c.got)
		}
	}
	if a.MaxRepos != 100 {
		t.Errorf("MaxRepos = %d, want the anonymous ceiling: zero there means no cap", a.MaxRepos)
	}
	// A number above the ceiling still comes down to it.
	o.CommitSearchPages = 99
	if got := o.Anonymous().CommitSearchPages; got != 6 {
		t.Errorf("CommitSearchPages = %d, want 6", got)
	}
}

// TestAPrivateRepositoryWithheldSurvivesACheckpoint: the notice about
// repositories kept out of the report was written in Finish, and a
// checkpoint is written from Report, which runs after every collector and
// long before Finish does. A scan cut short therefore saved a report with
// nothing in it about what it had withheld, the resumed run never saw those
// repositories again because their collector did not run again, and the
// finished report said nothing had been kept out.
//
// That notice is the one statement telling a reader the report is not the
// whole picture, and it is the one a resume dropped.
func TestAPrivateRepositoryWithheldSurvivesACheckpoint(t *testing.T) {
	task := NewTask(nil, "target", DefaultOptions())
	task.AddRepos(
		model.Repo{FullName: "target/open", Relation: "owned"},
		model.Repo{FullName: "target/shut", Relation: "owned", Private: true},
	)

	// What a checkpoint stores, written the moment the collector finishes.
	saved := task.Report()
	if !hasWithheld(saved, "runner", "kept out of this report") {
		t.Fatalf("a checkpoint would carry no word of the withheld repository: %v", saved.Warnings)
	}
	if n := len(saved.Repos); n != 1 {
		t.Fatalf("repos = %d, want the public one only", n)
	}

	// The run that continues from it.
	resumed := NewTask(nil, "target", DefaultOptions())
	resumed.Restore(saved)
	resumed.AddRepos(model.Repo{FullName: "target/later", Relation: "owned"})
	report := resumed.Finish()

	if !hasWithheld(report, "runner", "kept out of this report") {
		t.Errorf("the resumed report lost the statement that something was withheld: %v", report.Warnings)
	}
	if n := countWithheld(report, "kept out of this report"); n != 1 {
		t.Errorf("%d statements about withheld repositories, want the one the earlier run wrote", n)
	}
}

// TestACountOfWithheldRepositoriesTracksTheLatestDrop: the statement is
// rewritten in place rather than said once per batch, so a second collector
// handing over a private repository must not leave the first count standing.
func TestACountOfWithheldRepositoriesTracksTheLatestDrop(t *testing.T) {
	task := NewTask(nil, "target", DefaultOptions())
	task.AddRepos(model.Repo{FullName: "target/one", Relation: "owned", Private: true})
	task.AddRepos(model.Repo{FullName: "target/two", Relation: "owned", Private: true})
	report := task.Finish()

	if n := countWithheld(report, "kept out of this report"); n != 1 {
		t.Errorf("%d statements, want one kept up to date", n)
	}
	if !hasWithheld(report, "runner", "2 private repository/repositories") {
		t.Errorf("the count does not follow the second drop: %v", report.Warnings)
	}
}

// countWithheld counts the withheld notices whose message holds want.
func countWithheld(report model.Report, want string) int {
	n := 0
	for _, w := range report.Warnings {
		if w.Kind == model.KindWithheld && strings.Contains(w.Message, want) {
			n++
		}
	}
	return n
}
