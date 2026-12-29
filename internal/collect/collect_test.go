package collect

import "testing"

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
