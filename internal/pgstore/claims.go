package pgstore

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base32"
	"fmt"
	"regexp"
	"time"
)

// This file holds the one thing in the store that is not a finished scan: the
// proof an account gives that /{login} is its own (issue #46).
//
// The deployment has no accounts, no passwords and no session, so the only
// authorisation it can read is one the account publishes itself, which is the
// kind of proof this tool already reads from other services. A claim is a
// random string issued for a login; the account posts it publicly, and
// whoever reads it back from GitHub has established that the holder of that
// login asked for this.
//
// Three decisions are in the table itself:
//
//   - The string is not a secret and is not stored as one. It exists to be
//     published, and knowing it buys nothing: the only thing it can be used
//     for is to show that the account published it. Hashing it would only
//     stop this process from recognising it in what GitHub says.
//   - There is no foreign key to profiles. A claim is normally made before
//     anything at all is stored for the account: the route proves first and
//     scans after, so a claim for a login with no profile row is the ordinary
//     case and not a mistake.
//   - One row per login, and every write clears out what expired long ago. A
//     serverless deployment has no scheduler, so this table tidies as it is
//     written to, exactly as the scans table does.

const (
	// ClaimLife is how long a string stands before it has been proved. It is
	// short because an unproved claim is a row somebody asked for and may
	// never come back for, and because posting a gist takes a minute, not an
	// afternoon.
	ClaimLife = 30 * time.Minute

	// ProofStands is how long a proved claim keeps standing, counted from the
	// last time it was proved.
	//
	// Nothing is ever acted on from this row alone: every action re-reads the
	// string from GitHub in the same request, because an account can change
	// hands and a proof is only as good as its last reading. What this decides
	// is how long the same string keeps being accepted at all. A month is long
	// enough that somebody who published a page is not asked to repeat the
	// dance every week, and short enough that a string a previous holder left
	// behind in a gist stops working within a month of the account changing
	// hands.
	ProofStands = 30 * 24 * time.Hour

	// claimGrace is how long an expired row is left alone before a later write
	// clears it out. Nothing reads an expired row, so the delay costs nothing
	// and keeps a clock that is a little out from removing a claim somebody is
	// in the middle of using.
	claimGrace = 24 * time.Hour
)

// claimTokenShape is what a claim string looks like: a prefix saying what it
// is, so that somebody who finds one in a gist a year later can tell, and 160
// bits in base32.
//
// Base32 and not base64: a claim string is typed into a gist description or
// used as a file name, and the standard base32 alphabet is letters and digits
// only. A slash or a plus sign would not survive either place.
var claimTokenShape = regexp.MustCompile(`^gosint-[A-Z2-7]{32}$`)

const claimTokenPrefix = "gosint-"

// claimTokenBytes is 160 bits of randomness, which is what makes the string
// unguessable. Base32 turns it into exactly 32 characters with no padding.
const claimTokenBytes = 20

// NewClaimToken mints the string an account posts to prove it holds a login.
//
// It comes from crypto/rand and nothing in it is derived from the login: a
// string anybody could work out from the name it is for would prove nothing
// at all, since the whole proof is that only the holder of the account could
// have published this particular string.
func NewClaimToken() (string, error) {
	b := make([]byte, claimTokenBytes)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("pgstore: a claim string could not be made: %w", err)
	}
	return claimTokenPrefix + base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b), nil
}

// ValidClaimToken reports whether a string is one this package issued. It is
// the same rule the column holds as a constraint, so a row cannot be written
// with anything else by anything holding the credential.
func ValidClaimToken(s string) bool { return claimTokenShape.MatchString(s) }

// Claim is one account's live claim on its own address.
type Claim struct {
	Login string `json:"login"`
	// Token is the string the account has to publish. It is public by
	// design: see the note at the top of this file.
	Token string `json:"token"`
	// Secret is the other half, and never leaves this deployment except in
	// the one answer that issues it.
	//
	// The published string proves the account AGREED to the claim: only
	// somebody who can write to it could have put it there. It cannot also
	// prove WHO IS ASKING, because the instructions require it to be world
	// readable, so anybody who reads the gist holds it. With one string
	// doing both jobs a stranger could take down the page or force a
	// rescan, which is a claim this deployment makes about the account
	// being changed by somebody who is not the account.
	//
	// Empty on a claim issued before this existed. Such a claim still
	// identifies an account and is no longer enough to act on one: see
	// Authenticates.
	Secret    string    `json:"-"`
	IssuedAt  time.Time `json:"issued_at"`
	ExpiresAt time.Time `json:"expires_at"`
	// VerifiedAt is when control was last proved, and is zero while it never
	// has been.
	VerifiedAt time.Time `json:"verified_at,omitempty"`
}

// Verified reports whether this claim has ever been proved.
func (c Claim) Verified() bool { return !c.VerifiedAt.IsZero() }

// Authenticates reports whether given is the private half of this claim.
//
// False for a claim with no secret, which is one issued before the two
// halves were told apart. Those still name an account and can no longer be
// acted on: the caller is told to ask for a new string. Failing closed is
// the only safe direction, because the alternative is accepting the
// published half, which is what made a stranger able to act.
//
// Constant time, unlike the comparison of the published half: this one is
// a secret, so the time it takes must not say how much of it is right.
func (c Claim) Authenticates(given string) bool {
	if c.Secret == "" || given == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(c.Secret), []byte(given)) == 1
}

