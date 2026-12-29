package collect

import (
	"strings"
	"testing"
)

// Pipeline is the list of every collector in the order they run, and the
// comments in it say that the order is load bearing: a collector reads what
// an earlier one discovered. Those were comments with nothing holding them,
// and the function itself had never been run by a test. Reordering it breaks
// a scan quietly, in a way no collector's own tests can see, because each
// one passes perfectly well on its own.

// pipelineNames is the running order, by name.
func pipelineNames(t testing.TB) []string {
	t.Helper()
	var out []string
	for _, c := range Pipeline() {
		out = append(out, c.Name())
	}
	return out
}

func indexOf(t testing.TB, names []string, want string) int {
	t.Helper()
	for i, n := range names {
		if n == want {
			return i
		}
	}
	t.Fatalf("%q is not in the pipeline: %v", want, names)
	return -1
}

// A name is how a warning says which collector could not read something, and
// how the report keys its sections. Two collectors answering to one name put
// one collector's failures under the other's heading.
func TestEveryCollectorHasItsOwnName(t *testing.T) {
	names := pipelineNames(t)
	if len(names) == 0 {
		t.Fatal("the pipeline is empty, so a scan collects nothing")
	}
	seen := map[string]int{}
	for i, n := range names {
		if strings.TrimSpace(n) == "" {
			t.Errorf("the collector at %d has no name", i)
		}
		if first, ok := seen[n]; ok {
			t.Errorf("%q names the collector at %d and the one at %d", n, first, i)
		}
		seen[n] = i
	}
}

// The calendar collector reads the contributions page only when the
// contributions collector left the calendar empty, which it decides by
// looking at what is already in the report. Run before Contribs it would
// find nothing there and read a page every scan, including the scans that
// are about to get the same days from GraphQL; run later still, the days
// would already be in and it would do nothing at all. Neither failure shows
// up as an error.
func TestTheCalendarRunsStraightAfterContributions(t *testing.T) {
	names := pipelineNames(t)
	if got, want := indexOf(t, names, "calendar"), indexOf(t, names, "contribs")+1; got != want {
		t.Errorf("calendar runs at %d, want %d, straight after contribs: %v", got, want, names)
	}
}

// A fork of the account's own, holding work its parent does not, is the one
// place a scan reaches commits nothing else does. An address first seen on
// one of those is only the account's address if the address collector is
// still to come when the fork collector finds it.
func TestForksRunAfterCommitsAndBeforeAddresses(t *testing.T) {
	names := pipelineNames(t)
	commits, forks, emails := indexOf(t, names, "commits"), indexOf(t, names, "forks"), indexOf(t, names, "emails")
	if forks != commits+1 {
		t.Errorf("forks runs at %d, want %d, straight after commits: %v", forks, commits+1, names)
	}
	if forks >= emails {
		t.Errorf("forks runs at %d and emails at %d: an address found on a fork would never reach the address collector", forks, emails)
	}
}

// The profile is what every later collector asks who it is working on, and
// the creation date that bounds how far back the calendar is read comes from
// it. Nothing can usefully run before it.
func TestTheProfileIsReadFirst(t *testing.T) {
	if got := pipelineNames(t)[0]; got != "profile" {
		t.Errorf("the pipeline starts with %q, want the profile", got)
	}
}

// Said as a count so that adding or removing a collector is a deliberate
// change to this line rather than something that happens quietly.
func TestThePipelineHoldsEveryCollector(t *testing.T) {
	const want = 27
	if got := len(Pipeline()); got != want {
		t.Errorf("the pipeline runs %d collectors, want %d: if that was deliberate, say so here", got, want)
	}
}
