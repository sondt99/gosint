package pgstore

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/sondt99/gosint/internal/model"
)

// read is aScan with the moment of reading stamped on it, the way a real
// collector stamps every record it makes.
func read(login string, at time.Time) *model.Report {
	r := aScan(login)
	r.StartedAt, r.FinishedAt = at, at.Add(2*time.Minute)
	r.Profile.Prov = model.Provenance{Source: "/users/" + login, FetchedAt: at, Confidence: model.Verified}
	r.Repos = []model.Repo{{
		FullName: login + "/one", Stars: 3,
		Prov: model.Provenance{Source: "/users/" + login + "/repos", FetchedAt: at, Confidence: model.Verified},
	}}
	return r
}

func fingerprint(t *testing.T, r *model.Report) string {
	t.Helper()
	got, err := digest(r)
	if err != nil {
		t.Fatalf("digest: %v", err)
	}
	return got
}

// Every record of a report carries the moment it was read, and a report of
// six hundred commits carries six hundred of them. A fingerprint that kept
// those would differ every time and never match anything, so the comparison
// would be dead code that looked alive.
func TestTheFingerprintIsOfWhatAScanFoundAndNotOfWhenItRan(t *testing.T) {
	morning := time.Date(2026, 12, 11, 8, 0, 0, 0, time.UTC)
	first := read("octocat", morning)
	later := read("octocat", morning.Add(5*time.Hour))
	if a, b := fingerprint(t, first), fingerprint(t, later); a != b {
		t.Errorf("the same account read twice fingerprinted differently:\n %s\n %s", a, b)
	}
}

func TestTheFingerprintMovesWhenTheAccountDoes(t *testing.T) {
	morning := time.Date(2026, 12, 11, 8, 0, 0, 0, time.UTC)
	before := read("octocat", morning)
	cases := map[string]func(r *model.Report){
		"the display name changed":  func(r *model.Report) { r.Profile.Name = "Another Name" },
		"a repository was archived": func(r *model.Report) { r.Repos[0].Archived = true },
		"a repository appeared":     func(r *model.Report) { r.Repos = append(r.Repos, model.Repo{FullName: "octocat/two"}) },
		"a part of the scan fell short": func(r *model.Report) {
			r.AddWarning("repos", "GitHub answered 403")
		},
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			after := read("octocat", morning.Add(5*time.Hour))
			change(after)
			if a, b := fingerprint(t, before), fingerprint(t, after); a == b {
				t.Errorf("%s and the fingerprint did not move: %s", name, a)
			}
		})
	}
}

// A rate limit says the minute it clears, so two scans cut short in the same
// place carry different words for it. Where a scan fell short is part of the
// fingerprint; what GitHub said about it is not.
func TestTheFingerprintCountsWhereAScanFellShortAndNotTheWords(t *testing.T) {
	morning := time.Date(2026, 12, 11, 8, 0, 0, 0, time.UTC)
	first := read("octocat", morning)
	first.AddWarning("prs", "403 from /search/issues: you have exceeded a secondary rate limit, try again at 08:14")
	second := read("octocat", morning.Add(time.Hour))
	second.AddWarning("prs", "403 from /search/issues: you have exceeded a secondary rate limit, try again at 09:21")
	if a, b := fingerprint(t, first), fingerprint(t, second); a != b {
		t.Errorf("the same gap worded differently fingerprinted differently:\n %s\n %s", a, b)
	}
}

// The whole point: an account read again on a quiet day is not kept twice.
func TestAScanThatChangedNothingIsNotKept(t *testing.T) {
	f := newFakeDB(t)
	f.route(
		rule{has: "pg_advisory_xact_lock", body: savedNothing()},
		rule{has: "AND digest =", reply: func(map[string]any) string {
			return someRows(map[string]any{"id": "161", "finished_at": "2026-12-11T08:02:00Z"})
		}},
	)
	s := f.store("postgresql://u:p@h.example.neon.tech/db")

	wrote, err := s.Save(context.Background(), aScan("octocat"))
	if err != nil {
		t.Fatalf("Save: %v", err)
	}
	if !wrote.Unchanged {
		t.Error("a scan that matched a reading already kept was not reported as unchanged")
	}
	if wrote.ID != 161 {
		t.Errorf("it came back as reading %d, want the 161 it matched", wrote.ID)
	}
	if wrote.KeptAt.IsZero() {
		t.Error("it does not say when the reading it matched was taken")
	}
	// Nothing was counted against the day: a reading that was not kept is
	// not one of the three an account may have.
	if n := len(f.sent("AS used")); n != 0 {
		t.Errorf("the day's count was read %d times for a scan that changed nothing", n)
	}
}

// The fingerprint has to reach the row, or nothing after today can match it.
func TestTheFingerprintIsWrittenWithTheScan(t *testing.T) {
	f := newFakeDB(t)
	f.route(rule{has: "pg_advisory_xact_lock", body: saved("45", 0)})
	s := f.store("postgresql://u:p@h.example.neon.tech/db")
	r := aScan("octocat")
	if _, err := s.Save(context.Background(), r); err != nil {
		t.Fatalf("Save: %v", err)
	}
	want := fingerprint(t, r)
	sent := f.sent("INSERT INTO scans")
	if len(sent) != 1 {
		t.Fatalf("the scan was written %d times", len(sent))
	}
	raw, err := json.Marshal(sent[0])
	if err != nil {
		t.Fatalf("the request could not be read back: %v", err)
	}
	if !strings.Contains(string(raw), want) {
		t.Errorf("the write does not carry the fingerprint %s", want)
	}
}

// A store that predates the column, or a row written before it, answers
// nothing. The refusal that was there before is what comes back.
func TestAStoreThatCannotCompareStillRefusesOnTheCap(t *testing.T) {
	f := newFakeDB(t)
	f.route(
		rule{has: "pg_advisory_xact_lock", body: savedNothing()},
		rule{has: "AND digest =", status: 500, body: `{"message":"no column digest","code":"42703"}`},
		rule{has: "AS used", reply: func(map[string]any) string {
			return someRows(map[string]any{"used": strconv.Itoa(ScansPerDay), "oldest": "2026-12-10T01:00:00Z"})
		}},
	)
	s := f.store("postgresql://u:p@h.example.neon.tech/db")
	if _, err := s.Save(context.Background(), aScan("octocat")); !errors.Is(err, ErrTooSoon) {
		t.Fatalf("Save = %v, want ErrTooSoon", err)
	}
}
