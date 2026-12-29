package hosted

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/sondt99/gosint/internal/ghclient"
	"github.com/sondt99/gosint/internal/model"
	"github.com/sondt99/gosint/internal/pgstore"
	"github.com/sondt99/gosint/internal/scan"
)

// This file is how an account says that /{login} is its own (issue #46).
//
// The deployment has no accounts and is not going to have any, so the question
// "who decides what stands at an account's address" has only had one answer:
// the owner, by name, in GOSINT_PUBLISH. That is safe and does not scale past
// the people the owner knows. The two obvious ways to open it both fail. Let
// anyone publish anyone and a dossier about a person who had no part in it
// stands at a stable address. Let the page fill it as well and it is worse: a
// hosted scan is handed back by the browser between steps, so nothing on this
// side can tell a report the collectors produced from one a visitor wrote.
//
// What works instead is the kind of proof this tool already reads off other
// services: the account publishes a string this deployment issued, and the
// deployment reads it back with the same client every collector goes through.
// The proof is the authorisation. There is nothing to sign in to, nothing
// stored about a person who never asked, and no report that came from a
// browser: the scan behind a page published this way is run here, from this
// deployment's own collectors and its own credential.
//
// Three rules shape the rest of it:
//
//   - A proof is re-read from GitHub in the same request that relies on it.
//     An account can change hands, and a row in a table saying somebody once
//     proved control is not a proof that they still have it.
//   - Every GitHub request this route makes is made on the deployment's own
//     credential, so every one of them is charged against the visitor's share
//     of the shared allowance, whether it ends in a proof or not.
//   - The whole route is off unless the owner turns it on, so a deployment
//     that wants only the hand written list keeps exactly today's behaviour.

const (
	// claimVar turns this route on. Off unless it is set: see above.
	claimVar = "GOSINT_CLAIM"
	// contactVar is who to write to about a page on this deployment. It is
	// required for claiming and not merely recommended, because a page about
	// an account is largely about the people it works with: the relationship
	// ranking names them and the mentions quote them, and none of them proved
	// anything or was asked. A deployment that publishes at strangers'
	// request owes them an address to write to.
	contactVar = "GOSINT_CONTACT"
)

const (
	// claimIssueCost is what asking for a string costs the visitor. It spends
	// no GitHub request at all, and is charged anyway: the per visitor limit
	// is the only thing between one visitor and a table full of rows nobody
	// will ever come back for.
	claimIssueCost = 1
	// claimProofCost is what reading the proof costs. It is one request to
	// GitHub, and the limit is kept in collector runs, of which one is a
	// handful of requests: the same rounding against the visitor that
	// repoHistoryCost makes. It is charged before the request is made, so a
	// proof that is not found costs exactly what one that is found costs and
	// retrying is not free.
	claimProofCost = 1
	// claimTimeout bounds one database statement made for a visitor here. The
	// same as storedTimeout, and spelled apart from it because the two are not
	// the same decision.
	claimTimeout = 20 * time.Second
)

// Claiming reports whether this deployment lets an account prove its own page.
// Both halves are needed: the switch, and somewhere for the people a page
// names to write to.
func Claiming() bool {
	return turnedOn(os.Getenv(claimVar)) && ContactLine() != ""
}

// ContactLine is who to write to about a page on this deployment, as the
// owner wrote it. It is empty when the owner set none, and claiming is off
// then.
func ContactLine() string { return strings.TrimSpace(os.Getenv(contactVar)) }

// turnedOn reads the environment's idea of yes, the same words hostedMayWrite
// accepts. Anything else is no, including nonsense: a switch nobody set
// deliberately is a switch that is off.
func turnedOn(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "yes":
		return true
	}
	return false
}

// claimStore is what this route needs of the shared database.
//
// It is the handle stored.go already opens once per process, asked for the
// claim queries as well, so claiming does not open a second connection to the
// same database. The interface is here and not there for the same reason that
// one exists at all: the transport underneath pgstore speaks to one host over
// HTTPS and cannot be pointed at a server that exists only in a test.
type claimStore interface {
	IssueClaim(ctx context.Context, login, token, secret string) (pgstore.Claim, error)
	LiveClaim(ctx context.Context, login string) (pgstore.Claim, error)
	ProveClaim(ctx context.Context, login string) (pgstore.Claim, error)
	DropClaim(ctx context.Context, login string) error
	Save(ctx context.Context, r *model.Report) (pgstore.Saved, error)
	SetPublished(ctx context.Context, login string, published bool) error
	Delete(ctx context.Context, login string) error
}

