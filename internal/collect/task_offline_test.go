package collect

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/sondt99/gosint/internal/model"
)

// The last of the package with no test on it. Four of these are accessors,
// which is why they were left: an accessor looks like it cannot be wrong.
// Each one here holds a rule that is not obvious from its body.

// A snapshot is handed to a collector that is about to walk it while others
// are still writing. It is a copy for that reason, and a copy is only a copy
// if changing it changes nothing: a collector that sorted what it was given
// would otherwise reorder the report.
func TestASnapshotIsACopyAndNotTheReportItself(t *testing.T) {
	task := NewTask(nil, "target", DefaultOptions())
	task.AddKeys(model.Key{Kind: "gpg", Fingerprint: "AAAA"}, model.Key{Kind: "ssh", Fingerprint: "BBBB"})
	task.AddIdentities(model.Identity{Login: "one", Pivot: "email"}, model.Identity{Login: "two", Pivot: "name"})

	keys := task.SnapshotKeys()
	ids := task.SnapshotIdentities()
	if len(keys) != 2 || len(ids) != 2 {
		t.Fatalf("snapshot gave %d key(s) and %d identity(ies), want 2 and 2", len(keys), len(ids))
	}

	keys[0].Fingerprint = "CHANGED"
	ids[0].Login = "changed"
	keys = append(keys, model.Key{Kind: "gpg"})
	ids = append(ids, model.Identity{Login: "three"})
	_ = keys

	report := task.Report()
	if report.Keys[0].Fingerprint != "AAAA" {
		t.Errorf("writing to a snapshot changed the report: key is %q", report.Keys[0].Fingerprint)
	}
	if report.Identities[0].Login != "one" {
		t.Errorf("writing to a snapshot changed the report: identity is %q", report.Identities[0].Login)
	}
	if len(report.Keys) != 2 || len(report.Identities) != 2 {
		t.Errorf("appending to a snapshot added to the report: %d key(s), %d identity(ies)", len(report.Keys), len(report.Identities))
	}
}

// An empty snapshot is an empty slice and not a surprise: a collector ranges
// over what it is given without asking first.
func TestASnapshotOfNothingIsEmptyAndNotAnError(t *testing.T) {
	task := NewTask(nil, "target", DefaultOptions())
	if got := task.SnapshotKeys(); len(got) != 0 {
		t.Errorf("SnapshotKeys of a fresh task = %v", got)
	}
	if got := task.SnapshotIdentities(); len(got) != 0 {
		t.Errorf("SnapshotIdentities of a fresh task = %v", got)
	}
}

// The plan is how a reader of a stored report knows what the scan was
// allowed to do, which is the difference between "this account has no
// advisories" and "this scan was not going to find them". Options are kept
// as applied, so a reduced scan does not report the numbers it was asked
// for.
func TestThePlanRecordsTheOptionsAsTheyWereApplied(t *testing.T) {
	opts := DefaultOptions()
	opts.RelationTop = 42
	task := NewTask(nil, "target", opts)
	task.SetPlan(true, []string{"commits", "stars"})

	plan := task.Report().Plan
	if plan == nil {
		t.Fatal("no plan was recorded, so a reader cannot tell what this scan was allowed to do")
	}
	if !plan.Anonymous {
		t.Error("the scan ran with no token and the plan does not say so")
	}
	if len(plan.Skipped) != 2 || plan.Skipped[0] != "commits" {
		t.Errorf("skipped = %v, want the two that were left out", plan.Skipped)
	}
	var got Options
	if err := json.Unmarshal(plan.Options, &got); err != nil {
		t.Fatalf("the options were not written as readable JSON: %v", err)
	}
	if got.RelationTop != 42 {
		t.Errorf("the plan says RelationTop %d, want the 42 this scan actually used", got.RelationTop)
	}
}

// nil for skipped means "I am not telling you", not "nothing was skipped". A
// restored report already carries a list, and overwriting it with nothing
// would turn a scan that left collectors out into one that appears to have
// run them all.
func TestARestoredPlanKeepsWhatItSaidWasSkipped(t *testing.T) {
	task := NewTask(nil, "target", DefaultOptions())
	task.SetPlan(false, []string{"commits"})
	task.SetPlan(true, nil)

	plan := task.Report().Plan
	if len(plan.Skipped) != 1 || plan.Skipped[0] != "commits" {
		t.Errorf("skipped = %v, want the restored list kept", plan.Skipped)
	}
	if !plan.Anonymous {
		t.Error("the second call did say the scan was anonymous and that was lost")
	}
}

