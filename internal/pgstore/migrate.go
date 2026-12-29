package pgstore

import (
	"context"
	"fmt"
)

// migration is one numbered step. Steps are applied in order, each inside a
// transaction, and a step that has already been applied is skipped.
//
// A step is never edited once it has run anywhere: a database that applied
// the old text would not be fixed by changing it here. A correction is a new
// step.
type migration struct {
	version int
	note    string
	stmts   []string
}

// migrations is the whole schema, as the steps that build it.
var migrations = []migration{
	{
		version: 1,
		note:    "profiles and scans",
		stmts: []string{
			`CREATE EXTENSION IF NOT EXISTS citext`,

			`CREATE TABLE IF NOT EXISTS schema_migrations (
			  version     integer PRIMARY KEY,
			  applied_at  timestamptz NOT NULL DEFAULT now(),
			  note        text NOT NULL
			)`,

			// A login is case insensitive, as GitHub's own are, so citext
			// and not text: "SondT99" and "sondt99" are one account and
			// must not become two rows.
			//
			// The check is GitHub's own rule for a login, written out: one
			// to thirty nine characters, letters and digits, hyphens
			// allowed between them but never doubled, leading or trailing.
			// It is in the database and not only in Go because a row can
			// be written by anything holding the credential.
			`CREATE TABLE IF NOT EXISTS profiles (
			  login        citext PRIMARY KEY,
			  display_name text,
			  avatar_url   text,
			  first_seen   timestamptz NOT NULL DEFAULT now(),
			  updated_at   timestamptz NOT NULL DEFAULT now(),
			  scan_count   integer NOT NULL DEFAULT 0,
			  published    boolean NOT NULL DEFAULT false,
			  CONSTRAINT profiles_login_shape CHECK (
			    length(login::text) BETWEEN 1 AND 39
			    AND login::text ~ '^[A-Za-z0-9](?:[A-Za-z0-9]|-(?=[A-Za-z0-9])){0,38}$'
			  )
			)`,

			// The report is stored gzipped. Measured on a real scan: 2.1 MB
			// of JSON, 0.33 MB compressed, and a listing never needs any of
			// it, which is what summary is for.
			`CREATE TABLE IF NOT EXISTS scans (
			  id            bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
			  login         citext NOT NULL REFERENCES profiles(login) ON DELETE CASCADE,
			  kind          text NOT NULL DEFAULT 'scan',
			  schema_ver    integer NOT NULL,
			  started_at    timestamptz NOT NULL,
			  finished_at   timestamptz NOT NULL,
			  anonymous     boolean NOT NULL DEFAULT false,
			  collectors    text[] NOT NULL DEFAULT '{}',
			  gap_count     integer NOT NULL DEFAULT 0,
			  report_gzip   bytea NOT NULL,
			  report_bytes  integer NOT NULL,
			  summary       jsonb NOT NULL DEFAULT '{}'::jsonb,
			  created_at    timestamptz NOT NULL DEFAULT now(),
			  CONSTRAINT scans_kind CHECK (kind IN ('scan','repo_history')),
			  CONSTRAINT scans_size CHECK (report_bytes > 0 AND octet_length(report_gzip) <= 8388608)
			)`,

			`CREATE INDEX IF NOT EXISTS scans_login_newest ON scans (login, created_at DESC, id DESC)`,
			`CREATE INDEX IF NOT EXISTS scans_newest ON scans (created_at DESC)`,
		},
	},
	{
		// The store has to be able to say which account to let go of first
		// when it is full (issue #47), and until this step it recorded
		// nothing about reads at all.
		//
		// The column is nullable and has no default, on purpose twice over.
		// Added that way it is a change to the catalogue alone: no row is
		// rewritten and the table is locked only for the instant that takes,
		// which is what makes it safe on a database that is serving readers
		// and already holds real rows. And null is the true value for every
		// row that was there before: nobody wrote down when those accounts
		// were last read, so "not recorded" must not be stored as a date.
		//
		// Nothing older breaks either. A build from before this step names
		// its columns in every statement, so it reads and writes a table with
		// one more column exactly as it did.
		version: 2,
		note:    "when an account was last read",
		stmts: []string{
			`ALTER TABLE profiles ADD COLUMN IF NOT EXISTS last_read_at timestamptz`,
		},
	},
	{
		// An account has to be able to say that /{login} is its own, because
		// the hand written list of logins is safe and does not scale past the
		// people the owner knows (issue #46). The proof is a string this
		// deployment issues and the account publishes on GitHub, and this is
		// where the string waits in between.
		//
		// It is its own table and not a column on profiles, because a claim is
		// normally made before there is a profile row at all: the route proves
		// control first and runs the scan after. There is no foreign key for
		// the same reason, and because removing an account's page is not a
		// reason to lose the record that its holder proved who they are.
		//
		// Nothing older breaks: a build from before this step never names this
		// table, and a deployment that never turns claiming on has an empty one.
		version: 3,
		note:    "claims, so an account can prove its own page",
		stmts: []string{
			// The same citext and the same written out rule as profiles: one
			// account is one row whatever case the login is asked for in, and a
			// name that cannot be a GitHub login cannot be written by anything
			// holding the credential.
			//
			// The token is checked in the database too, so a row can only ever
			// hold a string of the shape this code issues. It is stored as it
			// is and not hashed on purpose: it is published on a public gist by
			// design, so it is not a secret, and a hash could not be recognised
			// in what GitHub hands back.
			`CREATE TABLE IF NOT EXISTS claims (
			  login       citext PRIMARY KEY,
			  token       text NOT NULL,
			  issued_at   timestamptz NOT NULL DEFAULT now(),
			  expires_at  timestamptz NOT NULL,
			  verified_at timestamptz,
			  CONSTRAINT claims_login_shape CHECK (
			    length(login::text) BETWEEN 1 AND 39
			    AND login::text ~ '^[A-Za-z0-9](?:[A-Za-z0-9]|-(?=[A-Za-z0-9])){0,38}$'
			  ),
			  CONSTRAINT claims_token_shape CHECK (token ~ '^gosint-[A-Z2-7]{32}$')
			)`,

			// One row per login is the whole of the table's size, and every
			// write clears out what expired long ago, so this index is for the
			// clearing out and not for a reader: without it that statement
			// walks every row each time a string is issued.
			`CREATE INDEX IF NOT EXISTS claims_expiry ON claims (expires_at)`,
		},
	},
	{
		// Where a scan running from the page keeps its half finished report
		// between steps (issue #51).
		//
		// Until this step the browser held it and handed it back with each
		// request, which is why a scan run from the page could never be
		// stored: nothing on the server could tell a report its own
		// collectors produced from one the caller wrote. With the partial
		// report waiting here instead, the finished report never leaves this
		// process, and storing it needs no trust in anybody.
		//
		// It is its own table and has no foreign key to profiles, for the
		// same reason claims has none: a run exists before there is anything
		// stored for the account, and most runs never become a stored scan at
		// all.
		//
		// Nothing older breaks: a build from before this step never names
		// this table, and the step that posts a report back still works, so a
		// page served from an older build goes on driving a scan the way it
		// always did.
		version: 4,
		note:    "runs, so a scan from the page is the server's own",
		stmts: []string{
			// The id is the only thing that lets a caller go on with a run, so
			// it is minted the way a claim string is and the column holds the
			// same written out shape. It is not a secret about the account:
			// everything a run holds is public data about a public account,
			// and all the id can do is continue a scan the holder started.
			//
			// step is how many collectors have finished, so it is also the
			// index of the next one to run. The report is stored gzipped,
			// exactly as a finished scan is, and may be empty bytes before the
			// first collector returns.
			`CREATE TABLE IF NOT EXISTS runs (
			  id           text PRIMARY KEY,
			  login        citext NOT NULL,
			  step         integer NOT NULL DEFAULT 0,
			  anonymous    boolean NOT NULL DEFAULT false,
			  started_at   timestamptz NOT NULL DEFAULT now(),
			  updated_at   timestamptz NOT NULL DEFAULT now(),
			  expires_at   timestamptz NOT NULL,
			  report_gzip  bytea NOT NULL DEFAULT ''::bytea,
			  report_bytes integer NOT NULL DEFAULT 0,
			  CONSTRAINT runs_id_shape CHECK (id ~ '^gosintrun-[A-Z2-7]{32}$'),
			  CONSTRAINT runs_login_shape CHECK (
			    length(login::text) BETWEEN 1 AND 39
			    AND login::text ~ '^[A-Za-z0-9](?:[A-Za-z0-9]|-(?=[A-Za-z0-9])){0,38}$'
			  ),
			  CONSTRAINT runs_step CHECK (step >= 0 AND step <= 200),
			  CONSTRAINT runs_size CHECK (report_bytes >= 0 AND octet_length(report_gzip) <= 8388608)
			)`,

			// For the clearing out, and for the count that bounds how many
			// runs may be live at once. Neither is a reader's query: a run is
			// only ever looked up by its own primary key.
			`CREATE INDEX IF NOT EXISTS runs_expiry ON runs (expires_at)`,
		},
	},
	{
		// Why a scan that stopped short stopped.
		//
		// A hosted scan is driven from the page, so when a step is refused
		// the page is the only one told why: the refusal is the answer to
		// its request, and with run state the report never leaves this
		// server, so the gap the page writes with the reason in it is thrown
		// away with the browser's copy at the end. A reading that got
		// through one collector of twenty seven was kept with twenty six
		// gaps saying a part is missing and nothing at all about what
		// stopped it, which reads exactly like an account with nothing to
		// find. Measured on this deployment: four such readings in one
		// minute, all four unexplainable afterwards.
		//
		// The column holds this server's own words for the step it refused.
		// finishRun turns them into the one gap that says why the rest is
		// missing. Every advance clears it, so what it holds always belongs
		// to the step the run is sitting at now.
		//
		// Nullable with no default, like last_read_at: a change to the
		// catalogue alone, no row rewritten, and null is the true value for
		// every run that was there before.
		version: 5,
		note:    "why a run stopped",
		stmts: []string{
			`ALTER TABLE runs ADD COLUMN IF NOT EXISTS stopped text`,
		},
	},
	{
		version: 6,
		note:    "what a scan found, as one fingerprint",
		stmts: []string{
			// Null on every row written before this step, and null is
			// equal to nothing in SQL, so a scan from before it is never
			// mistaken for an unchanged one and nothing already kept is
			// disturbed.
			`ALTER TABLE scans ADD COLUMN IF NOT EXISTS digest text`,
			// The question asked of it is always "this account, this
			// fingerprint, since this moment", which is the order the
			// index is in.
			`CREATE INDEX IF NOT EXISTS scans_login_digest_idx ON scans (login, digest, created_at DESC)`,
		},
	},
	{
		version: 7,
		note:    "a claim's private half, so a published string is not an authenticator",
		stmts: []string{
			// Null on every claim issued before this step. A claim with no
			// secret cannot be used to remove or republish a page: see
			// Claim.Authenticates. Null and not a default, because a
			// default would be a secret everybody shares.
			`ALTER TABLE claims ADD COLUMN IF NOT EXISTS secret text`,
			`ALTER TABLE claims DROP CONSTRAINT IF EXISTS claims_secret_shape`,
			`ALTER TABLE claims ADD CONSTRAINT claims_secret_shape CHECK (secret IS NULL OR secret ~ '^gosint-[A-Z2-7]{32}$')`,
		},
	},
}