// claimStoreFor is the shared store, asked for the claim queries.
func claimStoreFor(ctx context.Context) (claimStore, error) {
	s, err := storeFor(ctx)
	if err != nil {
		return nil, err
	}
	cs, ok := s.(claimStore)
	if !ok {
		// Unreachable with the store a deployment opens, which answers all of
		// these. It is here so that a test fake missing a method is a refusal
		// and not a panic in front of a visitor.
		return nil, errors.New("the store on this deployment does not keep claims")
	}
	return cs, nil
}

// ClaimIssued is the answer to asking for a string.
type ClaimIssued struct {
	Mode  string `json:"mode"`
	Login string `json:"login"`
	// Publish is the string to put on the account. It is world readable by
	// design: that is how this deployment reads it back.
	//
	// Empty when a claim was already standing for this login: see
	// claimIssue.
	Publish string `json:"publish,omitempty"`
	// Proof is the other half, and is what later requests have to carry. It
	// is sent exactly once, here, and this deployment will not send it
	// again: a string that must be published cannot also be the one that
	// says who is asking, because everybody who reads the gist holds it.
	Proof string `json:"proof,omitempty"`
	// Live says a claim was already standing and this request minted nothing.
	Live bool `json:"live"`
	// Verified says control of this login has already been proved with the
	// string that is standing.
	Verified  bool      `json:"verified"`
	ExpiresAt time.Time `json:"expires_at"`
	// Steps is what to do next, in words, so that a visitor reading the JSON
	// on its own has the whole of it.
	Steps   []string `json:"steps"`
	Contact string   `json:"contact"`
}

// ClaimProved is the answer to proving one.
type ClaimProved struct {
	Mode      string `json:"mode"`
	Login     string `json:"login"`
	Published bool   `json:"published"`
	// ProvedBy is the gist the string was read from, so the answer says what
	// was read and not only that something was.
	ProvedBy string `json:"proved_by,omitempty"`
	// ProofStandsUntil is when this string stops being accepted. Every action
	// re-reads it from GitHub before then, so this is not how long the page
	// stands: it is how long the same string keeps working.
	ProofStandsUntil time.Time `json:"proof_stands_until"`
	ScanID           int64     `json:"scan_id,omitempty"`
	ScannedAt        time.Time `json:"scanned_at,omitempty"`
	Contact          string    `json:"contact"`
	Removal          string    `json:"removal"`
}

// Claim serves /api/claim.
//
//	POST   /api/claim?login=<login>                      issues a string to publish
//	POST   /api/claim?login=<login>&verify=1&proof=<s>    reads it back and publishes the page
//	DELETE /api/claim?login=<login>&proof=<s>             takes the page and every scan of it down
//
// The owner's own route is untouched by any of this: DELETE /api/stored with
// GOSINT_ADMIN_TOKEN still removes any page, proof or no proof.
func Claim(w http.ResponseWriter, r *http.Request) {
	setHeaders(w)
	// Nothing here is a document, and an answer carrying a one time string is
	// the last thing a crawler should hold.
	w.Header().Set("X-Robots-Tag", "noindex")
	switch r.Method {
	case http.MethodPost:
		login, s, ok := claimGate(w, r)
		if !ok {
			return
		}
		if turnedOn(r.URL.Query().Get("verify")) {
			claimProve(w, r, login, s)
			return
		}
		claimIssue(w, r, login, s)
	case http.MethodDelete:
		login, s, ok := claimGate(w, r)
		if !ok {
			return
		}
		claimRemove(w, r, login, s)
	default:
		fail(w, http.StatusMethodNotAllowed,
			"use POST to ask for a string or to prove one, or DELETE to take a page down")
	}
}