// Some services give every account a subdomain and nothing else, so a path
// on the service's own host names a page of theirs, not a person. Reading
// one as an account would put the site's own section headings in a report as
// if they were people.
func TestOnASubdomainOnlyServiceAPathIsNotAnAccount(t *testing.T) {
	for _, raw := range []string{
		"https://wordpress.com/themes",
		"https://hashnode.dev/about",
		"https://itch.io/games",
	} {
		if lk := classifyLink(raw); lk.kind == linkAccount {
			t.Errorf("classifyLink(%q) made an account of %q", raw, lk.handle)
		}
	}
	// The subdomain is where the account actually is.
	if lk := classifyLink("https://someone.wordpress.com"); lk.kind != linkAccount || lk.handle != "someone" {
		t.Errorf("classifyLink of a subdomain = kind %d, %q; want the account someone", lk.kind, lk.handle)
	}
}

// A subpacket counts its length the same three ways a packet does, and the
// walk must stop rather than read on when one of them runs past the end.
func TestTheSubpacketWalkStopsAtTheEndOfWhatItWasGiven(t *testing.T) {
	// One subpacket: length 9, type 33, eight bytes of body.
	one := append([]byte{9, 33}, []byte{1, 2, 3, 4, 5, 6, 7, 8}...)
	got := pgpSubpackets(one)
	if len(got) != 1 || got[0].kind != 33 || len(got[0].body) != 8 {
		t.Fatalf("read %+v, want one subpacket of kind 33 with eight bytes", got)
	}

	// The top bit of the type byte means critical and says nothing about
	// which type it is, so it must not reach the kind.
	crit := append([]byte{9, 33 | 0x80}, []byte{1, 2, 3, 4, 5, 6, 7, 8}...)
	if got := pgpSubpackets(crit); len(got) != 1 || got[0].kind != 33 {
		t.Errorf("a critical subpacket read as kind %+v, want 33", got)
	}

	for _, c := range []struct {
		name string
		area []byte
	}{
		{"a length longer than the area", []byte{10, 33, 1, 2}},
		{"a two byte count cut short", []byte{192}},
		{"a five byte count cut short", []byte{255, 0, 0}},
		{"a five byte count longer than the area", []byte{255, 0, 0, 0xff, 0xff, 33, 1}},
		{"a length of nothing", []byte{0, 33, 1}},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := pgpSubpackets(c.area); len(got) != 0 {
				t.Errorf("read %+v out of %v", got, c.area)
			}
		})
	}

	// A good subpacket followed by a bad one keeps the good one: the walk
	// stops, it does not throw away what it already read.
	mixed := append(append([]byte{}, one...), 200, 33, 1, 2)
	if got := pgpSubpackets(mixed); len(got) != 1 {
		t.Errorf("read %d subpacket(s) past a bad length, want the one good one", len(got))
	}
}

// The SSH signing keys an account lists are what says whether a signature
// was made with a key it still shows. Unreadable, that is not "no keys": it
// is not known, and the second return value is how the collector is told so.
func TestSSHSigningKeysThatCannotBeReadAreNotNoKeys(t *testing.T) {
	gh := newFakeGitHub(t)
	gh.rest("/users/target/ssh_signing_keys").reply(http.StatusInternalServerError, "Unicorn!")

	task := NewTask(tokenClient(t, gh), "target", DefaultOptions())
	got, ok := signingSSHKeys(t.Context(), task, "signing")
	if ok {
		t.Error("the list could not be read and the collector was told it was")
	}
	if got != nil {
		t.Errorf("keys = %v, want nothing", got)
	}
	if !hasWarning(task.Report(), "signing", "could not be read") {
		t.Errorf("the report must say the list could not be read, got %v", task.Report().Warnings)
	}
}

func TestSSHSigningKeysAreReadAsFingerprints(t *testing.T) {
	gh := newFakeGitHub(t)
	gh.rest("/users/target/ssh_signing_keys").reply(http.StatusOK,
		`[{"key":"ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIGb9ECWmEzf8mNimm6hJTGyBZZbCdTEhLDLBrK3JHqIc"},{"key":"not a key at all"}]`)

	task := NewTask(tokenClient(t, gh), "target", DefaultOptions())
	got, ok := signingSSHKeys(t.Context(), task, "signing")
	if !ok {
		t.Fatalf("the list was served and the collector was told it was not: %v", task.Report().Warnings)
	}
	if len(got) != 1 {
		t.Errorf("read %d fingerprint(s) from one good key and one that is not a key: %v", len(got), got)
	}
	for fp := range got {
		if len(fp) == 0 {
			t.Error("an empty fingerprint was kept")
		}
	}
}
