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

// cloneShapes carries the kinds a report does not hold today. They are in
// deepCopy because a report gains fields, and a clone that quietly shared
// one would be the exact failure this is written against.
type cloneShapes struct {
	M map[string][]int
	A [3]*int
	I any
}

// TestDeepCopyHandlesTheShapesAReportMayGain exercises the branches the
// report itself does not reach yet.
func TestDeepCopyHandlesTheShapesAReportMayGain(t *testing.T) {
	n := 1
	orig := cloneShapes{
		M: map[string][]int{"a": {1, 2}},
		A: [3]*int{&n, nil, nil},
		I: []string{"x"},
	}
	out := deepCopy(reflect.ValueOf(orig)).Interface().(cloneShapes)

	out.M["a"][0] = 99
	if orig.M["a"][0] != 1 {
		t.Errorf("a map's values are shared: %v", orig.M)
	}
	out.M["b"] = []int{3}
	if _, added := orig.M["b"]; added {
		t.Errorf("the map itself is shared: %v", orig.M)
	}
	*out.A[0] = 42
	if n != 1 {
		t.Errorf("an array's pointers are shared: %d", n)
	}
	out.I.([]string)[0] = "changed"
	if orig.I.([]string)[0] != "x" {
		t.Errorf("what an interface holds is shared: %v", orig.I)
	}
	// Nil of each kind stays nil.
	var empty cloneShapes
	z := deepCopy(reflect.ValueOf(empty)).Interface().(cloneShapes)
	if z.M != nil || z.I != nil || z.A[0] != nil {
		t.Errorf("a nil became something: %+v", z)
	}
}

// cloneHidden is a struct reflection cannot rebuild, because an unexported
// field cannot be set through it.
type cloneHidden struct {
	Shared []int
	hidden int
}

// TestDeepCopyLeavesAStructItCannotRebuildAlone records the one limit, so it
// is a known limit and not a surprise.
//
// A struct with an unexported field is returned as it is. For time.Time,
// which is the only such struct a report holds, that is right: it is a value
// with no pointers out of it, so copying it whole copies it. For anything
// else it would be a shallow copy, and the guard against that is that this
// package's types are all exported, by necessity, because they are
// marshalled to JSON.
func TestDeepCopyLeavesAStructItCannotRebuildAlone(t *testing.T) {
	orig := cloneHidden{Shared: []int{1}, hidden: 5}
	out := deepCopy(reflect.ValueOf(orig)).Interface().(cloneHidden)
	if out.hidden != 5 {
		t.Errorf("the value was not carried: %d", out.hidden)
	}
	out.Shared[0] = 99
	if orig.Shared[0] != 99 {
		t.Errorf("this struct is meant to be shared whole, and was not: %v", orig.Shared)
	}
	// And a time.Time, the real case, comes back equal.
	when := time.Date(2026, 3, 4, 5, 6, 7, 8, time.UTC)
	if got := deepCopy(reflect.ValueOf(when)).Interface().(time.Time); !got.Equal(when) {
		t.Errorf("a time came back as %v, want %v", got, when)
	}
}