// claimGate is what every call to this route has in common: the route being
// on at all, a login that could be one, and a database to work in.
func claimGate(w http.ResponseWriter, r *http.Request) (string, claimStore, bool) {
	if !Claiming() {
		// Said as plainly as the removal route says it: there is nothing a
		// caller could send that would work, and saying so saves them looking
		// for it.
		fail(w, http.StatusForbidden,
			"this deployment does not let an account claim its own page. The accounts it publishes are the ones its owner named")
		return "", nil, false
	}
	// Settled on one spelling here and nowhere else. A login is case
	// insensitive on GitHub and in the store, and the answers on this route
	// carry it back inside addresses and instructions: without this, two
	// callers spelling it differently would be told to publish the same string
	// for what reads as two accounts.
	login := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(r.URL.Query().Get("login"), "@")))
	if !ValidTarget(login) {
		fail(w, http.StatusBadRequest, "login must be a valid GitHub username")
		return "", nil, false
	}
	s, err := claimStoreFor(r.Context())
	if err != nil {
		if storingOff(err) {
			fail(w, http.StatusForbidden,
				"this deployment keeps no scans, so there is nothing for an account to claim here")
			return "", nil, false
		}
		fail(w, http.StatusServiceUnavailable, "the store for kept scans could not be reached: "+pgstore.Safe(err))
		return "", nil, false
	}
	return login, s, true
}

// claimIssue gives a login a string to publish.
//
// No GitHub request is made here, deliberately: asking whether the account
// exists would spend the deployment's allowance on every visitor who typed a
// name, and an account that is not there simply never publishes anything.
//
// A login that already has a live claim keeps it, and this answers with its
// expiry and not with its string. Keeping it is what stops a second request
// from quietly invalidating a string the account has already published, and
// what stops the table filling up. Not handing the string back is a speed
// bump and is not pretending to be more: the string is published on the
// account for anyone to read, which is the whole point of it. What it does
// stop is somebody who never looked at the account using this route to act on
// one. Whoever asked for the string has it, and once it is published its
// holder can read it from their own gist.
func claimIssue(w http.ResponseWriter, r *http.Request, login string, s claimStore) {
	if !charge(w, r, claimIssueCost) {
		return
	}
	token, err := pgstore.NewClaimToken()
	if err != nil {
		fail(w, http.StatusServiceUnavailable, "a string could not be made for this account just now")
		return
	}
	secret, err := pgstore.NewClaimToken()
	if err != nil {
		fail(w, http.StatusServiceUnavailable, "a string could not be made for this account just now")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), claimTimeout)
	defer cancel()

	claim, err := s.IssueClaim(ctx, login, token, secret)
	if err != nil {
		fail(w, http.StatusServiceUnavailable, "that claim could not be written down: "+pgstore.Safe(err))
		return
	}
	out := ClaimIssued{
		Mode: "claim", Login: login,
		Live: claim.Token != token, Verified: claim.Verified(),
		ExpiresAt: claim.ExpiresAt, Contact: ContactLine(),
	}
	if !out.Live {
		out.Publish = claim.Token
		out.Proof = claim.Secret
		out.Steps = claimSteps(login, claim.Token)
	} else {
		out.Steps = []string{
			"A string is already standing for " + login + ", and this did not make a new one. " +
				"Whoever asked for it has it, and if it has already been published on the account it can be read there.",
			"Proving it needs the private half that went out with it, which this deployment keeps no copy of and " +
				"will not send again. Without that half, wait for the standing string to run out and ask for a new pair.",
			"A string that was never proved runs out by itself, and a new one can be asked for then.",
		}
	}
	writeJSON(w, out)
}

// claimSteps is what to do with a string, in words.
func claimSteps(login, token string) []string {
	return []string{
		"There are two strings. Publish the one marked publish; keep the one marked proof to yourself. " +
			"The published one shows the account agreed to this. The private one shows it is you asking, " +
			"and it is sent once and never again, so save it now.",
		"Publish this string on the GitHub account " + login + ": " + token + ". Make a PUBLIC gist whose " +
			"description is the string, or whose file is named after it. The string is read from the gist listing, " +
			"which does not carry file contents, so it has to be in the description or in a file name and not inside a file.",
		"Only the newest 100 gists of an account are read, so put it in a new gist rather than in an old one.",
		"Then come back with POST /api/claim?login=" + login + "&verify=1&proof=<the private string>" +
			". The server reads the gist, and then runs its own scan of the account and publishes it at /" + login + ".",
		"To take the page down again: DELETE /api/claim?login=" + login + "&proof=<the private string>" +
			", with the published string still on the account. That removes the account and every scan of it.",
	}
}

