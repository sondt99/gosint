package collect

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/sondt99/gosint/internal/limiter"
)

// plainAddress is deliberately narrow. The address is written into a search
// query, so anything that could add a qualifier or split the query (a space,
// a colon, a quote) must not get through.
var plainAddress = regexp.MustCompile(`^[A-Za-z0-9._%+-]+@[A-Za-z0-9-]+(\.[A-Za-z0-9-]+)+$`)

// relAddressFromTrailer returns the address of a Co-authored-by trailer when
// it is an ordinary one, lower cased, and "" otherwise.
func relAddressFromTrailer(trailer string) string {
	addr := strings.TrimSpace(trailer)
	if m := coAuthorTrailer.FindStringSubmatch(trailer); len(m) == 3 {
		addr = strings.TrimSpace(m[2])
	}
	if !plainAddress.MatchString(addr) {
		return ""
	}
	return strings.ToLower(addr)
}

// A tool that writes or helps write commits signs them with a Co-authored-by
// trailer naming an account of its own. That account is not a person the
// target works with, and ranked as one it came out on top: on a real scan the
// closest collaborator of 451 was a coding assistant.
//
// GitHub has no field that says an account is a tool, so the list is short
// and every entry in it was measured, on 2026-12-11, the same way: the vendor
// commits under an address at its own domain, and GitHub attributes commits
// from that address to the account. GitHub only does that for an address the
// account has verified, so the attribution is proof the vendor controls it.
// A name or a company on a profile would not be: those are whatever the
// owner typed.
//
// An entry is added by repeating that measurement, not by recognising a name.
var toolAccounts = map[string]struct {
	name    string
	address string
}{
	// 32,357,172 public commits attributed.
	"claude": {"Claude", "noreply@anthropic.com"},
	// 3,058,823 public commits attributed.
	"cursoragent": {"Cursor Agent", "cursoragent@cursor.com"},
	// Measured differently, and by GitHub's own word: the account with this
	// id answers with type "Bot". Its login is the one app login that
	// carries no "[bot]", so the check below would take it for a person.
	"copilot": {"Copilot", "198982749+copilot@users.noreply.github.com"},
}

// toolByAddress is toolAccounts by the address the tool commits under, so a
// trailer written with it is recognised without spending a search on it.
var toolByAddress = func() map[string]string {
	out := make(map[string]string, len(toolAccounts))
	for login, t := range toolAccounts {
		out[t.address] = login
	}
	return out
}()

// toolName says whether a login belongs to a tool, and what to call it. An
// account GitHub itself marks as an app, by the "[bot]" on its login, is one
// by GitHub's own word.
func toolName(login string) (string, bool) {
	key := strings.ToLower(login)
	if t, ok := toolAccounts[key]; ok {
		return t.name, true
	}
	if strings.HasSuffix(key, "[bot]") {
		return login, true
	}
	return "", false
}

// appTrailer matches the privacy address of a GitHub App, which carries the
// "[bot]" that no person's login can.
var appTrailer = regexp.MustCompile(`(?i)<\s*(?:\d+\+)?([a-z0-9](?:[a-z0-9-]{0,37}[a-z0-9])?\[bot\])@users\.noreply\.github\.com\s*>\s*$`)

// relAppFromTrailer returns the app a Co-authored-by trailer names, when it
// names one by its privacy address.
func relAppFromTrailer(trailer string) (string, bool) {
	if m := appTrailer.FindStringSubmatch(strings.TrimSpace(trailer)); len(m) == 2 {
		return m[1], true
	}
	return "", false
}

// placeholderLogins are accounts GitHub attributes commits to when it cannot
// attribute them to a person. They are not collaborators.
var placeholderLogins = map[string]struct{}{
	"invalid-email-address": {},
	"web-flow":              {},
	"ghost":                 {},
}

