package collect

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/sondt99/gosint/internal/dedupe"
	"github.com/sondt99/gosint/internal/ghclient"
	"github.com/sondt99/gosint/internal/limiter"
	"github.com/sondt99/gosint/internal/model"
)

// commitSearchQuery is the commit search this collector runs.
//
// is:public is not optional. Search answers relative to the caller: measured
// on 2026-12-11 with a token holding the repo scope, "author:X" matched 6692
// commits and "author:X is:public" matched 1515. On the first three pages,
// 256 of 300 results were commits in private repositories. Results flagged
// private are also dropped below, but without the qualifier the total that
// search reports still counts private work, and the pages are spent on it.
func commitSearchQuery(login string) string {
	return "author:" + login + " is:public"
}

// commitSearchFloor is how many pages are read whatever their dates say.
//
// The sample is not only the chart's: it is where the addresses in commits
// come from, the co-authors, and the repositories the account works in that
// it does not own. Stopping at one page because that page happened to reach
// back a year would give up all of those, so three pages are always read.
const commitSearchFloor = 3

// commitSearchSpan is how far back the sample tries to reach before it stops
// asking for more pages.
//
// The newest three hundred commits are a few days of an account that commits
// often, and a few days cannot be read as a habit: the hours chart drew four
// empty weekday rows for an account that works every day of the week.
// Measured on it: 300 commits covered 3 days, 600 covered five months and
// 1,000 covered twenty one. Search itself stops at 1,000 results, so ten
// pages is as deep as this can ever go.
//
// Half a year is the point where the chart's own rule is satisfied, which
// asks for a fortnight before it will say anything about a week, with room
// over for an account that works in bursts.
const commitSearchSpan = 180 * 24 * time.Hour

// commitSearchItem mirrors one result of GET /search/commits. It carries the
// repository with its fork flag, which the per repository endpoint does not,
// and that flag is what keeps fork pollution out of the sample.
type commitSearchItem struct {
	SHA     string `json:"sha"`
	HTMLURL string `json:"html_url"`
	Commit  struct {
		Message string `json:"message"`
		Author  struct {
			Name  string    `json:"name"`
			Email string    `json:"email"`
			Date  time.Time `json:"date"`
		} `json:"author"`
		Committer struct {
			Date time.Time `json:"date"`
		} `json:"committer"`
	} `json:"commit"`
	Author *struct {
		Login string `json:"login"`
	} `json:"author"`
	Repository struct {
		ID       int64  `json:"id"`
		FullName string `json:"full_name"`
		Fork     bool   `json:"fork"`
		Private  bool   `json:"private"`
		Owner    struct {
			Login string `json:"login"`
			Type  string `json:"type"`
		} `json:"owner"`
	} `json:"repository"`
}

type commitSearchResult struct {
	TotalCount int                `json:"total_count"`
	Items      []commitSearchItem `json:"items"`
}