// claimProve reads the string back off the account and publishes the page.
func claimProve(w http.ResponseWriter, r *http.Request, login string, s claimStore) {
	claim, ok := provenNow(w, r, login, s)
	if !ok {
		return
	}
	write, cancel := context.WithTimeout(r.Context(), claimTimeout)
	defer cancel()

	proved, err := s.ProveClaim(write, login)
	if err != nil {
		if errors.Is(err, pgstore.ErrNoRow) {
			// The claim ran out between reading it and writing the proof down,
			// which is a race nobody can do anything about except try again.
			fail(w, http.StatusConflict, "that string ran out while it was being checked. Ask for another one and publish it")
			return
		}
		fail(w, http.StatusServiceUnavailable, "that proof could not be written down: "+pgstore.Safe(err))
		return
	}

	out := ClaimProved{
		Mode: "claim", Login: login, ProvedBy: claim.where,
		ProofStandsUntil: proved.ExpiresAt, Contact: ContactLine(),
		// The private half is not repeated here. It went out once when the
		// pair was issued, and a deployment that echoes it back on every
		// proof turns every answer into another copy of it.
		Removal: "DELETE /api/claim?login=" + login + "&proof=<the private string issued with this claim>" +
			", with the published string still on the account",
	}

	// The scan behind the page is this deployment's own, run here and now. It
	// is the one rule issue #46 does not bend: a report that came back from a
	// browser cannot be told apart from one somebody wrote, so a page an
	// account asked for is filled by the collectors and never by the caller.
	// publishPolicy and GOSINT_HOSTED_WRITE are not consulted for the same
	// reason: they are about a report this process did not produce, and this
	// one never left it.
	//
	// Charged separately and only now. A scan is what /api/scan charges a
	// whole scan for, and charging it before the proof was read would make a
	// mistyped string cost a scan.
	if !charge(w, r, len(scan.Names())) {
		return
	}
	report, code, msg := claimScan(r, login)
	if report == nil {
		// The proof stands, so coming back fills the page. Said with the
		// status the scan itself failed with, because that is what the visitor
		// has to act on.
		fail(w, code, msg+" The proof was accepted and stands, so the page can be filled by asking again.")
		return
	}
	markPublishedByProof(report)
	// A context of its own, because the scan above may have taken minutes and
	// the one the proof was written down under is long gone. The request's
	// clock is what is left, and Budget leaves headroom under the platform's
	// limit for exactly this.
	keep, cancelKeep := context.WithTimeout(r.Context(), claimTimeout)
	defer cancelKeep()
	saved, err := s.Save(keep, report)
	if err != nil {
		if errors.Is(err, pgstore.ErrFull) {
			fail(w, http.StatusInsufficientStorage,
				"this deployment's store for kept scans is full, so it takes no new accounts. Nothing was removed to make room. "+
					"The proof was accepted and stands: write to "+ContactLine()+" if the page should be here")
			return
		}
		fail(w, http.StatusServiceUnavailable, "that scan could not be kept: "+pgstore.Safe(err))
		return
	}
	out.ScanID, out.ScannedAt = saved.ID, report.FinishedAt
	if err := s.SetPublished(keep, login, true); err != nil {
		// The scan is kept and the page is not published, which is the safe
		// way round: an unpublished page carries noindex and is not listed.
		fail(w, http.StatusServiceUnavailable,
			"that scan was kept but its page could not be published, so it is not listed yet: "+pgstore.Safe(err))
		return
	}
	out.Published = true
	writeJSON(w, out)
}

// claimRemove takes a page down for whoever can show the string is still on
// the account. It removes what the owner's own route removes: the account and
// every scan of it, really deleted and not hidden.
func claimRemove(w http.ResponseWriter, r *http.Request, login string, s claimStore) {
	if _, ok := provenNow(w, r, login, s); !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), claimTimeout)
	defer cancel()

	err := s.Delete(ctx, login)
	// The claim goes whichever way that went. Somebody who asked for the page
	// to be gone asked for every trace of it, and a string left standing would
	// keep working for a month.
	if dropErr := s.DropClaim(ctx, login); dropErr != nil && !errors.Is(dropErr, pgstore.ErrNoRow) {
		fail(w, http.StatusServiceUnavailable, "that account's claim could not be removed: "+pgstore.Safe(dropErr))
		return
	}
	switch {
	case errors.Is(err, pgstore.ErrNoRow):
		notStored(w, login)
	case err != nil:
		fail(w, http.StatusServiceUnavailable, "that account could not be removed: "+pgstore.Safe(err))
	default:
		writeJSON(w, map[string]any{"removed": login, "contact": ContactLine()})
	}
}

