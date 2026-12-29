package collect

import (
	"context"
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strings"

	"github.com/sondt99/gosint/internal/model"
)

// Code finds the account written into files in other people's repositories.
//
// Three questions, each a different kind of evidence:
//
//   - A CODEOWNERS file naming the account makes it a required reviewer of
//     those paths. That is a maintainer role, stated by the repository
//     itself, in a file nobody edits casually.
//   - A file carrying one of the account's commit addresses is a credit in
//     an authors file, a vendored copy of its work, or another account's
//     repository configured with the same address, which is a lead to a
//     second account of the same person. Those three look alike from here
//     and the note says so.
//   - The login in an authors or maintainers file is the weakest of the
//     three and the easiest to confuse with somebody else's name.
//
// Measured on 2026-12-12, and both findings shape what this does:
//
//   - Code search needs a token. With none it answers 401, and its own
//     allowance is ten requests a minute.
//   - **total_count cannot be trusted.** A query whose first three results
//     were all genuinely the address asked for reported 38,272 matches, and
//     the same address with and without quotation marks reported the same
//     226,304. Quoting does not make a phrase, and a regular expression
//     (which the search page accepts) answers zero here. So the number is
//     never reported as a count of files, and every hit is checked against
//     the excerpt GitHub returns beside it.
type Code struct{}

// Name implements Collector.
func (Code) Name() string { return "code" }

const (
	codeSource = "GET /search/code"
	// codeTextMatch asks for the passage around each match. Without it a
	// hit cannot be checked at all, and an unchecked hit from a search
	// that does not match phrases is close to worthless.
	codeTextMatch = "application/vnd.github.text-match+json"
	// codePageSize is one page, which is all that is read: a second page
	// of a search whose relevance falls away quickly is not worth another
	// request out of ten a minute.
	codePageSize = 100
	// codeExcerptMax caps a stored excerpt. It is a passage from somebody
	// else's file.
	codeExcerptMax = 200
	// codeAddressQueries caps how many of the account's own addresses are
	// searched for. The commonest few are the ones a credit would carry.
	codeAddressQueries = 3
)

// The kinds of evidence, strongest first. They are part of the report
// format.
const (
	codeKindOwners  = "codeowners"
	codeKindAddress = "address"
	codeKindLogin   = "login"
)

// codeResult is the part of the answer this reads.
type codeResult struct {
	TotalCount        int  `json:"total_count"`
	IncompleteResults bool `json:"incomplete_results"`
	Items             []struct {
		Name       string `json:"name"`
		Path       string `json:"path"`
		HTMLURL    string `json:"html_url"`
		Repository struct {
			FullName string `json:"full_name"`
			Private  bool   `json:"private"`
			Fork     bool   `json:"fork"`
			Owner    struct {
				Login string `json:"login"`
			} `json:"owner"`
		} `json:"repository"`
		TextMatches []struct {
			Fragment string `json:"fragment"`
		} `json:"text_matches"`
	} `json:"items"`
}

// codeQuery is one question to ask.
type codeQuery struct {
	kind string
	q    string
	// want is the string a hit's excerpt must carry for the hit to be a
	// finding rather than a lead.
	want string
	// what names the question in a warning.
	what string
}