// sampleBySearch reads the newest commits GitHub attributes to the account,
// across every public repository, through the commit search.
//
// Why search and not the per repository walk: search has a rate limit bucket
// of its own (10 a minute with no token, 30 with one) that core spending does
// not touch, and one page returns 100 commits from any number of repositories,
// including ones the account does not own. Measured with no token on a small
// account: the first page alone covered 17 repositories, 52 of its 100 commits
// were outside the account's own repositories, and every result carried the
// author address.
//
// Why this is still only a sample: search stops at 1000 results, and this
// reads a few pages of the newest. The total it reports is exact, the records
// are the most recent slice, and the report says so.
//
// Attribution is GitHub's, not ours. The author qualifier matches commits
// GitHub itself linked to the account, so an address seen here was used by
// this account. That matters because the obvious shortcut, reading a commit's
// .patch, returns the patch series for a merge commit, and the address in it
// belongs to whoever wrote the merged commits.
//
// alongsideWalk is true when a full per repository walk follows. The sample
// then only adds reach, so it does not describe itself as the whole picture.
func (c Commits) sampleBySearch(ctx context.Context, t *Task, alongsideWalk bool) error {
	login := t.Target
	pages := t.Opts.CommitSearchPages
	query := commitSearchQuery(login)
	source := "GET /search/commits?q=" + query

	set := dedupe.NewCommitSet(login)
	forks := commitForkFlags(t)
	for _, existing := range t.SnapshotCommits() {
		// The flags are keyed in lower case. Looked up as spelled, a fork
		// with a capital in its name was fed back in as not a fork.
		set.Add(existing, forks[strings.ToLower(existing.Repo)])
	}

	type repoYear struct {
		repo string
		year int
	}
	perRepo := make(map[repoYear]int)
	// zones counts commits by the UTC offset written into them.
	zones := make(map[int]int)
	// The ends of the stretch of time the sample covers, which is what says
	// whether another page is worth asking for.
	var newest, oldest time.Time
	repoFork := make(map[string]bool)
	repoID := make(map[string]int64)
	ownerType := make(map[string]string)
	total, foreign := 0, 0
	// answered is set once a search page came back. Until then the total is
	// not a count of anything, and an empty sample is not an answer.
	answered := false
	// placed holds the hashes already given a time zone. Search returns one
	// result per repository a commit is in, so a commit echoed by two forks
	// arrives three times, and counted per result the zone figures added up
	// to more commits than were read.
	placed := make(map[string]struct{})

	t.Say(c.Name(), "sampling the newest commits through search")
	for page := 1; page <= pages; page++ {
		v := url.Values{}
		v.Set("q", query)
		v.Set("sort", "author-date")
		v.Set("order", "desc")
		v.Set("per_page", "100")
		v.Set("page", strconv.Itoa(page))

		var res commitSearchResult
		if err := t.Client.GetJSON(ctx, "/search/commits?"+v.Encode(), &res); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			switch {
			case errors.Is(err, limiter.ErrExhausted):
				t.Warn(c.Name(), "the search allowance ran out after %d page(s), so the commit sample is shorter than planned", page-1)
			case errors.Is(err, ghclient.ErrSearchCapped):
				// Past result 1000. Nothing further is reachable by search.
			default:
				t.Warn(c.Name(), "commit search page %d failed: %v", page, err)
			}
			break
		}
		total, answered = res.TotalCount, true
		for _, it := range res.Items {
			if it.Repository.Private || it.SHA == "" {
				continue
			}
			// Defensive: the qualifier should only return this account.
			// A row GitHub returned with no author at all is not evidence
			// that the author is this account either, and the guard exists
			// because the qualifier is not fully trusted. Resolving the
			// unattributed case in favour of attribution would undo it.
			if it.Author == nil || !strings.EqualFold(it.Author.Login, login) {
				foreign++
				continue
			}
			commit := model.Commit{
				SHA:         it.SHA,
				Repo:        it.Repository.FullName,
				Message:     it.Commit.Message,
				AuthorName:  it.Commit.Author.Name,
				AuthorEmail: it.Commit.Author.Email,
				AuthorLogin: login,
				AuthoredAt:  it.Commit.Author.Date,
				CommittedAt: it.Commit.Committer.Date,
				CoAuthors:   dedupe.CoAuthors(it.Commit.Message),
				URL:         it.HTMLURL,
				Prov: Prov(source, model.Verified,
					"found by commit search, attributed to the account by GitHub. Signature status is not part of a search result, so it is unknown here rather than false"),
			}
			set.Add(commit, it.Repository.Fork)
			if _, dup := placed[it.SHA]; !dup {
				placed[it.SHA] = struct{}{}
				_, offset := it.Commit.Author.Date.Zone()
				zones[offset]++
			}
			repoFork[it.Repository.FullName] = it.Repository.Fork
			repoID[it.Repository.FullName] = it.Repository.ID
			ownerType[it.Repository.FullName] = it.Repository.Owner.Type
			perRepo[repoYear{it.Repository.FullName, it.Commit.Author.Date.Year()}]++
			if at := it.Commit.Author.Date; !at.IsZero() {
				if newest.IsZero() || at.After(newest) {
					newest = at
				}
				if oldest.IsZero() || at.Before(oldest) {
					oldest = at
				}
			}
		}
		if len(res.Items) < 100 {
			break
		}
		// Deep enough. Every page past this one spends the search allowance
		// on a picture that is already drawn.
		if page >= commitSearchFloor && !oldest.IsZero() && newest.Sub(oldest) >= commitSearchSpan {
			break
		}
	}

	commits := set.Commits()
	t.SetCommits(commits)
	if foreign > 0 {
		t.Note(c.Name(), "ignored %d search result(s) that GitHub attributes to a different account", foreign)
	}
	if len(commits) == 0 {
		// Said only when the search answered. A search that failed has been
		// reported as failed, and "returned nothing" on top of that states
		// an answer nobody got.
		if !alongsideWalk && answered {
			t.Warn(c.Name(), "the commit search returned nothing GitHub attributes to this account, so there is no commit detail and no addresses from commits")
		}
		return nil
	}

	// With no GraphQL contributions, this sample is the only evidence of
	// where the account works. Recording it per repository is what lets the
	// organization inference and the relationship ranking still run.
	if len(t.SnapshotRepoContribs()) == 0 {
		known := make(map[string]bool)
		for _, r := range t.SnapshotRepos() {
			known[strings.ToLower(r.FullName)] = true
		}
		prefix := strings.ToLower(login) + "/"
		var rows []model.RepoContribution
		var stubs []model.Repo
		for key, n := range perRepo {
			owned := strings.HasPrefix(strings.ToLower(key.repo), prefix)
			rows = append(rows, model.RepoContribution{
				Repo: key.repo, Year: key.year, Commits: n, IsFork: repoFork[key.repo], Owned: owned,
				OwnerType: ownerType[key.repo],
				Prov: Prov(source, model.Verified,
					"counted from a sample of the newest commits, so this is a floor for the year and not a total"),
			})
			lower := strings.ToLower(key.repo)
			if owned || known[lower] || repoFork[key.repo] {
				continue
			}
			known[lower] = true
			owner, name, _ := strings.Cut(key.repo, "/")
			stubs = append(stubs, model.Repo{
				ID: repoID[key.repo], FullName: key.repo, Owner: owner, Name: name, Relation: "contributed", Partial: true,
				Prov: Prov(source, model.Verified,
					"the account has commits here according to commit search. Stars, language and dates were not fetched, so those fields are unknown rather than zero"),
			})
		}
		t.AddRepoContribs(rows...)
		if len(stubs) > 0 {
			t.AddRepos(stubs...)
		}
	}

	commitZoneStats(t, zones)
	if !answered {
		// Commits from an earlier step or a resumed scan are in the report,
		// but this search told us nothing: no total, and nothing to compare
		// the sample against.
		return nil
	}
	// Two things this is not. Not "exact count in public repositories": it
	// is what commit search answers for author:{login}, which counts a
	// commit only where GitHub has tied the authoring address to this
	// account and only in what it has indexed, so a commit written under an
	// address never added to the profile is not in it, which is the ordinary
	// case for anyone who has used a work laptop.
	//
	// And not a count of commits. Search answers one row per commit per
	// repository it is indexed in, so a commit that reached an indexed fork
	// or was cherry picked into another repository is counted once for each.
	// The walk path states this in its own words and calls the gap fork
	// pollution; this path published the same number under a label that
	// reads as a count of what a person wrote. The label says sightings now,
	// which is what it is.
	t.AddStats(model.Stat{Label: "Public commit sightings attributed by GitHub", Value: total,
		Note: "what commit search answers for this account as the author, counted once per repository a commit is indexed in rather than once per commit. It counts a commit only where GitHub tied the authoring address to the account, so commits written under an address never added to the profile are not in it"})
	if alongsideWalk {
		return nil
	}
	// len(commits) is distinct hashes and total is sightings, so the two
	// are not the same kind of number and the comparison between them only
	// says the sample stopped short, never by how much.
	if total > len(commits) {
		t.Warn(c.Name(), "commit history is a sample: %d distinct commits read, against %d sightings GitHub attributes to this account. A sighting is one commit in one repository and the same commit can be several, so the sample is short by somewhere between one commit and %d. Older commits, and their addresses, are not in this report",
			len(commits), total, total-len(commits))
	}
	t.AddStats(model.Stat{Label: "Commits read in detail", Value: len(commits),
		Note: "distinct commit hashes, counted once each however many repositories they were seen in"})
	return nil
}

