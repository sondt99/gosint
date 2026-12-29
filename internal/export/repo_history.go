package export

import (
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/sondt99/gosint/internal/model"
)

// RepoHistoryJSON writes a repository history as indented JSON.
func RepoHistoryJSON(w io.Writer, h *model.RepoHistory) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(h)
}

const (
	repoAuthorsShown = 40
	repoCommitsShown = 60
)

// RepoHistoryMarkdown writes a repository history for a person to read.
// Everything in it that came from the repository, names, addresses and
// commit subjects, is text somebody else chose, and is escaped.
func RepoHistoryMarkdown(w io.Writer, h *model.RepoHistory) error {
	p := func(format string, args ...any) { fmt.Fprintf(w, format+"\n", args...) }

	if h.Author != "" {
		p("# %s in %s", escape(h.Author), escape(h.Repo))
	} else {
		p("# Commit history of %s", escape(h.Repo))
	}
	p("")
	span := ""
	if h.Oldest != nil && h.Newest != nil {
		span = fmt.Sprintf(", from %s to %s", d(*h.Oldest), d(*h.Newest))
	}
	whole := "the whole of it"
	if !h.Complete {
		whole = "not the whole of it, see below"
	}
	if h.Author != "" {
		p("%d commits by this account were read%s: %s.", h.CommitsRead, span, whole)
	} else {
		// A count of zero here means the author summary was not collected,
		// not that the commits are by nobody, and "by 0 authors" states the
		// second. The sentence is simply left off.
		switch n := len(h.Authors); {
		case n == 1:
			p("%d commits were read%s: %s. They are by one author.", h.CommitsRead, span, whole)
		case n > 1:
			p("%d commits were read%s: %s. They are by %d authors.", h.CommitsRead, span, whole, n)
		default:
			p("%d commits were read%s: %s. Who they are by was not worked out.", h.CommitsRead, span, whole)
		}
	}
	p("")

	if groups := (&model.Report{Warnings: h.Warnings}).GroupedWarnings(); len(groups) > 0 {
		for _, g := range groups {
			p("**%s**", g.Title)
			p("")
			for _, w := range g.Warnings {
				p("- %s", escape(w.Message))
			}
			p("")
		}
	}

	if len(h.Addresses) > 0 {
		p("## Addresses committed under")
		p("")
		p("| Address | Commits | First | Last | Names used with it |")
		p("|---|---:|---|---|---|")
		for _, a := range h.Addresses {
			kind := ""
			if a.NoReply {
				kind = " (privacy address)"
			}
			p("| %s%s | %d | %s | %s | %s |", codeSpan(a.Address), kind, a.Commits, d(a.First), d(a.Last), escape(strings.Join(a.Names, ", ")))
		}
		p("")
	}

	if h.Author == "" && len(h.Authors) > 0 {
		p("## Who committed")
		p("")
		p("By the account GitHub links the commits to. An author with no account linked is listed by the name on the commits, which is whatever the committer typed, and two such names are not known to be one person.")
		p("")
		p("| Author | Commits | Share | Verified by GitHub | First | Last |")
		p("|---|---:|---:|---:|---|---|")
		for i, a := range h.Authors {
			if i == repoAuthorsShown {
				break
			}
			who := escape(a.Login)
			if a.Login == "" {
				who = "_no account linked:_ " + escape(strings.Join(a.Names, ", "))
			}
			p("| %s | %d | %s | %s | %s | %s |", who, a.Commits, percent(a.Commits, h.CommitsRead), percent(a.Signed, a.Commits), d(a.First), d(a.Last))
		}
		p("")
		if extra := len(h.Authors) - repoAuthorsShown; extra > 0 {
			p("And %d more authors, all of them in the JSON output.", extra)
			p("")
		}
	}

	if len(h.Commits) > 0 {
		signed, undated := 0, 0
		years := map[int]int{}
		for _, c := range h.Commits {
			if c.Signed() {
				signed++
			}
			if c.AuthoredAt.IsZero() {
				undated++
				continue
			}
			years[c.AuthoredAt.UTC().Year()]++
		}
		p("## Over time")
		p("")
		p("%s of these commits carry a signature GitHub verified.", percent(signed, len(h.Commits)))
		p("")
		order := make([]int, 0, len(years))
		for y := range years {
			order = append(order, y)
		}
		sort.Ints(order)
		p("| Year | Commits |")
		p("|---:|---:|")
		for _, y := range order {
			p("| %d | %d |", y, years[y])
		}
		if undated > 0 {
			// The column used to sum to fewer commits than the sentence
			// above counted, with nothing saying why.
			p("")
			p("%s carried no author date and are in none of these years.", plural(undated, "commit", "commits"))
		}
		p("")

		p("## Commits, newest first")
		p("")
		// Sorted here, because the heading says so and a history read back
		// from JSON is bound to no order. Without it the truncation below
		// drops whatever happens to be at the tail.
		shown := append([]model.Commit(nil), h.Commits...)
		sort.SliceStable(shown, func(i, j int) bool { return shown[i].AuthoredAt.After(shown[j].AuthoredAt) })
		for i, c := range shown {
			if i == repoCommitsShown {
				p("- and %d more, all of them in the JSON output", len(h.Commits)-repoCommitsShown)
				break
			}
			// ShortID, the package's own, which counts runes: slicing
			// bytes can split a UTF-8 sequence and emit invalid UTF-8 for
			// a SHA that is not hex, which a history read from JSON need
			// not be.
			sha := ShortID(c.SHA)
			p("- %s %s %s", d(c.AuthoredAt), codeSpan(sha), escape(subject(c.Message)))
		}
		p("")
	}

	p("---")
	p("")
	p("Generated by gosint. Public data only. Keep use authorized.")
	return nil
}

// percent writes a share as a whole percentage, and says so when there is
// nothing to take a share of.
func percent(part, whole int) string {
	if whole <= 0 {
		return "n/a"
	}
	v := (part*100 + whole/2) / whole
	// The two endpoints are claims, not roundings. 100% says "every one of
	// them" and 0% says "not one", so a single commit the other way has to
	// keep them off those words: 299 of 300 verified is not all of them.
	switch {
	case v >= 100 && part < whole:
		return ">99%"
	case v <= 0 && part > 0:
		return "<1%"
	}
	return fmt.Sprintf("%d%%", v)
}