// relResolveCoAuthors turns co-author addresses into accounts.
//
// The lookup asks which account GitHub attributes commits from that address
// to. GitHub only attributes a commit to an account that has verified the
// address, so the answer is evidence of ownership.
//
// The obvious alternative, searching profiles for the address, is not. It was
// measured: searching for one well known address returned seven accounts that
// all publish it on their profile. A profile address is whatever its owner
// typed, and scoring a co-author at the highest weight in the tool on that
// basis would manufacture close collaborators out of strangers.
//
// Each lookup is one search request, so the most frequent addresses go first
// and the rest are counted and reported. The addresses themselves are never
// written into the report: they belong to other people.
//
// unreadable counts trailers whose address is not one a lookup can be made
// for. They are co-authors the ranking does not have, and are reported with
// the rest.
// relCoAuthorSeen is one sighting of a co-author address: the repository it
// was seen in, and the commit it was on. The commit is kept because one
// person can be named twice on a commit, once by a privacy address that
// carries their login and once by an ordinary one, and the two used to be
// credited separately at the heaviest weight in the tool.
type relCoAuthorSeen struct {
	repo string
	sha  string
}

func relResolveCoAuthors(ctx context.Context, t *Task, b *relBuilder, pending map[string][]relCoAuthorSeen, creditedPairs map[string]struct{}, unreadable int, tools map[string]int) {
	if len(pending) == 0 && unreadable == 0 {
		return
	}
	addrs := make([]string, 0, len(pending))
	for a := range pending {
		addrs = append(addrs, a)
	}
	sort.Slice(addrs, func(i, j int) bool {
		if len(pending[addrs[i]]) != len(pending[addrs[j]]) {
			return len(pending[addrs[i]]) > len(pending[addrs[j]])
		}
		return addrs[i] < addrs[j]
	})

	limit := t.Opts.CoAuthorLookups
	looked, matched, left, failed := 0, 0, unreadable, 0
	for _, addr := range addrs {
		if looked >= limit {
			left += len(pending[addr])
			continue
		}
		looked++
		v := url.Values{}
		v.Set("q", "author-email:"+addr+" is:public")
		v.Set("per_page", "1")
		var res struct {
			Items []struct {
				Author *struct {
					Login string `json:"login"`
					Type  string `json:"type"`
				} `json:"author"`
			} `json:"items"`
		}
		if err := t.Client.GetJSON(ctx, "/search/commits?"+v.Encode(), &res); err != nil {
			if ctx.Err() != nil {
				return
			}
			// A lookup that failed is not an address with no account
			// behind it, and is not reported as one.
			failed += len(pending[addr])
			if errors.Is(err, limiter.ErrExhausted) {
				limit = looked // the search allowance is gone, stop asking
			}
			continue
		}
		login := ""
		if len(res.Items) > 0 && res.Items[0].Author != nil {
			login = res.Items[0].Author.Login
		}
		if name, isTool := toolName(login); isTool {
			// Resolved to a tool's account: counted as a tool used.
			tools[name] += len(pending[addr])
			continue
		}
		_, placeholder := placeholderLogins[strings.ToLower(login)]
		if login == "" || placeholder || !validGitHubLogin(login) || !plainLogin(login) {
			left += len(pending[addr])
			continue
		}
		if strings.EqualFold(login, t.Target) {
			continue // the target's own second address, not a collaborator
		}
		matched++
		key := strings.ToLower(login)
		for _, seen := range pending[addr] {
			// Once per person per commit, however many trailers name them
			// and in however many spellings. A record carrying no SHA
			// cannot be told from another, so it is credited as it was:
			// collapsing those would lose real commits.
			if seen.sha != "" {
				pair := key + "\x00" + seen.sha
				if _, dup := creditedPairs[pair]; dup {
					continue
				}
				creditedPairs[pair] = struct{}{}
			}
			b.add(login, sigCoAuthor, 1, seen.repo)
		}
	}
	if matched > 0 {
		t.Say("relations", "resolved %d co-author address(es) to accounts through commit attribution", matched)
	}
	if left > 0 {
		t.Warn("relations", "%d co-authored commit(s) name a co-author by an address that could not be tied to an account, so those collaborators are missing from the ranking", left)
	}
	if failed > 0 {
		t.Warn("relations", "the lookup of a co-author's account failed for %d co-authored commit(s), so those collaborators are missing from the ranking", failed)
	}
}