// claimColumns is every column a Claim is read from, in one place so the
// queries that return one cannot drift apart.
const claimColumns = `login::text AS login, token, COALESCE(secret, '') AS secret, issued_at, expires_at, verified_at`

func readClaim(r row) Claim {
	return Claim{
		Login: r.text("login"), Token: r.text("token"), Secret: r.text("secret"),
		IssuedAt: r.stamp("issued_at"), ExpiresAt: r.stamp("expires_at"),
		VerifiedAt: r.stamp("verified_at"),
	}
}

// IssueClaim gives a login a string to publish, and returns the one that is
// live for it.
//
// A login that already has a live claim keeps it: the string handed back is
// the one already standing, with the life it already had. That is what keeps
// asking from being a way to fill the table, and it also means a second
// request cannot quietly invalidate a string the account has already posted
// somewhere. The caller can tell the two apart by comparing the token it
// minted with the one that comes back.
//
// Every expiry is worked out by the database, so nothing depends on the clock
// of the function that happens to be serving the request.
func (s *Store) IssueClaim(ctx context.Context, login, token, secret string) (Claim, error) {
	if !s.ready() {
		return Claim{}, ErrNotConfigured
	}
	if !ValidLogin(login) {
		return Claim{}, ErrNoRow
	}
	if !ValidClaimToken(token) || !ValidClaimToken(secret) {
		return Claim{}, fmt.Errorf("pgstore: that is not a claim string this store issues")
	}
	if token == secret {
		// The whole point is that one is published and the other is not.
		return Claim{}, fmt.Errorf("pgstore: a claim's two halves must not be the same string")
	}
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()

	// One batch, so the tidy, the write and the read back are one moment: two
	// instances issuing for the same login at the same time cannot each think
	// their own string is the live one.
	results, err := s.c.Batch(ctx, []statement{
		{Query: `DELETE FROM claims WHERE expires_at < now() - ($1::double precision * interval '1 second')`,
			Params: []any{claimGrace.Seconds()}},
		// The WHERE on the update is what makes a live claim stand: the row is
		// only replaced once it has expired. ON CONFLICT DO UPDATE with a
		// condition that fails writes nothing at all, which is why the row is
		// read back rather than returned from here.
		{Query: `INSERT INTO claims (login, token, secret, issued_at, expires_at)
		         VALUES ($1, $2, $3, now(), now() + ($4::double precision * interval '1 second'))
		         ON CONFLICT (login) DO UPDATE SET
		           token       = EXCLUDED.token,
		           secret      = EXCLUDED.secret,
		           issued_at   = now(),
		           expires_at  = EXCLUDED.expires_at,
		           verified_at = NULL
		         WHERE claims.expires_at <= now()`,
			Params: []any{login, token, secret, ClaimLife.Seconds()}},
		{Query: `SELECT ` + claimColumns + ` FROM claims WHERE login = $1`, Params: []any{login}},
	})
	if err != nil {
		return Claim{}, err
	}
	if len(results) < 3 || len(results[2].Rows) == 0 {
		return Claim{}, ErrNoRow
	}
	return readClaim(results[2].Rows[0]), nil
}

// LiveClaim returns the claim standing for a login, or ErrNoRow when there is
// none and when the one there has expired. An expired row is never an answer:
// the string in it is no longer one this deployment accepts.
func (s *Store) LiveClaim(ctx context.Context, login string) (Claim, error) {
	if !s.ready() {
		return Claim{}, ErrNotConfigured
	}
	if !ValidLogin(login) {
		return Claim{}, ErrNoRow
	}
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	r, err := s.c.QueryOne(ctx, `SELECT `+claimColumns+` FROM claims WHERE login = $1 AND expires_at > now()`, login)
	if err != nil {
		return Claim{}, err
	}
	return readClaim(r), nil
}

// ProveClaim writes down that control of a login was just proved, and stands
// the claim for ProofStands from now.
//
// It is the caller's job to have read the string back from GitHub first. The
// condition here is only that the claim is still live, so a string that ran
// out while somebody was posting it cannot be proved afterwards.
func (s *Store) ProveClaim(ctx context.Context, login string) (Claim, error) {
	if !s.ready() {
		return Claim{}, ErrNotConfigured
	}
	if !ValidLogin(login) {
		return Claim{}, ErrNoRow
	}
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	r, err := s.c.QueryOne(ctx, `UPDATE claims
		SET verified_at = now(), expires_at = now() + ($2::double precision * interval '1 second')
		WHERE login = $1 AND expires_at > now()
		RETURNING `+claimColumns, login, ProofStands.Seconds())
	if err != nil {
		return Claim{}, err
	}
	return readClaim(r), nil
}

// DropClaim removes a login's claim. It is what removal does after the page
// itself is gone: whoever asked for the page to go asked for every trace of
// it, and a string left behind would keep standing for a month.
func (s *Store) DropClaim(ctx context.Context, login string) error {
	if !s.ready() {
		return ErrNotConfigured
	}
	if !ValidLogin(login) {
		return ErrNoRow
	}
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	n, err := s.c.Exec(ctx, `DELETE FROM claims WHERE login = $1`, login)
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNoRow
	}
	return nil
}
