package pgstore

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"time"

	"github.com/sondt99/gosint/internal/model"
)

// Two things that move on their own, taken out of every report before it is
// fingerprinted.
//
// fetchedAtKey is the moment a record was read, which collect.go stamps onto
// the provenance of every single record. Six hundred commits read twice are
// six hundred records that differ in nothing but this, so a fingerprint that
// kept it would never match anything and the whole comparison would be dead
// code that looked alive.
const fetchedAtKey = "fetched_at"

// worldly are the counters that say how other people are reacting to a
// repository rather than anything the account did. Measured on a real pair
// of scans two minutes apart: eight of the two hundred repositories one
// account had starred moved their global star count in those two minutes,
// and nothing whatever about the account had changed.
//
// They are left out of the fingerprint everywhere they appear, the account's
// own repositories included. A reading that differs only in how many
// strangers starred something is a reading of the same account in the same
// state, which is the question this is asking.
var worldly = map[string]bool{
	"stargazers_count":  true,
	"watchers_count":    true,
	"forks_count":       true,
	"open_issues_count": true,
}

// worldlyStats are the figures the report adds up out of those counters. A
// stat is a label and a number and cannot be recognised by its key, so the
// labels are named. They are the only ones: the other counts are of things
// the account itself holds or did.
var worldlyStats = map[string]bool{"Total stars": true}

// volatile are the report's own fields that say when and how it was read
// rather than what it found. The plan is which collectors ran and whether a
// token was used: the same account read with a token and without it is the
// same account, and the gaps that follow from the difference are counted
// separately below.
var volatile = []string{"run_id", "started_at", "finished_at", "plan", "warnings"}

// digest is a fingerprint of what a scan found.
//
// Equal fingerprints mean two scans of one account found the same things and
// fell short in the same places. It exists so that running an account twice
// in a day, which a reader does when they are waiting for something to
// change, does not keep a second copy of an account that did not change.
//
// What is left out is listed above. What is kept includes every date GitHub
// itself stated, so an account that pushed a commit between two scans has a
// different fingerprint, which is the point.
//
// The gaps are folded back in as a count per collector and kind, and not as
// their messages: a message says what GitHub answered, which for a rate
// limit carries the minute it clears, and two scans that were both cut short
// in the same place would otherwise read as different.
func digest(r *model.Report) (string, error) {
	raw, err := json.Marshal(r)
	if err != nil {
		return "", fmt.Errorf("pgstore: the report could not be read for comparison: %w", err)
	}
	var tree any
	if err := json.Unmarshal(raw, &tree); err != nil {
		return "", fmt.Errorf("pgstore: the report could not be read for comparison: %w", err)
	}
	top, ok := tree.(map[string]any)
	if !ok {
		return "", fmt.Errorf("pgstore: the report could not be read for comparison")
	}
	for _, key := range volatile {
		delete(top, key)
	}
	strip(tree)
	dropWorldlyStats(top)
	top["gaps"] = gapShape(r)

	// Go writes a map's keys in sorted order, so the same report always
	// renders the same bytes.
	out, err := json.Marshal(top)
	if err != nil {
		return "", fmt.Errorf("pgstore: the report could not be read for comparison: %w", err)
	}
	sum := sha256.Sum256(out)
	return hex.EncodeToString(sum[:]), nil
}

// strip takes the moment of reading out of every record, however deep it is.
// It walks what json gave it rather than the typed report, so a record type
// added later carries no stamp into the fingerprint without anybody here
// remembering to list it.
func strip(node any) {
	switch v := node.(type) {
	case map[string]any:
		delete(v, fetchedAtKey)
		for key := range worldly {
			delete(v, key)
		}
		for _, child := range v {
			strip(child)
		}
	case []any:
		for _, child := range v {
			strip(child)
		}
	}
}

// gapShape is where a scan fell short, as a sorted list of collector, kind
// and count. Sorted because the order warnings are recorded in follows the
// order collectors happened to finish in, which is not a difference in what
// was found.
func gapShape(r *model.Report) []string {
	if len(r.Warnings) == 0 {
		return nil
	}
	count := map[string]int{}
	for _, w := range r.Warnings {
		count[string(w.Kind)+" "+w.Collector]++
	}
	out := make([]string, 0, len(count))
	for key, n := range count {
		out = append(out, fmt.Sprintf("%s x%d", key, n))
	}
	sort.Strings(out)
	return out
}

// sameAlready looks for a reading of this account, taken inside the day's
// window, that found exactly what the scan in hand found.
//
// It is asked after a write that did nothing, to tell the two reasons for
// that apart: an account read enough times today, and an account that has
// not changed since it was read. A store that cannot answer says no, and the
// caller falls back to counting, which is the refusal it would have given
// before this existed.
func (s *Store) sameAlready(ctx context.Context, login, dig string) (int64, time.Time, bool) {
	if dig == "" {
		return 0, time.Time{}, false
	}
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	r, err := s.c.QueryOne(ctx, `SELECT id, finished_at FROM scans
		WHERE login = $1 AND digest = $2 AND created_at > now() - $3::interval
		ORDER BY created_at DESC, id DESC LIMIT 1`, login, dig, dayInterval())
	if err != nil || r == nil {
		return 0, time.Time{}, false
	}
	id := r.int64("id")
	if id == 0 {
		return 0, time.Time{}, false
	}
	return id, r.stamp("finished_at"), true
}

// dropWorldlyStats takes the summed popularity counters out of the stats
// list, which the walk above cannot reach: a stat is a label and a value,
// and the value's key says nothing about what it counts.
func dropWorldlyStats(top map[string]any) {
	stats, ok := top["stats"].([]any)
	if !ok {
		return
	}
	kept := stats[:0]
	for _, s := range stats {
		if row, ok := s.(map[string]any); ok {
			if label, ok := row["label"].(string); ok && worldlyStats[label] {
				continue
			}
		}
		kept = append(kept, s)
	}
	top["stats"] = kept
}
