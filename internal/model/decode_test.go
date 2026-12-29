package model

import (
	"encoding/json"
	"strings"
	"testing"
)

// Decode is the only way a stored report is meant to be read, and the guard
// it carries is the interesting part: a report written by a newer gosint is
// refused rather than read. It parses perfectly well, because JSON ignores
// what it does not know, and that is exactly the danger. Whatever a newer
// format added would be dropped, and whatever it changed the meaning of
// would be read with the old meaning, with nothing on the page to say so.
//
// Upgrade had tests. Decode, the door everything comes through, had none.

func TestAReportFromANewerVersionIsRefusedRatherThanMisread(t *testing.T) {
	blob, err := json.Marshal(Report{Schema: SchemaVersion + 1, Target: "someone"})
	if err != nil {
		t.Fatal(err)
	}
	got, err := Decode(blob)
	if err == nil {
		t.Fatalf("a format %d report was read by a version that stops at %d: %+v", SchemaVersion+1, SchemaVersion, got)
	}
	// The reader is owed both numbers and what to do, not just "error".
	for _, want := range []string{"newer", "upgrade"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not say %q: %v", want, err)
		}
	}
	if got.Target != "" {
		t.Errorf("a refused report came back half read: %+v", got)
	}
}

func TestAReportOfThisVersionIsRead(t *testing.T) {
	blob, err := json.Marshal(Report{Schema: SchemaVersion, Target: "someone"})
	if err != nil {
		t.Fatal(err)
	}
	got, err := Decode(blob)
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}
	if got.Target != "someone" || got.Schema != SchemaVersion {
		t.Errorf("read %q at format %d", got.Target, got.Schema)
	}
}

func TestWhatIsNotAReportIsNotRead(t *testing.T) {
	for _, blob := range []string{"", "{", "[]", "null", `{"schema":"two"}`} {
		if _, err := Decode([]byte(blob)); err == nil && blob != "null" {
			t.Errorf("Decode(%q) read something out of it", blob)
		}
	}
}

// Decode brings an old report up to date on the way in, so the rest of the
// code reads one shape. These are the two rules it applies, reached through
// the door rather than by calling Upgrade directly, because calling Upgrade
// directly is the mistake the door exists to prevent.
func TestDecodeBringsAnOldReportUpToDate(t *testing.T) {
	no := false
	old := Report{
		Schema:   1,
		Target:   "someone",
		Warnings: []Warning{{Collector: "repos", Message: "the repository list could not be read"}},
		Commits: []Commit{
			// Found by search, stored as unsigned: at format 1 there was no
			// way to say "nobody checked".
			{SHA: "a", Verified: &no, Prov: Provenance{Source: "GET /search/commits?q=author:someone"}},
			// Read from the repository, genuinely unsigned.
			{SHA: "b", Verified: &no, Prov: Provenance{Source: "GET /repos/someone/thing/commits"}},
		},
	}
	blob, err := json.Marshal(old)
	if err != nil {
		t.Fatal(err)
	}
	got, err := Decode(blob)
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}

	if got.Schema != SchemaVersion {
		t.Errorf("schema = %d, want %d: the report was not brought up to date", got.Schema, SchemaVersion)
	}
	if got.Warnings[0].Kind == "" {
		t.Error("a format 1 warning came through with no kind, so the reader is not told what it is telling them")
	}
	if got.Commits[0].Verified != nil {
		t.Error("a commit found by search still says it is unsigned, when the truth is that nobody checked")
	}
	if got.Commits[1].Verified == nil || *got.Commits[1].Verified {
		t.Error("a commit read from its repository lost the verdict GitHub actually gave it")
	}
}

// Upgrade is documented as safe to call on any report, any number of times.
// That matters because a report moves between a store, a checkpoint and a
// request body, and each of those calls it.
func TestUpgradingTwiceChangesNothingTheSecondTime(t *testing.T) {
	no := false
	r := Report{
		Schema:   1,
		Warnings: []Warning{{Collector: "repos", Message: "could not be read"}},
		Commits:  []Commit{{SHA: "a", Verified: &no, Prov: Provenance{Source: "GET /search/commits?q=x"}}},
	}
	r.Upgrade()
	once, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	r.Upgrade()
	twice, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	if string(once) != string(twice) {
		t.Errorf("a second upgrade changed the report:\n%s\n%s", once, twice)
	}
}

// A score is a number the tool worked out, and the word beside it is what a
// reader actually reads. The boundaries are the whole meaning of the word,
// so they are written down here rather than left to be reread off the
// switch every time somebody changes a weight.
func TestARelationIsNamedByWhereItsScoreFalls(t *testing.T) {
	cases := []struct {
		score float64
		want  string
	}{
		{0, "peripheral"}, {9.99, "peripheral"},
		{10, "weak"}, {19.99, "weak"},
		{20, "moderate"}, {39.99, "moderate"},
		{40, "strong"}, {1000, "strong"},
		{-5, "peripheral"},
	}
	for _, c := range cases {
		if got := (Relation{Score: c.score}).Strength(); got != c.want {
			t.Errorf("a score of %v is called %q, want %q", c.score, got, c.want)
		}
	}
}

// Signed is false both for a commit nobody signed and for one nobody
// checked, which is why the field itself is the thing to read when the
// difference matters. A caller that believed Signed told them the whole
// story would report "not signed" about a commit GitHub never looked at.
func TestSignedDoesNotTellAnUnsignedCommitFromAnUncheckedOne(t *testing.T) {
	yes, no := true, false
	if !(Commit{Verified: &yes}).Signed() {
		t.Error("a verified commit does not count as signed")
	}
	if (Commit{Verified: &no}).Signed() {
		t.Error("an unsigned commit counts as signed")
	}
	if (Commit{Verified: nil}).Signed() {
		t.Error("a commit nobody checked counts as signed")
	}
}