// proof is a claim that was just read back off the account.
type proof struct {
	pgstore.Claim
	// where is the gist the string was read from.
	where string
}

// provenNow is the check both acting routes make: the string the caller names
// is the one standing for this login, and it is on the account right now.
//
// It reads GitHub every time, on purpose. A proof written down is a record
// that somebody once held the account, and an account can change hands: the
// only thing worth acting on is what is published on it at this moment.
func provenNow(w http.ResponseWriter, r *http.Request, login string, s claimStore) (proof, bool) {
	given := strings.TrimSpace(r.URL.Query().Get("proof"))
	if !pgstore.ValidClaimToken(given) {
		fail(w, http.StatusBadRequest,
			"proof must be the string this deployment issued for this account. Ask for one with POST /api/claim?login="+login)
		return proof{}, false
	}
	// Charged before anything is read, so a proof that is not there costs
	// exactly what one that is there costs.
	if !charge(w, r, claimProofCost) {
		return proof{}, false
	}

	ctx, cancel := context.WithTimeout(r.Context(), claimTimeout)
	defer cancel()
	claim, err := s.LiveClaim(ctx, login)
	switch {
	case errors.Is(err, pgstore.ErrNoRow):
		fail(w, http.StatusNotFound,
			"no string is standing for "+login+" on this deployment. Ask for one with POST /api/claim?login="+login+", publish it, and come back")
		return proof{}, false
	case err != nil:
		fail(w, http.StatusServiceUnavailable, "that claim could not be read: "+pgstore.Safe(err))
		return proof{}, false
	}
	// The private half, in constant time. The published half is on a gist
	// for anyone to read, so taking it as the thing that says who is
	// asking let a stranger take down the page or force a rescan: it shows
	// the account agreed, never that this caller is the account.
	if !claim.Authenticates(given) {
		if claim.Secret == "" {
			fail(w, http.StatusForbidden,
				"the string standing for "+login+" was issued before this deployment told the two halves apart, so it can no longer be acted on. "+
					"It runs out by itself; ask for a new pair then.")
			return proof{}, false
		}
		fail(w, http.StatusForbidden, "that is not the private string standing for "+login+" on this deployment")
		return proof{}, false
	}

	// On the deployment's own credential, never the visitor's: what stands at
	// an address must not depend on who asked for it, and a token of a
	// visitor's own can see things the public cannot.
	client, _, anonymous := sessionFor(onOurOwn(r))
	read, cancelRead := context.WithTimeout(r.Context(), claimTimeout)
	defer cancelRead()
	where, found, err := readProof(read, client, login, claim.Token)
	if err != nil {
		code, msg := explain(err, login, anonymous)
		fail(w, code, msg)
		return proof{}, false
	}
	if !found {
		fail(w, http.StatusForbidden, fmt.Sprintf(
			"that string is not published on %s. It has to be the description of a public gist on that account, "+
				"or the name of a file in one, and only the newest 100 gists are read. A secret gist proves nothing, "+
				"because only a token that can see it could read it.", login))
		return proof{}, false
	}
	return proof{Claim: claim, where: where}, true
}

// claimGist is the part of one gist a proof is read from.
//
// Measured anonymously on 2026-12-12: GET /users/{login}/gists?per_page=100
// answers 200 with no token, and each row carries description, public,
// owner.login, html_url and the files by name. It does NOT carry what is in a
// file: that needs GET /gists/{id}, one more request for every gist, which is
// why a proof is read from a description or a file name and not from a file.
// The whole check is one request.
type claimGist struct {
	Public      bool   `json:"public"`
	Description string `json:"description"`
	HTMLURL     string `json:"html_url"`
	Owner       struct {
		Login string `json:"login"`
	} `json:"owner"`
	Files map[string]struct {
		Filename string `json:"filename"`
	} `json:"files"`
}

