package pgstore

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"strings"
	"time"

	"github.com/sondt99/gosint/internal/model"
)

// loginShape is GitHub's own rule for a login: letters and digits, single
// hyphens allowed between them and never leading or trailing. The length is
// checked apart from the pattern because Go's regexp has no lookahead, so
// the pattern cannot both forbid a doubled hyphen and count characters.
//
// The database holds the same rule as a constraint, written in Postgres's
// own regexp which does have lookahead. This one is here so a bad name is
// refused before a request is made at all, and because a row can be written
// by anything holding the credential.
var loginShape = regexp.MustCompile(`^[A-Za-z0-9](?:-?[A-Za-z0-9])*$`)

// ValidLogin reports whether a name can be a GitHub login.
func ValidLogin(s string) bool {
	return len(s) >= 1 && len(s) <= 39 && loginShape.MatchString(s)
}

// ScanInfo is what a listing knows about a stored scan, without inflating
// the report. Everything here is read from its own column.
type ScanInfo struct {
	ID          int64     `json:"id"`
	Login       string    `json:"login"`
	Kind        string    `json:"kind"`
	StartedAt   time.Time `json:"started_at"`
	FinishedAt  time.Time `json:"finished_at"`
	CreatedAt   time.Time `json:"created_at"`
	Anonymous   bool      `json:"anonymous"`
	Collectors  []string  `json:"collectors"`
	Gaps        int       `json:"gaps"`
	ReportBytes int       `json:"report_bytes"`
	Summary     Summary   `json:"summary"`
	Published   bool      `json:"published"`
	DisplayName string    `json:"display_name,omitempty"`
	// Revision and LastReadAt are the account's, not the scan's, and are for
	// the code serving a scan rather than for whoever reads the listing: see
	// ScanHead and MarkRead. Neither is in the JSON. When a page was last
	// read is nobody else's to know.
	Revision   int64     `json:"-"`
	LastReadAt time.Time `json:"-"`
}

// Summary is the handful of numbers a listing shows. It is written beside
// the report so that listing a hundred scans does not mean inflating a
// hundred reports.
type Summary struct {
	Name         string `json:"name,omitempty"`
	AvatarURL    string `json:"avatar_url,omitempty"`
	Repos        int    `json:"repos,omitempty"`
	Commits      int    `json:"commits,omitempty"`
	PRs          int    `json:"pull_requests,omitempty"`
	Issues       int    `json:"issues,omitempty"`
	Relations    int    `json:"relations,omitempty"`
	Orgs         int    `json:"orgs,omitempty"`
	Emails       int    `json:"emails,omitempty"`
	Elsewhere    int    `json:"elsewhere,omitempty"`
	Advisories   int    `json:"advisories,omitempty"`
	Collectors   int    `json:"collectors,omitempty"`
	Gaps         int    `json:"gaps,omitempty"`
	AccountSince string `json:"account_since,omitempty"`
}

// summarise reads the counts a listing needs out of a report.
func summarise(r *model.Report) Summary {
	s := Summary{
		Repos: len(r.Repos), Commits: len(r.Commits), PRs: len(r.PRs),
		Issues: len(r.Issues), Relations: len(r.Relations), Orgs: len(r.Orgs),
		Emails: len(r.Emails), Elsewhere: len(r.Presence), Advisories: len(r.Advisories),
		Gaps: r.Gaps(),
	}
	if r.Plan != nil {
		s.Collectors = len(r.Plan.Collectors)
	}
	if r.Profile != nil {
		s.Name = r.Profile.Name
		s.AvatarURL = r.Profile.AvatarURL
		if !r.Profile.CreatedAt.IsZero() {
			s.AccountSince = r.Profile.CreatedAt.UTC().Format("2006-01-02")
		}
	}
	return s
}

// pgArray renders a Go slice as the literal a text[] parameter takes. Every
// element is quoted and escaped, so a collector name is a value and never
// part of the syntax around it.
func pgArray(in []string) string {
	var b strings.Builder
	b.WriteByte('{')
	for i, v := range in {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteByte('"')
		b.WriteString(strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(v))
		b.WriteByte('"')
	}
	b.WriteByte('}')
	return b.String()
}

// Saved is what one write did.
type Saved struct {
	// ID is what the scan is stored under.
	ID int64
	// Replaced is how many scans of that account this write removed, which is
	// one whenever the account had been scanned here before and zero the
	// first time. It is reported because it is the one thing the store ever
	// removes on its own, and whoever published should be told that the scan
	// that was there is gone.
	Replaced int
}