// Collect implements Collector.
func (c Code) Collect(ctx context.Context, t *Task) error {
	budget := t.Opts.CodeSearches
	if budget <= 0 {
		t.Warn(c.Name(), "files in other people's repositories that name this account were not searched for in this scan")
		return nil
	}
	if t.Anonymous() {
		t.Warn(c.Name(), "files in other people's repositories that name this account were not searched for: GitHub's code search refuses a caller with no token outright, and has no anonymous allowance at all")
		return nil
	}

	queries := c.plan(t)
	if len(queries) == 0 {
		t.Warn(c.Name(), "no question could be put to the code search: the account has no address of its own in this report to look for, and its login alone is too weak to ask about")
		return nil
	}

	var (
		rows      []model.CodeMention
		seen      = make(map[string]bool)
		asked     int
		failed    int
		unchecked int
		private   int
		mine      int
		// namesakeFork counts a fork dropped on a name match alone.
		namesakeFork int
		estimates    int
		firstErr     error
	)
	for _, q := range queries {
		if ctx.Err() != nil {
			break
		}
		if asked >= budget {
			break
		}
		t.Say(c.Name(), "searching code for %s", q.what)
		asked++
		var res codeResult
		if err := c.search(ctx, t, q.q, &res); err != nil {
			if ctx.Err() != nil {
				break
			}
			failed++
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		if res.IncompleteResults {
			t.Warn(c.Name(), "the search for %s timed out inside GitHub and answered with part of what it had, so files it would have found are missing", q.what)
		}
		if res.TotalCount > len(res.Items) {
			estimates++
		}
		for _, it := range res.Items {
			repo := it.Repository.FullName
			if !ValidRepoName(repo) {
				continue
			}
			// A token can see private repositories it has access to and
			// the public cannot.
			if it.Repository.Private {
				private++
				continue
			}
			owner := it.Repository.Owner.Login
			if owner == "" {
				owner, _, _ = strings.Cut(repo, "/")
			}
			// The account's own repositories, and forks of them, are not a
			// mention by somebody else. The query says so too, and this
			// says it again in case the qualifier was not honoured.
			if strings.EqualFold(owner, t.Target) {
				mine++
				continue
			}
			if c.ownFork(t, repo, it.Repository.Fork) {
				namesakeFork++
				continue
			}
			key := strings.ToLower(q.kind + "\x00" + repo + "\x00" + it.Path)
			if seen[key] {
				continue
			}
			seen[key] = true

			excerpt, check := c.excerpt(it.TextMatches, q.want, t)
			if check != codeCarried {
				unchecked++
			}
			conf := model.Inferred
			if check == codeCarried {
				conf = model.Verified
			}
			// A CODEOWNERS file GitHub does not read makes nobody a
			// reviewer of anything. The path was already worked out below,
			// for a counter, while the row itself went out saying "a
			// maintainer role the repository itself states", marked
			// verified, for a test fixture or a vendored template.
			honoured := q.kind != codeKindOwners || codeOwnersHonoured(it.Path)
			if !honoured {
				conf = model.Inferred
			}
			note := codeNote(q.kind, check, honoured)
			rows = append(rows, model.CodeMention{
				Repo: repo, Owner: owner, Path: it.Path,
				// Built and not taken from html_url, so a link in the
				// report cannot point anywhere GitHub did not.
				URL:     "https://github.com/" + repo + "/blob/HEAD/" + codePath(it.Path),
				Kind:    q.kind,
				Excerpt: excerpt,
				Prov:    Prov(codeSource, conf, note),
			})
		}
	}

	sort.Slice(rows, func(i, j int) bool {
		if a, b := codeRank(rows[i].Kind), codeRank(rows[j].Kind); a != b {
			return a < b
		}
		if !strings.EqualFold(rows[i].Repo, rows[j].Repo) {
			return strings.ToLower(rows[i].Repo) < strings.ToLower(rows[j].Repo)
		}
		return rows[i].Path < rows[j].Path
	})
	if len(rows) > 0 {
		t.SetCodeMentions(rows)
	}

	owners, ownersElsewhere, byOwner := 0, 0, map[string]bool{}
	for _, r := range rows {
		if r.Kind == codeKindOwners {
			// GitHub honours a CODEOWNERS file in three places and nowhere
			// else. The search matches the name at any path, so a test
			// fixture, a vendored template or packages/x/CODEOWNERS used to
			// be counted as a maintainer role the repository states, which
			// a file GitHub never reads does not state at all.
			if codeOwnersHonoured(r.Path) {
				owners++
			} else {
				ownersElsewhere++
			}
		}
		if r.Kind == codeKindAddress {
			byOwner[strings.ToLower(r.Owner)] = true
		}
	}
	t.AddStats(
		model.Stat{Label: "Code searches run", Value: asked,
			Note: fmt.Sprintf("of %d planned, out of a budget of %d. Code search allows ten requests a minute and only the first page of each is read", len(queries), budget)},
	)
	// No counter for a read that never happened. A zero here would say the
	// other repositories name this account nowhere, which is not what a run
	// of failed searches measured. The same rule unlinked.go states.
	if asked > failed {
		t.AddStats(model.Stat{Label: "Files naming the account in other repositories", Value: len(rows)})
	}
	if owners > 0 {
		t.AddStats(model.Stat{Label: "Repositories that make it a code owner", Value: owners,
			Note: "a CODEOWNERS file naming the account, at a path GitHub reads one from, makes it a required reviewer of those paths: a maintainer role the repository itself states"})
	}
	if ownersElsewhere > 0 {
		t.Note(c.Name(), "%d file(s) named CODEOWNERS naming this account sit where GitHub does not read one from, which is anywhere but the repository root, .github/ or docs/. They are listed as mentions and not counted as a maintainer role, because a file GitHub never reads states nothing", ownersElsewhere)
	}
	if len(byOwner) > 0 {
		t.AddStats(model.Stat{Label: "Accounts whose repositories carry one of its addresses", Value: len(byOwner)})
		t.Note(c.Name(), "%d account(s) have a repository carrying one of this account's addresses. That is a credit in an authors file, a vendored copy of its work, or another account of the same person: the three look alike from here, so each is a lead to check and none is a finding", len(byOwner))
	}

	if estimates > 0 {
		t.Warn(c.Name(), "%d search(es) reported more matches than they returned. GitHub's own count for a code search is an estimate and was measured at 38,272 for a question whose every returned result was right, so it is not reported here as a number of files: what is listed is the first page, and there may be more", estimates)
	}
	if unchecked > 0 {
		t.Warn(c.Name(), "%d file(s) came back without a passage to check, so it is not known whether they carry the exact name or address asked for. Code search matches words and not phrases, so those are recorded as leads", unchecked)
	}
	if private > 0 {
		t.Withheld(c.Name(), "%d private repository/repositories matched and were left out: only the token running this scan can see them", private)
	}
	if mine > 0 {
		t.Note(c.Name(), "%d match(es) were in this account's own repositories, which is not a mention by somebody else", mine)
	}
	if namesakeFork > 0 {
		// Said as what it is. The test is "a fork, whose name is the name of
		// a repository this account owns", with nothing read about what it
		// was forked from, so a stranger's fork of an unrelated dotfiles or
		// cli is dropped by the same test. Dropping is the safe direction,
		// but calling it this account's own would be a claim nobody measured.
		t.Warn(c.Name(), "%d match(es) were in a fork whose name is the name of a repository this account owns, and were left out as copies of its own work. What the fork descends from was not read, so a fork of somebody else's project that happens to share the name was left out too", namesakeFork)
	}
	if failed > 0 {
		t.Warn(c.Name(), "%d of %d code search(es) failed (the first: %v), so files they would have found are missing", failed, asked, firstErr)
	}
	if left := len(queries) - asked; left > 0 {
		var names []string
		for _, q := range queries[asked:] {
			names = append(names, q.what)
		}
		t.Warn(c.Name(), "%d code search(es) were not run, for want of budget: %s", left, joinUpTo(names, 3))
	}
	return ctx.Err()
}

// plan is the questions to ask, strongest evidence first.
func (c Code) plan(t *Task) []codeQuery {
	login := t.Target
	not := " -user:" + login
	out := []codeQuery{{
		kind: codeKindOwners,
		q:    "\"@" + login + "\" filename:CODEOWNERS" + not,
		want: "@" + login,
		what: "a CODEOWNERS file naming @" + login,
	}}
	for _, addr := range codeAddresses(t) {
		out = append(out, codeQuery{
			kind: codeKindAddress,
			q:    "\"" + addr + "\"" + not,
			want: addr,
			what: "files carrying one of the account's addresses",
		})
	}
	// Measured: filename:A filename:B and filename:A OR filename:B give the
	// same answer, so one query covers the authors files.
	out = append(out, codeQuery{
		kind: codeKindLogin,
		q:    "\"" + login + "\" filename:AUTHORS filename:CONTRIBUTORS filename:MAINTAINERS filename:.mailmap" + not,
		want: login,
		what: "an authors or maintainers file naming " + login,
	})
	return out
}

// codeAddresses are the account's own addresses, commonest first, with the
// privacy ones left out: a noreply address is GitHub's and says nothing
// about anybody's configuration.
func codeAddresses(t *Task) []string {
	type seen struct {
		addr string
		n    int
	}
	var list []seen
	for _, e := range t.SnapshotEmails() {
		addr := strings.ToLower(strings.TrimSpace(e.Address))
		// NoReply is GitHub's own privacy address and says nothing about
		// anybody's git configuration, so it is never searched for.
		if addr == "" || e.NoReply || strings.Contains(addr, "noreply") || strings.Contains(addr, "no-reply") {
			continue
		}
		// An address goes into a search query whole, between quotes, so it
		// is held to the shape of an address first. A report can arrive
		// from outside this process: the hosted server is handed one in a
		// request body and seeds a scan with it, and its own cleaning never
		// looked at the addresses. One carrying a quote closes the quote
		// here and the rest of it is read by GitHub as qualifiers, on the
		// deployment's own token, which turns this collector into an
		// oracle for whether a string appears in somebody's private code.
		//
		// The same guard, and for the same reason, as the one a co-author
		// trailer passes before it reaches /search/commits.
		if !plainAddress.MatchString(addr) {
			continue
		}
		list = append(list, seen{addr, e.Count})
	}
	sort.SliceStable(list, func(i, j int) bool {
		if list[i].n != list[j].n {
			return list[i].n > list[j].n
		}
		return list[i].addr < list[j].addr
	})
	out := make([]string, 0, codeAddressQueries)
	for _, v := range list {
		if len(out) == codeAddressQueries {
			break
		}
		out = append(out, v.addr)
	}
	// Said out loud. The addresses are ranked by how often they were seen
	// and the rest are never asked about, so an account with twelve of them
	// got a section that looks complete after three questions. An empty
	// section read as an empty truth is the failure this tool is built to
	// avoid, and a cap nobody is told about makes one.
	if left := len(list) - len(out); left > 0 {
		t.Warn(Code{}.Name(), "%d of this account's %d addresses were not searched for: only the %d most often seen are, to stay inside the ten code searches a minute GitHub allows. Files carrying the others are not in this section", left, len(list), codeAddressQueries)
	}
	return out
}

// search runs one query.
func (c Code) search(ctx context.Context, t *Task, q string, out *codeResult) error {
	v := url.Values{}
	v.Set("q", q)
	v.Set("per_page", fmt.Sprint(codePageSize))
	return t.Client.GetAcceptJSON(ctx, "/search/code?"+v.Encode(), codeTextMatch, out)
}

// codeOwnersHonoured reports whether a CODEOWNERS file at this path is one
// GitHub reads. It reads the repository root, .github/ and docs/, and
// nothing else: a file anywhere else is a fixture, a template or a vendored
// copy, and it makes nobody a reviewer of anything.
func codeOwnersHonoured(path string) bool {
	switch strings.ToUpper(strings.TrimPrefix(path, "/")) {
	case "CODEOWNERS", ".GITHUB/CODEOWNERS", "DOCS/CODEOWNERS":
		return true
	}
	return false
}

// ownFork reports whether a repository is a fork of one the account owns.
//
// Both halves are needed. The name alone would drop another owner's
// repository that merely shares a name: "target-labs/app" is not a fork of
// "target/app", and dropping it would lose a real mention by somebody else.
func (c Code) ownFork(t *Task, repo string, isFork bool) bool {
	if !isFork {
		return false
	}
	_, name, ok := strings.Cut(repo, "/")
	if !ok {
		return false
	}
	for _, r := range t.SnapshotRepos() {
		if strings.EqualFold(r.Owner, t.Target) && strings.EqualFold(r.Name, name) {
			return true
		}
	}
	return false
}

// codeAddressLike matches anything shaped like an address, so that other
// people's can be taken out of an excerpt. An authors file is a list of
// them, and this tool records nobody's address but the account's own.
var codeAddressLike = regexp.MustCompile(`[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,}`)

// excerpt returns the passage around a match, with every address that is not
// the one asked for replaced, and says whether the passage really carries
// what was searched for.
//
// The check is what makes a hit a finding. Code search matches words and not
// phrases: measured, the same address with and without quotation marks
// returned the same 226,304 matches, so a hit nobody checked means only that
// a file holds those words somewhere.
func (c Code) excerpt(matches []struct {
	Fragment string `json:"fragment"`
}, want string, _ *Task) (string, codeCheck) {
	for _, m := range matches {
		frag := strings.TrimSpace(m.Fragment)
		if frag == "" {
			continue
		}
		// Whole handle or whole address, not a prefix of a longer one:
		// "@octocat" must not match "@octocat-bot".
		if !codeCarries(frag, want) {
			continue
		}
		return codeClean(frag, want), codeCarried
	}
	// A passage came back and none of them holds what was searched for.
	// That is not the same as having nothing to check against: GitHub
	// showed the matching part of the file and the name is not in it, which
	// is evidence the match was the words apart rather than the name. Both
	// used to come back as the same unchecked row with the same note saying
	// GitHub returned no passage to check.
	for _, m := range matches {
		if frag := strings.TrimSpace(m.Fragment); frag != "" {
			return codeClean(frag, want), codeContradicted
		}
	}
	return "", codeUnchecked
}

// codeCheck is what reading the returned passage settled.
type codeCheck int

const (
	// codeUnchecked: GitHub returned no passage, so there was nothing to
	// read either way.
	codeUnchecked codeCheck = iota
	// codeCarried: a returned passage holds the exact name or address.
	codeCarried
	// codeContradicted: passages came back and not one holds it.
	codeContradicted
)

// codeCarries reports whether a passage holds want as a whole token.
func codeCarries(frag, want string) bool {
	lower, w := strings.ToLower(frag), strings.ToLower(want)
	for at := 0; ; {
		i := strings.Index(lower[at:], w)
		if i < 0 {
			return false
		}
		i += at
		before := byte(' ')
		if i > 0 {
			before = lower[i-1]
		}
		after := byte(' ')
		if end := i + len(w); end < len(lower) {
			after = lower[end]
		}
		if !codeWordByte(before) && !codeWordByte(after) {
			return true
		}
		at = i + 1
	}
}

// codeWordByte reports whether a byte would continue a login or an address.
func codeWordByte(b byte) bool {
	switch {
	case b >= 'a' && b <= 'z', b >= 'A' && b <= 'Z', b >= '0' && b <= '9':
		return true
	case b == '-', b == '_', b == '.', b == '@', b == '+':
		return true
	}
	return false
}

// codeClean cuts a passage to length and takes every address out of it
// except the one that was searched for.
func codeClean(frag, want string) string {
	frag = strings.Join(strings.Fields(frag), " ")
	frag = codeAddressLike.ReplaceAllStringFunc(frag, func(found string) string {
		if strings.EqualFold(found, want) {
			return found
		}
		return "<address>"
	})
	runes := []rune(frag)
	if len(runes) <= codeExcerptMax {
		return frag
	}
	return string(runes[:codeExcerptMax-3]) + "..."
}

// codePath makes a path safe to put in an address.
func codePath(p string) string {
	parts := strings.Split(p, "/")
	for i, seg := range parts {
		parts[i] = url.PathEscape(seg)
	}
	return strings.Join(parts, "/")
}

func codeRank(kind string) int {
	switch kind {
	case codeKindOwners:
		return 0
	case codeKindAddress:
		return 1
	case codeKindLogin:
		return 2
	}
	return 3
}

// codeNote says what a row is worth, and no more than that.
func codeNote(kind string, check codeCheck, honoured bool) string {
	base := map[string]string{
		codeKindOwners:  "a CODEOWNERS file in somebody else's repository names this account, which makes it a required reviewer of the paths beside it: a maintainer role the repository itself states",
		codeKindAddress: "a file in somebody else's repository carries an address this account commits under. That is a credit in an authors file, a vendored copy of its work, or another account of the same person configured with the same address: the three look alike from here and this does not say which",
		codeKindLogin:   "a file listing authors or maintainers in somebody else's repository names this account. A name in such a file is written by whoever edited it and can be somebody else of the same name",
	}[kind]
	if base == "" {
		base = "a file in somebody else's repository matched a search for this account"
	}
	if kind == codeKindOwners && !honoured {
		base = "a file named CODEOWNERS in somebody else's repository names this account, at a path GitHub does not read one from. GitHub honours the repository root, .github/ and docs/ and nowhere else, so this file makes nobody a reviewer of anything: it is a fixture, a template or a vendored copy"
	}
	switch check {
	case codeCarried:
		return base + ". The passage GitHub returned carries the exact name or address searched for"
	case codeContradicted:
		return base + ". GitHub returned the matching part of the file and the exact name or address searched for is not in it, so this is most likely its code search matching the words apart rather than the name itself"
	}
	return base + ". GitHub returned no passage to check, and its code search matches words and not phrases, so this file may hold the words apart and not the name or address itself"
}