// migrateLock is the advisory lock two instances contend for. Two serverless
// functions can start at the same moment and must not both migrate: the
// second waits, then finds the step already applied and does nothing.
const migrateLock = 8163412977001

// Migrate brings the database up to the newest step. It is safe to call from
// every instance at every start: it takes an advisory lock, applies only the
// steps that are missing, and does nothing at all when there are none.
//
// Every step is one batch, which the transport runs as one transaction: if
// any statement of a step fails, none of that step is applied and the step
// is not recorded. The lock is taken inside the same batch and released by
// the transaction ending, so an instance that dies mid step leaves neither a
// half applied step nor a lock nobody will release.
func (s *Store) Migrate(ctx context.Context) error {
	if !s.ready() {
		return ErrNotConfigured
	}
	// Not longer than the HTTP client will wait, which is what actually
	// cuts the request off: asking for more here only described a patience
	// nothing had.
	ctx, cancel := context.WithTimeout(ctx, httpTimeout)
	defer cancel()

	done, err := s.applied(ctx)
	if err != nil {
		// The first run has no table to read, which is not a failure: the
		// first step creates it, and a real failure shows up there.
		done = map[int]bool{}
	}
	for _, m := range migrations {
		if done[m.version] {
			continue
		}
		stmts := make([]statement, 0, len(m.stmts)+2)
		// pg_advisory_xact_lock releases when the transaction ends, however
		// it ends. A plain pg_advisory_lock would outlive a function that
		// was killed.
		stmts = append(stmts, statement{Query: `SELECT pg_advisory_xact_lock($1)`, Params: []any{migrateLock}})
		for _, q := range m.stmts {
			stmts = append(stmts, statement{Query: q})
		}
		stmts = append(stmts, statement{
			Query:  `INSERT INTO schema_migrations (version, note) VALUES ($1, $2) ON CONFLICT (version) DO NOTHING`,
			Params: []any{m.version, m.note},
		})
		if _, err := s.c.Batch(ctx, stmts); err != nil {
			return fmt.Errorf("pgstore: step %d (%s) was not applied: %w", m.version, m.note, err)
		}
	}
	return nil
}

// applied reads which steps the database already has.
func (s *Store) applied(ctx context.Context) (map[int]bool, error) {
	rows, err := s.c.Query(ctx, `SELECT version FROM schema_migrations`)
	if err != nil {
		return nil, err
	}
	out := make(map[int]bool, len(rows))
	for _, r := range rows {
		out[r.num("version")] = true
	}
	return out, nil
}

// Applied returns the steps the database has, newest first. It is for a
// status line and for tests, not for deciding anything.
func (s *Store) Applied(ctx context.Context) ([]int, error) {
	if !s.ready() {
		return nil, ErrNotConfigured
	}
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := s.c.Query(ctx, `SELECT version FROM schema_migrations ORDER BY version DESC`)
	if err != nil {
		return nil, err
	}
	out := make([]int, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.num("version"))
	}
	return out, nil
}

// Newest is the step this build expects the database to have.
func Newest() int {
	if len(migrations) == 0 {
		return 0
	}
	return migrations[len(migrations)-1].version
}