// Save writes a finished report and says what the write did. The account's
// row is created if it is new, and the scan that was there is removed in the
// same transaction: the store keeps the newest scan of an account and nothing
// older, and a serverless deployment has no scheduler to tidy up on, so it
// tidies as it writes.
//
// A store with a ceiling asks what it holds first. A scan of an account it
// does not already keep is refused with ErrFull when it would not fit, before
// anything is written. A scan of an account it already keeps is always
// written. ceiling.go has the reasoning for both.
//
// A report whose target is not a login is refused: the address a stored scan
// is served at is its login, and a row that cannot be addressed is a row
// nobody can reach or ask to have removed.
func (s *Store) Save(ctx context.Context, r *model.Report) (Saved, error) {
	if !s.ready() {
		return Saved{}, ErrNotConfigured
	}
	login := strings.TrimSpace(r.Target)
	if !ValidLogin(login) {
		return Saved{}, fmt.Errorf("pgstore: %q is not a login a scan can be stored under", clip(login, 40))
	}
	plain, packed, err := deflate(r)
	if err != nil {
		return Saved{}, err
	}
	summary, err := json.Marshal(summarise(r))
	if err != nil {
		return Saved{}, fmt.Errorf("pgstore: the summary could not be encoded: %w", err)
	}

	// Asked only when there is a ceiling to hold the answer against, and
	// before anything is written, so a refusal leaves the store exactly as it
	// was. A store that cannot say what it holds does not write blind: the
	// failure is returned, as the write's own would be a moment later.
	//
	// An account the store already keeps is never refused: its own older scan
	// goes in the same transaction, so the write takes away about as much as
	// it adds and cannot run the store away from its ceiling.
	if s.ceiling > 0 {
		held, kept, err := s.room(ctx, login)
		if err != nil {
			return Saved{}, err
		}
		if !kept && held+int64(len(packed)) > s.ceiling {
			return Saved{}, &FullError{Held: held, Ceiling: s.ceiling, Asked: int64(len(packed))}
		}
	}

	collectors, anonymous := []string{}, false
	if r.Plan != nil {
		if r.Plan.Collectors != nil {
			collectors = r.Plan.Collectors
		}
		anonymous = r.Plan.Anonymous
	}
	started, finished := r.StartedAt, r.FinishedAt
	if started.IsZero() {
		started = time.Now().UTC()
	}
	if finished.IsZero() {
		finished = started
	}
	name, avatar := "", ""
	if r.Profile != nil {
		name, avatar = r.Profile.Name, r.Profile.AvatarURL
	}

	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()

	// One batch, so a half written scan cannot exist: either the account
	// row, the scan and the trim all happen, or none of them does.
	results, err := s.c.Batch(ctx, []statement{
		// COALESCE keeps the name already there when this scan has none,
		// so an older scan written after a newer one cannot blank it.
		{Query: `INSERT INTO profiles (login, display_name, avatar_url, scan_count)
		         VALUES ($1, NULLIF($2,''), NULLIF($3,''), 1)
		         ON CONFLICT (login) DO UPDATE SET
		           display_name = COALESCE(NULLIF(EXCLUDED.display_name,''), profiles.display_name),
		           avatar_url   = COALESCE(NULLIF(EXCLUDED.avatar_url,''),   profiles.avatar_url),
		           scan_count   = profiles.scan_count + 1,
		           updated_at   = now()`,
			Params: []any{login, name, avatar}},
		{Query: `INSERT INTO scans (login, kind, schema_ver, started_at, finished_at, anonymous,
		                            collectors, gap_count, report_gzip, report_bytes, summary)
		         VALUES ($1,'scan',$2,$3,$4,$5,$6::text[],$7,decode($8,'hex'),$9,$10::jsonb)
		         RETURNING id`,
			Params: []any{login, r.Schema, started.UTC().Format(time.RFC3339Nano), finished.UTC().Format(time.RFC3339Nano),
				anonymous, pgArray(collectors), r.Gaps(), hex.EncodeToString(packed), len(plain), string(summary)}},
		// Everything of this account but the newest, which is the scan just
		// written. In the same transaction as the write, so the store never
		// holds two scans of an account even for an instant, and a write that
		// fails removes nothing.
		{Query: `DELETE FROM scans WHERE login = $1 AND id NOT IN (
		           SELECT id FROM scans WHERE login = $1 ORDER BY created_at DESC, id DESC LIMIT $2)`,
			Params: []any{login, keepPerAccount}},
	})
	if err != nil {
		return Saved{}, err
	}
	if len(results) < 3 || len(results[1].Rows) == 0 {
		return Saved{}, fmt.Errorf("pgstore: the scan was written but its id did not come back")
	}
	return Saved{ID: results[1].Rows[0].int64("id"), Replaced: results[2].RowCount}, nil
}