// relReviews counts pull requests the target reviewed, by their author.
//
// Reviewing someone's code is a deliberate act of working with them, and
// before this it scored nothing. The data is in GraphQL only, so it needs a
// token. Repositories flagged private are skipped: this token may be able to
// see reviews an outside observer cannot.
func relReviews(ctx context.Context, t *Task, b *relBuilder) {
	years := t.Opts.ReviewYears
	switch {
	case t.Anonymous():
		t.Warn("relations", "pull request reviews this account gave were not read: GitHub only serves them to a caller with a token, so nobody is ranked for having been reviewed by it")
		return
	case years <= 0:
		t.Warn("relations", "pull request reviews this account gave were not read in this scan")
		return
	}
	const q = `query($u:String!,$from:DateTime!,$to:DateTime!){user(login:$u){contributionsCollection(from:$from,to:$to){
  pullRequestReviewContributions(first:100){totalCount nodes{pullRequest{number author{__typename login} repository{nameWithOwner isPrivate}}}}}}}`

	// One pull request is one piece of someone's work, however many rounds
	// of review it took. Each review is a row of its own in the answer, and
	// counted by row three rounds on one pull request read as three.
	reviewed := make(map[string]struct{})

	now := time.Now().UTC()
	counted, truncated := 0, 0
	for i := 0; i < years; i++ {
		y := now.Year() - i
		from := time.Date(y, 1, 1, 0, 0, 0, 0, time.UTC)
		to := time.Date(y, 12, 31, 23, 59, 59, 0, time.UTC)
		if to.After(now) {
			to = now
		}
		var out struct {
			User *struct {
				ContributionsCollection struct {
					Reviews struct {
						TotalCount int `json:"totalCount"`
						Nodes      []struct {
							PullRequest struct {
								Number int `json:"number"`
								Author *struct {
									Typename string `json:"__typename"`
									Login    string `json:"login"`
								} `json:"author"`
								Repository struct {
									NameWithOwner string `json:"nameWithOwner"`
									IsPrivate     bool   `json:"isPrivate"`
								} `json:"repository"`
							} `json:"pullRequest"`
						} `json:"nodes"`
					} `json:"pullRequestReviewContributions"`
				} `json:"contributionsCollection"`
			} `json:"user"`
		}
		vars := map[string]any{"u": t.Target, "from": from.Format(time.RFC3339), "to": to.Format(time.RFC3339)}
		if err := graphQL(ctx, t, "relations", fmt.Sprintf("the reviews given in %d", y), q, vars, &out); err != nil {
			if ctx.Err() == nil {
				t.Warn("relations", "reviews for %d could not be read (%v), so that year adds nothing to the ranking", y, err)
			}
			continue
		}
		if out.User == nil {
			continue
		}
		rv := out.User.ContributionsCollection.Reviews
		if rv.TotalCount > len(rv.Nodes) {
			truncated += rv.TotalCount - len(rv.Nodes)
		}
		for _, n := range rv.Nodes {
			pr := n.PullRequest
			if pr.Repository.IsPrivate || pr.Author == nil {
				continue
			}
			login := pr.Author.Login
			// GraphQL names a bot by its bare login and says what it is in
			// the type. The suffix is kept for answers that carry one.
			if strings.EqualFold(login, t.Target) || pr.Author.Typename == "Bot" || strings.HasSuffix(login, "[bot]") {
				continue
			}
			key := strings.ToLower(pr.Repository.NameWithOwner) + "#" + strconv.Itoa(pr.Number)
			if _, dup := reviewed[key]; dup && pr.Number != 0 {
				continue
			}
			reviewed[key] = struct{}{}
			b.add(login, sigReviewed, 1, pr.Repository.NameWithOwner)
			counted++
		}
	}
	if truncated > 0 {
		t.Warn("relations", "%d review(s) beyond the first 100 of a year were not read, so the review signal is a floor for heavy reviewers", truncated)
	}
	// The window itself. Reviews are read one calendar year at a time for a
	// fixed number of years back, and an account older than that window has
	// reviews nobody looked for. Nothing said so, so a long standing
	// reviewer of one person's work, reviewed years ago and not since, was
	// simply absent from the ranking with no mark against the section.
	if oldest := relReviewFloor(t, years); !oldest.IsZero() {
		t.Warn("relations", "reviews were read for the last %d calendar year(s) only, back to %s, and this account was created before that. Reviews it gave earlier are not in the ranking",
			years, oldest.Format("2006"))
	}
	if counted > 0 {
		t.Say("relations", "counted %d public review(s) over the last %d year(s)", counted, years)
	}
}

