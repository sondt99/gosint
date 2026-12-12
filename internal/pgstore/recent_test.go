package pgstore

import (
	"context"
	"strings"
	"testing"
)

// TestRecencyIsReadFromTheScansAndNotFromTheAccountRow.
//
// profiles.updated_at moves when a scan is saved AND when a page is published
// or taken back, so ordering by it would float an account to the top of a
// "recently scanned" list because somebody published a scan from last week.
// The two questions have different answers, and this one is asked by name.
func TestRecencyIsReadFromTheScansAndNotFromTheAccountRow(t *testing.T) {
	f := newFakeDB(t)
	f.route(rule{has: "FROM profiles p JOIN scans s", body: someRows(
		map[string]any{
			"login": "octocat", "display_name": "A Name", "published": "f", "scans": "1",
			"last_scanned": "2026-12-13 16:35:46+00", "last_stored": "2026-12-13 16:35:50+00",
			"bytes": "1234",
		},
		map[string]any{
			"login": "acme-corp", "display_name": "", "published": "t", "scans": "3",
			"last_scanned": "2026-12-12 09:00:00+00", "last_stored": "2026-12-12 09:00:00+00",
			"bytes": "4321",
		},
	)})
	s := f.store(madeUp)

	got, err := s.RecentlyScanned(context.Background(), 10)
	if err != nil {
		t.Fatalf("RecentlyScanned: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("%d row(s), want 2", len(got))
	}
	if got[0].Login != "octocat" || got[0].Scans != 1 || got[0].Published {
		t.Errorf("first row is %+v", got[0])
	}
	if got[1].Login != "acme-corp" || got[1].Scans != 3 || !got[1].Published {
		t.Errorf("second row is %+v", got[1])
	}
	if got[0].LastScanned.IsZero() || got[0].LastStored.Equal(got[0].LastScanned) {
		t.Errorf("the two moments were not read apart: %+v", got[0])
	}

	q := statements(f.sent("FROM profiles p JOIN scans s")[0])[0]
	if !strings.Contains(q, "ORDER BY max(s.finished_at) DESC") {
		t.Errorf("the listing is not ordered by when a scan finished: %s", q)
	}
	if strings.Contains(q, "updated_at") {
		t.Errorf("the listing reads the account row's stamp, which moves when a page is published: %s", q)
	}
	// A JOIN and not a LEFT JOIN: an account whose scans were all trimmed
	// away has nothing to read and must not be listed as recently scanned.
	if !strings.Contains(q, "JOIN scans s") || strings.Contains(q, "LEFT JOIN scans s") {
		t.Errorf("an account with no scans left could be listed: %s", q)
	}
}

func TestTheRecencyListingIsBounded(t *testing.T) {
	f := newFakeDB(t)
	f.route(rule{has: "FROM profiles p JOIN scans s", body: someRows()})
	s := f.store(madeUp)
	for _, asked := range []int{0, -1, recentShown + 1, 1 << 30} {
		if _, err := s.RecentlyScanned(context.Background(), asked); err != nil {
			t.Fatalf("RecentlyScanned(%d): %v", asked, err)
		}
	}
	for i, body := range f.sent("FROM profiles p JOIN scans s") {
		params := paramsOf(body, 0)
		if len(params) != 1 {
			t.Fatalf("request %d sent %d parameter(s)", i, len(params))
		}
		// Every limit that cannot be one comes back as the default of ten,
		// so a caller cannot ask for the whole store in one answer.
		if got, ok := params[0].(float64); !ok || got != 10 {
			t.Errorf("request %d asked for limit %v, want 10", i, params[0])
		}
	}
}

func TestRecentlyScannedWithNoDatabaseIsStoringOff(t *testing.T) {
	var s *Store
	if _, err := s.RecentlyScanned(context.Background(), 10); err != ErrNotConfigured {
		t.Fatalf("error = %v, want ErrNotConfigured", err)
	}
}
