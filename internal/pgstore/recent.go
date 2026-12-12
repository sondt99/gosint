package pgstore

import (
	"context"
	"time"
)

// What this deployment has scanned lately, for whoever runs it.
//
// This is the one listing that is not about a published page, and the
// difference matters. ListProfiles answers "which accounts have a page here",
// which is a public question with a public answer. This answers "who has been
// scanned here", which is not: a scan kept under GOSINT_PUBLISH_ALL is
// deliberately stored without being listed, so that an account nobody chose
// to publish stays unlisted. A listing that ignored that would publish the
// fact that somebody is being looked into, which is a different disclosure
// from anything in a report and one nobody consented to.
//
// So nothing here decides who may ask. The route above it does, against the
// deployment's own token, and this is only the query.

// Recent is one account in that listing.
type Recent struct {
	Login       string `json:"login"`
	DisplayName string `json:"display_name,omitempty"`
	// Published says whether the account's page is listed and indexed. It is
	// here because it is the difference between a row anybody could have found
	// and a row only this listing shows.
	Published bool `json:"published"`
	// Scans is how many scans of the account are kept.
	Scans int `json:"scans"`
	// LastScanned is when the newest scan of the account finished, which is
	// what "recently scanned" means. LastStored is when that scan reached this
	// database, which is a different moment for a scan pushed in with
	// `gosint publish` days after it ran.
	LastScanned time.Time `json:"last_scanned"`
	LastStored  time.Time `json:"last_stored"`
	// Bytes is what the account's scans take, after gzip.
	Bytes int64 `json:"bytes"`
}

// recentShown is the most rows this listing ever returns. It is a glance at
// what the deployment has been doing, not a way to walk the whole store:
// Candidates is that, and it is for the operator deciding what to remove.
const recentShown = 50

// RecentlyScanned lists the accounts this deployment holds a scan of, the
// most recently scanned first.
//
// The order is max(finished_at), the moment the newest scan of the account
// actually finished, and deliberately not profiles.updated_at. That column
// moves when a scan is saved AND when a page is published or taken back, so
// ordering by it would float an account to the top of a "recently scanned"
// list because somebody published a scan from last week. The two questions
// have different answers and this one is asked by its own name.
//
// An account whose scans have all been trimmed away cannot appear: the join
// is on the scans themselves, so every row here is one with something to
// read.
func (s *Store) RecentlyScanned(ctx context.Context, limit int) ([]Recent, error) {
	if !s.ready() {
		return nil, ErrNotConfigured
	}
	if limit <= 0 || limit > recentShown {
		limit = 10
	}
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := s.c.Query(ctx, `SELECT p.login::text AS login,
		       COALESCE(p.display_name,'') AS display_name,
		       COALESCE(p.published,false) AS published,
		       count(s.id) AS scans,
		       max(s.finished_at) AS last_scanned,
		       max(s.created_at)  AS last_stored,
		       `+heldBytes+` AS bytes
		FROM profiles p JOIN scans s ON s.login = p.login
		GROUP BY p.login
		ORDER BY max(s.finished_at) DESC, p.login
		LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	out := make([]Recent, 0, len(rows))
	for _, r := range rows {
		out = append(out, Recent{
			Login: r.text("login"), DisplayName: r.text("display_name"),
			Published: r.boolean("published"), Scans: r.num("scans"),
			LastScanned: r.stamp("last_scanned"), LastStored: r.stamp("last_stored"),
			Bytes: r.int64("bytes"),
		})
	}
	return out, nil
}