// revisionColumn is a number that moves whenever the account's own row is
// written: when a scan of it is saved, and when its page is published or
// taken back. An answer about a stored scan carries two things that are the
// account's and not the scan's, the published flag and the display name, and
// every write that can change either sets updated_at. Marking a read does
// not, which is what keeps a read from making every copy of the page look
// out of date.
//
// It is read as a whole number of microseconds, all the precision the column
// has, so nothing depends on how a timestamp happens to be spelled as text.
const revisionColumn = `COALESCE((extract(epoch FROM p.updated_at) * 1000000)::bigint, 0) AS revision`

// infoColumns is every column a ScanInfo is built from, in one place so the
// queries that read one cannot drift apart.
const infoColumns = `s.id, s.login::text AS login, s.kind, s.started_at, s.finished_at, s.created_at,
	s.anonymous, s.collectors::text AS collectors, s.gap_count, s.report_bytes, s.summary::text AS summary,
	COALESCE(p.published,false) AS published, COALESCE(p.display_name,'') AS display_name,
	` + revisionColumn + `, p.last_read_at`

func readInfo(r row) ScanInfo {
	in := ScanInfo{
		ID: r.int64("id"), Login: r.text("login"), Kind: r.text("kind"),
		StartedAt: r.stamp("started_at"), FinishedAt: r.stamp("finished_at"),
		CreatedAt: r.stamp("created_at"), Anonymous: r.boolean("anonymous"),
		Collectors: r.textArray("collectors"), Gaps: r.num("gap_count"),
		ReportBytes: r.num("report_bytes"), Published: r.boolean("published"),
		DisplayName: r.text("display_name"),
		Revision:    r.int64("revision"), LastReadAt: r.stamp("last_read_at"),
	}
	// A summary that cannot be read is not a failure: it is a listing
	// detail, and the scan itself is still there to be opened.
	_ = json.Unmarshal([]byte(r.text("summary")), &in.Summary)
	return in
}

// ScanHead is what tells one answer about a stored scan from another, without
// the report: which scan it is, whether the account is published, and the
// account row's revision. A reader's copy is checked against it, so a copy
// that is still current costs one small row and not a report (issue #45:
// measured, a report is 1.8 MB to send and the newest one was read from the
// database for every reader).
type ScanHead struct {
	ID        int64
	Published bool
	Revision  int64
}

// Head is the head of a scan that was read with its report, so the two ways
// of learning it can be compared and can never be built differently.
func (in ScanInfo) Head() ScanHead {
	return ScanHead{ID: in.ID, Published: in.Published, Revision: in.Revision}
}

// pick is the part of a lookup that chooses an account's scan. There is only
// ever one, so this is the account and a LIMIT that says so, and it is in one
// place so that Head and the read it stands in for can never disagree.
//
// The ORDER BY is not superfluous. The trim that leaves one scan runs in the
// same transaction as the write that adds one, so a reader never sees two,
// but a row left behind by a database restored from elsewhere would otherwise
// be chosen at the planner's whim rather than by being the newest.
const pick = `WHERE s.login = $1 ORDER BY s.created_at DESC, s.id DESC LIMIT 1`

// Head answers which scan a read would return, and nothing of the scan
// itself.
//
// It names three small columns and never the report, so the megabytes behind
// that column are not fetched, inflated or sent.
func (s *Store) Head(ctx context.Context, login string) (ScanHead, error) {
	if !s.ready() {
		return ScanHead{}, ErrNotConfigured
	}
	if !ValidLogin(login) {
		return ScanHead{}, ErrNoRow
	}
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	r, err := s.c.QueryOne(ctx, `SELECT s.id, COALESCE(p.published,false) AS published, `+revisionColumn+`
		FROM scans s LEFT JOIN profiles p ON p.login = s.login `+pick, login)
	if err != nil {
		return ScanHead{}, err
	}
	return ScanHead{ID: r.int64("id"), Published: r.boolean("published"), Revision: r.int64("revision")}, nil
}