// relReviewFloor says the first year the review walk covered, when the
// account existed before it. A zero time means the walk reached back far
// enough, or that nothing says when the account was created.
func relReviewFloor(t *Task, years int) time.Time {
	prof := t.SnapshotProfile()
	if prof == nil || prof.CreatedAt.IsZero() {
		return time.Time{}
	}
	created := prof.CreatedAt
	first := time.Date(time.Now().UTC().Year()-years+1, 1, 1, 0, 0, 0, 0, time.UTC)
	if !created.Before(first) {
		return time.Time{}
	}
	return first
}

// relComments counts public threads the target commented on, by who opened
// them.
//
// This goes through search with is:public on purpose. The direct route,
// reading the account's newest comments through GraphQL, was measured with a
// privileged token: all 100 of the newest comments sat in private
// repositories. Used as is that leaks private work, and filtered it leaves
// nothing. Search asked for public threads returns exactly what an outside
// observer could see, and works without a token.
func relComments(ctx context.Context, t *Task, b *relBuilder) {
	pages := t.Opts.CommentPages
	if pages <= 0 {
		t.Warn("relations", "threads this account commented on were not read in this scan")
		return
	}
	query := fmt.Sprintf("commenter:%s -author:%s is:public", t.Target, t.Target)
	counted, read, total := 0, 0, 0
	// A thread is counted once. Search pages are cut from a list that moves
	// while it is read, so the last thread of one page can open the next.
	threads := make(map[string]struct{})
	for page := 1; page <= pages; page++ {
		v := url.Values{}
		v.Set("q", query)
		v.Set("sort", "updated")
		v.Set("order", "desc")
		v.Set("per_page", "100")
		v.Set("page", strconv.Itoa(page))
		var res struct {
			TotalCount int `json:"total_count"`
			Items      []struct {
				Number        int    `json:"number"`
				RepositoryURL string `json:"repository_url"`
				User          *struct {
					Login string `json:"login"`
					Type  string `json:"type"`
				} `json:"user"`
			} `json:"items"`
		}
		if err := t.Client.GetJSON(ctx, "/search/issues?"+v.Encode(), &res); err != nil {
			if ctx.Err() == nil {
				t.Warn("relations", "threads the account commented on could not be read (%v), so conversation adds less to the ranking than it should", err)
			}
			return
		}
		total = res.TotalCount
		for _, it := range res.Items {
			repo := strings.TrimPrefix(it.RepositoryURL, "https://api.github.com/repos/")
			key := strings.ToLower(repo) + "#" + strconv.Itoa(it.Number)
			if _, dup := threads[key]; dup && it.Number != 0 {
				continue
			}
			threads[key] = struct{}{}
			read++
			if it.User == nil || it.User.Type == "Bot" || strings.HasSuffix(it.User.Login, "[bot]") {
				continue
			}
			if strings.EqualFold(it.User.Login, t.Target) {
				continue
			}
			b.add(it.User.Login, sigCommented, 1, repo)
			counted++
		}
		if len(res.Items) < 100 {
			break
		}
	}
	if total > read {
		t.Warn("relations", "read the %d most recently active of %d threads this account commented on, so conversation in the older ones adds nothing to the ranking", read, total)
	}
	if counted > 0 {
		t.Say("relations", "counted %d public thread(s) the account commented on", counted)
	}
}

// relThreads adds what the mentions and discussions collectors found. It
// makes no request: both ran before this one and their records are in the
// report.
//
// Two signals come out of it. A discussion the target commented in counts
// towards whoever opened it, exactly as an issue thread does. And a thread
// that names the target counts towards whoever opened that: someone who
// keeps thanking an account, crediting it or asking for its review has a
// relationship with it that shared repositories do not show.
func relThreads(t *Task, b *relBuilder) {
	skip := func(login string) bool {
		return login == "" || strings.EqualFold(login, t.Target) || strings.HasSuffix(login, "[bot]")
	}
	for _, d := range t.SnapshotDiscussions() {
		if d.Role != "commented" || skip(d.Author) {
			continue
		}
		b.add(d.Author, sigCommented, 1, d.Repo)
	}
	for _, m := range t.SnapshotMentions() {
		if skip(m.Author) {
			continue
		}
		b.add(m.Author, sigNamedBy, 1, m.Repo)
	}
}