// readProof looks for the string on the account and says which gist carried
// it.
//
// What is accepted, and what is not:
//
//   - A PUBLIC gist only. A secret gist proves nothing: nobody but a token
//     that can see it could read it, so it is not something the account said
//     in public. The listing an anonymous caller gets holds no secret gists at
//     all, and this is the backstop for a deployment running on a token, which
//     would be shown its own holder's.
//
//   - A gist OWNED by this login. The listing should hold nobody else's, and
//     a foreign row must not be read as this account speaking.
//
//     A fork is not told apart, and cannot be from here: measured against
//     the live API on 2026-12-29, a row of GET /users/{login}/gists carries
//     no fork_of and no fork flag, so one request cannot say whether a gist
//     began on this account. Telling them apart would mean GET /gists/{id}
//     for every gist, which is what the note above this type exists to
//     avoid. This said it did tell them apart and it never has.
//
//     What makes the gap small is the string itself. It is random, made
//     fresh for each claim, lives thirty minutes, and is handed only to
//     whoever asked for it, so a gist forked onto this account would have to
//     carry a description written before the string existed and guessing it.
//     A fork is still somebody else's words, which is why the rule is worth
//     keeping in view rather than deleting.
//
//   - The string in the description or in a file name. Both are things only
//     somebody who can write to the account could have put there.
func readProof(ctx context.Context, client *ghclient.Client, login, token string) (string, bool, error) {
	var gists []claimGist
	if err := client.GetJSON(ctx, "/users/"+login+"/gists?per_page=100", &gists); err != nil {
		return "", false, err
	}
	for _, g := range gists {
		if !g.Public || !strings.EqualFold(strings.TrimSpace(g.Owner.Login), login) {
			continue
		}
		if strings.Contains(g.Description, token) {
			return g.HTMLURL, true, nil
		}
		for name, f := range g.Files {
			if strings.Contains(name, token) || strings.Contains(f.Filename, token) {
				return g.HTMLURL, true, nil
			}
		}
	}
	return "", false, nil
}

// claimScan runs this deployment's own scan of an account, for the page it
// publishes. It is a variable so that a test can stand in for a scan without a
// GitHub to run one against; claimScanOf, right below, is the real one.
var claimScan = claimScanOf

// claimScanOf runs the scan. It returns nil, and what to tell the visitor,
// when the scan could not be run at all.
func claimScanOf(r *http.Request, login string) (*model.Report, int, string) {
	ctx, cancel := context.WithTimeout(r.Context(), Budget())
	defer cancel()

	client, opts, anonymous := sessionFor(onOurOwn(r))
	report, err := runScan(ctx, client, login, opts)
	if err != nil {
		code, msg := explain(err, login, anonymous)
		return nil, code, msg
	}
	return &report, 0, ""
}

// markPublishedByProof is what every report published through this route
// carries before it is stored.
//
// The contact line goes in the report itself, which is what the page draws and
// what every export carries, so it cannot be lost between here and a reader. A
// page about an account is largely about the people it works with: the
// relationship ranking names them and the mentions quote them, and none of
// them proved anything or was asked. They are owed somewhere to write.
//
// It is a note and not a warning: nothing is missing from the scan.
func markPublishedByProof(report *model.Report) {
	addBoundedNotice(report)
	report.AddNotice(model.KindNote, "hosted",
		"this page stands at the request of the account it is about, which proved it holds the login by publishing a string this deployment issued. "+
			"Write to "+ContactLine()+" about anything on it, including anything it says about somebody else. "+
			"Whoever holds the account can take it down with the same proof, and this deployment's owner can take it down without one")
}

// onOurOwn is the request as this route acts on it: the visitor's own token
// headers taken off.
//
// Every GitHub request here is made on the deployment's credential, so a
// visitor who brings a token of their own is not spending their own allowance
// and must not be let past the shared limit by bringing one. It is also what
// keeps a published page from depending on who asked for it: a token can see
// what the public cannot.
func onOurOwn(r *http.Request) *http.Request {
	stripped := r.Clone(r.Context())
	stripped.Header.Del("X-GitHub-Token")
	stripped.Header.Del("Authorization")
	return stripped
}

// charge counts a request on this route against the visitor's share of the
// deployment's shared allowance.
func charge(w http.ResponseWriter, r *http.Request, cost int) bool {
	return admit(w, onOurOwn(r), cost)
}
