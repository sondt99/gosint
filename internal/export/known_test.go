package export

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/sondt99/gosint/internal/model"
)

// These three are not formatting helpers, whatever their file says. The
// hosted server calls them on a report it was handed by a stranger
// (hosted/hosted.go:699, :795, :823, :934), and a value they wave through is
// a value that reaches a page anyone can read. A validator that says yes to
// something it does not know is the whole of that defence failing, and all
// three were at nought.
//
// Each is tested against its own list rather than a copy of it, so a basis
// added tomorrow is covered the day it is added, and the test still says
// what it means: the answer is yes for exactly these and no for the rest.

func TestEveryBasisTheFormatDefinesIsAccepted(t *testing.T) {
	if len(presenceBases) == 0 {
		t.Fatal("no bases are defined, so the validator accepts nothing")
	}
	for _, known := range presenceBases {
		if !KnownBasis(known.basis) {
			t.Errorf("KnownBasis(%q) = false for a basis the format defines", known.basis)
		}
	}
}

func TestEveryStandingAndSigningKindTheFormatDefinesIsAccepted(t *testing.T) {
	for _, known := range standings {
		if !KnownStanding(known.standing) {
			t.Errorf("KnownStanding(%q) = false for a standing the format defines", known.standing)
		}
	}
	for _, known := range signingKinds {
		if !KnownSigningKind(known.kind) {
			t.Errorf("KnownSigningKind(%q) = false for a kind the format defines", known.kind)
		}
	}
}

// What a stranger would actually send: nothing, whitespace, a different
// case, a near miss, a value from one of the other two lists, and something
// with markup in it. Each must be refused by all three.
func TestAValueTheFormatDoesNotDefineIsRefused(t *testing.T) {
	strangers := []string{
		"",
		" ",
		"\t\n",
		"unknown",
		"PROOF",
		"Proof",
		" proof",
		"proof ",
		"proof\x00",
		"owner;drop",
		// A value that begins with a real one. A validator comparing
		// prefixes rather than whole strings waves all of these through.
		"pgpx",
		"ssh-rsa",
		"x5099",
		"proofed",
		"ownership",
		`<script>alert(1)</script>`,
		strings.Repeat("a", 4096),
		// A value that is real in one list is still a stranger in another.
		model.BasisProof,
		model.StandingOwner,
		"pgp",
	}
	for _, s := range strangers {
		// Skip the three that genuinely belong to the list under test.
		if !inBases(s) && KnownBasis(s) {
			t.Errorf("KnownBasis(%q) waved through a value the format does not define", s)
		}
		if !inStandings(s) && KnownStanding(s) {
			t.Errorf("KnownStanding(%q) waved through a value the format does not define", s)
		}
		if !inKinds(s) && KnownSigningKind(s) {
			t.Errorf("KnownSigningKind(%q) waved through a value the format does not define", s)
		}
	}
}

func inBases(s string) bool {
	for _, k := range presenceBases {
		if k.basis == s {
			return true
		}
	}
	return false
}

func inStandings(s string) bool {
	for _, k := range standings {
		if k.standing == s {
			return true
		}
	}
	return false
}

func inKinds(s string) bool {
	for _, k := range signingKinds {
		if k.kind == s {
			return true
		}
	}
	return false
}

// The JSON export is the one output that is meant to hold everything, and
// is what the other tools in the chain read. It had no test of its own.
func TestTheJSONExportIsTheWholeReportAndReadsBackAsOne(t *testing.T) {
	no := false
	in := &model.Report{
		Schema:   model.SchemaVersion,
		Target:   "someone",
		Warnings: []model.Warning{{Collector: "repos", Kind: model.KindGap, Message: "could not be read"}},
		Commits:  []model.Commit{{SHA: "a", Verified: &no}},
		Stats:    []model.Stat{{Label: "Public repos", Value: 3}},
	}
	var buf bytes.Buffer
	if err := JSON(&buf, in); err != nil {
		t.Fatalf("JSON: %v", err)
	}
	// Indented, because a person reads this file as often as a program does.
	if !strings.Contains(buf.String(), "\n  ") {
		t.Error("the JSON came out on one line")
	}

	out, err := model.Decode(buf.Bytes())
	if err != nil {
		t.Fatalf("what the exporter wrote does not read back as a report: %v", err)
	}
	if out.Target != in.Target || len(out.Commits) != 1 || len(out.Warnings) != 1 {
		t.Errorf("the round trip lost records: %+v", out)
	}
	if out.Stats[0].Value != 3 {
		t.Errorf("a counter came back as %d, want 3", out.Stats[0].Value)
	}
	if out.Commits[0].Verified == nil || *out.Commits[0].Verified {
		t.Error("a signature verdict did not survive the round trip")
	}
}

func TestARepositoryHistoryExportsAndReadsBack(t *testing.T) {
	in := &model.RepoHistory{Schema: 1, Repo: "someone/thing", Author: "someone"}
	var buf bytes.Buffer
	if err := RepoHistoryJSON(&buf, in); err != nil {
		t.Fatalf("RepoHistoryJSON: %v", err)
	}
	if !strings.Contains(buf.String(), "\n  ") {
		t.Error("the JSON came out on one line")
	}
	var out model.RepoHistory
	if err := json.Unmarshal(buf.Bytes(), &out); err != nil {
		t.Fatalf("what was written does not read back: %v", err)
	}
	if out.Repo != "someone/thing" || out.Author != "someone" {
		t.Errorf("round trip = %+v", out)
	}
}

// A written report shows the first forty rows of a long section and then
// says how many it did not show. The sentence must name the rest, not the
// whole, or a reader counts the section twice.
func TestTheLineAfterACutListNamesWhatWasNotShown(t *testing.T) {
	var got string
	more(func(format string, args ...any) { got = fmt.Sprintf(format, args...) }, listed+7)
	// "and 7 more" and not "7 more": a line reading "and 47 more" contains
	// the second, and 47 is the whole section rather than the rest of it.
	if !strings.Contains(got, "and 7 more") {
		t.Errorf("the line says %q, want it to name the 7 rows that were not shown, not the whole section", got)
	}
	if !strings.Contains(got, "JSON") {
		t.Errorf("the line says %q, want it to say where the rest can be read", got)
	}
}