// readEvery is how often, at most, a read of one account is written down.
//
// A day. The stamp exists to tell an account nobody has opened in months from
// one somebody reads (issue #47), and for that a day is as fine as it needs
// to be. It is also what keeps a read from being a write: a page read a
// thousand times in a day costs one small update, not a thousand.
const readEvery = 24 * time.Hour

// readDue reports whether a read should be written down, given the last one
// that was. A zero time is an account no read was ever recorded for.
func readDue(last, now time.Time) bool {
	return last.IsZero() || now.Sub(last) >= readEvery
}

// MarkRead writes down that a scan of an account was just read, at most once
// a day for each account.
//
// It is given the ScanInfo the read itself returned, which carries the stamp
// as it stood at that moment, so the ordinary case (already marked today)
// costs no request at all. The statement carries the same condition: two
// instances serving the same account at the same moment write once between
// them, and a caller with a stale idea of the stamp still cannot write more
// than once a day.
//
// updated_at is left alone on purpose. It is the account row's revision (see
// revisionColumn) and the order of the published listing, and neither should
// move because somebody looked.
//
// What counts as a read is the caller's to decide. This only makes it cheap,
// and a caller should treat a failure here as nothing: a read that could not
// be written down is still a read.
func (s *Store) MarkRead(ctx context.Context, in ScanInfo) error {
	if !s.ready() {
		return ErrNotConfigured
	}
	if !ValidLogin(in.Login) || !readDue(in.LastReadAt, time.Now()) {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	_, err := s.c.Exec(ctx, `UPDATE profiles SET last_read_at = now()
		WHERE login = $1
		  AND (last_read_at IS NULL OR last_read_at < now() - ($2::double precision * interval '1 second'))`,
		in.Login, readEvery.Seconds())
	return err
}

// Latest returns the stored scan of a login, with its report. There is only
// ever one: see keepPerAccount.
func (s *Store) Latest(ctx context.Context, login string) (ScanInfo, *model.Report, error) {
	if !s.ready() {
		return ScanInfo{}, nil, ErrNotConfigured
	}
	if !ValidLogin(login) {
		return ScanInfo{}, nil, ErrNoRow
	}
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()

	r, err := s.c.QueryOne(ctx, `SELECT `+infoColumns+`, encode(s.report_gzip,'hex') AS report
		FROM scans s LEFT JOIN profiles p ON p.login = s.login `+pick, login)
	if err != nil {
		return ScanInfo{}, nil, err
	}
	in := readInfo(r)
	blob, err := hex.DecodeString(r.text("report"))
	if err != nil {
		return in, nil, fmt.Errorf("pgstore: the stored report could not be read back")
	}
	report, err := inflate(blob)
	if err != nil {
		return in, nil, err
	}
	return in, report, nil
}

// deflate encodes a report and compresses it the way every row that holds one
// stores it, and returns both forms: the plain bytes, whose length is the
// report_bytes column, and the compressed bytes that go into report_gzip.
//
// Both caps are applied here rather than at each caller, so a finished scan
// and a run's half finished report cannot come to hold different ideas of how
// large a report may be.
func deflate(r *model.Report) (plain, packed []byte, err error) {
	plain, err = json.Marshal(r)
	if err != nil {
		return nil, nil, fmt.Errorf("pgstore: the report could not be encoded: %w", err)
	}
	if len(plain) > maxReportPlain {
		return nil, nil, ErrTooLarge
	}
	var buf bytes.Buffer
	zw, _ := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	if _, err := zw.Write(plain); err != nil {
		return nil, nil, fmt.Errorf("pgstore: the report could not be compressed: %w", err)
	}
	if err := zw.Close(); err != nil {
		return nil, nil, fmt.Errorf("pgstore: the report could not be compressed: %w", err)
	}
	if buf.Len() > maxReportGzip {
		return nil, nil, ErrTooLarge
	}
	return plain, buf.Bytes(), nil
}

// inflate reads a stored report back. The reader is capped, so a row that
// inflates to something enormous, however it came to be there, cannot
// exhaust the process reading it.
func inflate(blob []byte) (*model.Report, error) {
	zr, err := gzip.NewReader(bytes.NewReader(blob))
	if err != nil {
		return nil, fmt.Errorf("pgstore: the stored report could not be read: %w", err)
	}
	defer zr.Close()
	plain, err := io.ReadAll(io.LimitReader(zr, maxReportPlain+1))
	if err != nil {
		return nil, fmt.Errorf("pgstore: the stored report could not be read: %w", err)
	}
	if len(plain) > maxReportPlain {
		return nil, ErrTooLarge
	}
	report, err := model.Decode(plain)
	if err != nil {
		return nil, fmt.Errorf("pgstore: the stored report could not be read: %w", err)
	}
	return &report, nil
}

// Profile is one account the store knows about.
type Profile struct {
	Login       string    `json:"login"`
	DisplayName string    `json:"display_name,omitempty"`
	AvatarURL   string    `json:"avatar_url,omitempty"`
	FirstSeen   time.Time `json:"first_seen"`
	// UpdatedAt is when the account's own row was last written, which moves
	// when a page is published as well as when a scan is saved. LastScanned
	// is when the scan behind the page finished, which is what a reader of
	// the listing is being shown. The two are different moments and the
	// listing must show the second: see ListProfiles.
	UpdatedAt   time.Time `json:"updated_at"`
	LastScanned time.Time `json:"last_scanned"`
	ScanCount   int       `json:"scan_count"`
	Published   bool      `json:"published"`
}

// ListProfiles returns the accounts the store holds, most recently scanned
// first. publishedOnly leaves out the ones nobody published.
//
// The order and the date both come from the scans themselves and not from
// profiles.updated_at. That column moves when a page is published or taken
// back as well as when a scan is saved, so a listing built on it shows the
// moment the row was last written and calls it the scan's date. Measured on
// the live deployment: an account scanned at 10:05 and republished at 19:06
// was listed as 19:06, under a line that says each entry is a scan as it
// stood on its date.
//
// The join is on the scans, so an account whose scan is gone is not listed:
// a row nothing can be read behind is not a page.
func (s *Store) ListProfiles(ctx context.Context, limit int, publishedOnly bool) ([]Profile, error) {
	if !s.ready() {
		return nil, ErrNotConfigured
	}
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	q := `SELECT p.login::text AS login, COALESCE(p.display_name,'') AS display_name,
	             COALESCE(p.avatar_url,'') AS avatar_url,
	             p.first_seen, p.updated_at, p.scan_count, p.published,
	             max(s.finished_at) AS last_scanned
	      FROM profiles p JOIN scans s ON s.login = p.login`
	if publishedOnly {
		q += ` WHERE p.published`
	}
	q += ` GROUP BY p.login ORDER BY max(s.finished_at) DESC, p.login LIMIT $1`
	rows, err := s.c.Query(ctx, q, limit)
	if err != nil {
		return nil, err
	}
	out := make([]Profile, 0, len(rows))
	for _, r := range rows {
		out = append(out, Profile{
			Login: r.text("login"), DisplayName: r.text("display_name"),
			AvatarURL: r.text("avatar_url"), FirstSeen: r.stamp("first_seen"),
			UpdatedAt: r.stamp("updated_at"), LastScanned: r.stamp("last_scanned"),
			ScanCount: r.num("scan_count"), Published: r.boolean("published"),
		})
	}
	return out, nil
}

// SetPublished marks an account's page as one that may be linked and
// indexed, or takes that back.
func (s *Store) SetPublished(ctx context.Context, login string, published bool) error {
	if !s.ready() {
		return ErrNotConfigured
	}
	if !ValidLogin(login) {
		return ErrNoRow
	}
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	n, err := s.c.Exec(ctx, `UPDATE profiles SET published = $2, updated_at = now() WHERE login = $1`, login, published)
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNoRow
	}
	return nil
}

// Delete removes an account and every scan of it. This is the removal route
// a published page has to have, so it really deletes rather than hiding: the
// foreign key takes the scans with the profile.
func (s *Store) Delete(ctx context.Context, login string) error {
	if !s.ready() {
		return ErrNotConfigured
	}
	if !ValidLogin(login) {
		return ErrNoRow
	}
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	n, err := s.c.Exec(ctx, `DELETE FROM profiles WHERE login = $1`, login)
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNoRow
	}
	return nil
}

// clip shortens a string for an error message.
func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}
