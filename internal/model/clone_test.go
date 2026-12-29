package model

import (
	"reflect"
	"testing"
	"time"
)

// TestCloneSharesNothing. Task.Report hands a report to a caller while the
// scan that built it is still running, and the doc there promises a copy.
// Assigning the struct copies pointers and slice headers, so sorting the
// copy's repositories or clearing an address on its profile wrote into the
// live report. Nothing does that today, which is why it never showed.
func TestCloneSharesNothing(t *testing.T) {
	yes := true
	now := time.Now().UTC()
	orig := Report{
		Target:   "target",
		Profile:  &Profile{Login: "target", Email: "a@example.com"},
		Repos:    []Repo{{FullName: "target/app"}, {FullName: "target/lib"}},
		Commits:  []Commit{{SHA: "abc", Verified: &yes}},
		Extras:   &Extras{Pinned: []string{"target/app"}},
		Circle:   &Circle{},
		Warnings: []Warning{{Collector: "repos", Message: "a gap", At: now}},
	}
	copyOf := orig.Clone()

	// Equal to begin with.
	if !reflect.DeepEqual(orig, copyOf) {
		t.Fatalf("the copy differs from the original to begin with")
	}
	// And then nothing written to one reaches the other.
	copyOf.Profile.Email = "changed"
	copyOf.Repos[0].FullName = "changed"
	copyOf.Extras.Pinned[0] = "changed"
	copyOf.Warnings[0].Message = "changed"
	*copyOf.Commits[0].Verified = false

	if orig.Profile.Email != "a@example.com" {
		t.Errorf("the profile is shared: %q", orig.Profile.Email)
	}
	if orig.Repos[0].FullName != "target/app" {
		t.Errorf("the repositories share a backing array: %q", orig.Repos[0].FullName)
	}
	if orig.Extras.Pinned[0] != "target/app" {
		t.Errorf("extras are shared: %q", orig.Extras.Pinned[0])
	}
	if orig.Warnings[0].Message != "a gap" {
		t.Errorf("the warnings are shared: %q", orig.Warnings[0].Message)
	}
	if !*orig.Commits[0].Verified {
		t.Errorf("a pointer inside a slice element is shared")
	}
	// Sorting the copy does not reorder the original.
	copyOf.Repos[0], copyOf.Repos[1] = copyOf.Repos[1], copyOf.Repos[0]
	if orig.Repos[1].FullName != "target/lib" {
		t.Errorf("reordering the copy reordered the original")
	}
}

// TestCloneKeepsNilApart: a nil slice and an empty one are different in
// JSON, and a report that gained an empty list where it had none would say
// "read, and there is nothing" where it meant "not read".
func TestCloneKeepsNilApart(t *testing.T) {
	var orig Report
	orig.Target = "target"
	orig.Repos = []Repo{}
	c := orig.Clone()
	if c.Commits != nil {
		t.Errorf("a nil list became %v", c.Commits)
	}
	if c.Repos == nil || len(c.Repos) != 0 {
		t.Errorf("an empty list became %v", c.Repos)
	}
	if c.Profile != nil {
		t.Errorf("a nil profile became %+v", c.Profile)
	}
}