// commitZoneStats reports which UTC offsets the account's commits carry.
//
// A commit records the offset of the machine that made it, and the commit
// search returns that offset untouched. The per repository commits endpoint
// does not: it rewrites every time to UTC, which is why this fact was sitting
// in the data unnoticed. It is stated, not inferred: this is where the clock
// was set when the commit was made. What that says about where the person
// was is the reader's call, and a commit made through the GitHub website is
// always recorded at UTC, so a UTC share is expected for almost everyone.
func commitZoneStats(t *Task, zones map[int]int) {
	type zone struct {
		offset, n int
	}
	list := make([]zone, 0, len(zones))
	for off, n := range zones {
		list = append(list, zone{off, n})
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].n != list[j].n {
			return list[i].n > list[j].n
		}
		return list[i].offset < list[j].offset
	})
	for i, z := range list {
		if i >= 3 {
			break
		}
		t.AddStats(model.Stat{
			Label: "Commits made at",
			Text:  zoneName(z.offset),
			Value: z.n,
			Note:  "the UTC offset the author's machine wrote into the commit. Commits made on the GitHub website are always UTC",
		})
	}
}

// zoneName renders an offset in seconds as UTC+07:00.
func zoneName(offset int) string {
	sign := "+"
	if offset < 0 {
		sign = "-"
		offset = -offset
	}
	return fmt.Sprintf("UTC%s%02d:%02d", sign, offset/3600, offset%3600/60)
}
