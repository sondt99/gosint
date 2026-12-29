// Command gosint collects everything publicly reachable about a GitHub
// account and renders it as a report, a terminal UI, or a local web page.
//
// No AI is involved anywhere. Every record comes from a deterministic probe
// against a documented or measured GitHub surface.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"runtime/debug"
	"strings"
	"syscall"
	"time"

	"github.com/sondt99/gosint/internal/collect"
	"github.com/sondt99/gosint/internal/export"
	"github.com/sondt99/gosint/internal/ghclient"
	"github.com/sondt99/gosint/internal/model"
	"github.com/sondt99/gosint/internal/scan"
	"github.com/sondt99/gosint/internal/store"
	"github.com/sondt99/gosint/tui"
	"github.com/sondt99/gosint/web"
)

// version is what this binary calls itself, worked out once at start from
// what the Go toolchain recorded in the binary: see buildVersion.
var version = buildVersion(linkedVersion, debug.ReadBuildInfo)

// linkedVersion is set by a release build, with
// -ldflags "-X main.linkedVersion=1.2.3". It has to be its own variable: the
// linker can only write to a string that is not computed, and version is.
var linkedVersion = ""

func main() {
	if err := run(); err != nil {
		if errors.Is(err, context.Canceled) {
			fmt.Fprintln(os.Stderr, "cancelled")
			os.Exit(130)
		}
		fmt.Fprintln(os.Stderr, "error: "+err.Error())
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprintf(os.Stderr, `gosint %s - GitHub reconnaissance from a single username

USAGE
  gosint <command> [flags]

COMMANDS
  scan <user>     Run the collectors and print a report
  tui [user]      Interactive terminal UI
  serve [user]    Serve the report as a local web page
  runs [user]     List previous runs held in the cache
  show <run-id>   Re-render a stored run
  diff <user>     Show what changed between two stored scans
  repo <o>/<n>    Read one repository's whole commit history
  publish <user>  Push the newest stored scan to the shared database a
                  deployment serves, take it down with --remove, or make
                  room in a full store with --prune
  cache purge     Drop cached HTTP responses
  version         Print the version

COLLECTORS
  %s

AUTH
  gosint reads GITHUB_TOKEN, GH_TOKEN or GOSINT_TOKEN, and falls back to
  "gh auth token". It also runs with no token at all, on a much smaller
  budget: 60 core calls per hour, 10 search calls per minute, and no GraphQL,
  which means no cross repository contribution history. Use --anonymous to
  force that mode even when a token is available.

Run "gosint <command> -h" for the flags of one command.
`, version, strings.Join(scan.Names(), ", "))
}

func run() error {
	if len(os.Args) < 2 {
		usage()
		return errors.New("no command given")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	switch os.Args[1] {
	case "scan":
		return cmdScan(ctx, os.Args[2:])
	case "tui":
		return cmdTUI(ctx, os.Args[2:])
	case "serve":
		return cmdServe(ctx, os.Args[2:])
	case "runs":
		return cmdRuns(os.Args[2:])
	case "show":
		return cmdShow(os.Args[2:])
	case "diff":
		return cmdDiff(os.Args[2:])
	case "repo":
		return cmdRepo(ctx, os.Args[2:])
	case "publish":
		return cmdPublish(ctx, os.Args[2:])
	case "cache":
		return cmdCache(os.Args[2:])
	case "version", "-v", "--version":
		fmt.Println("gosint " + version)
		return nil
	case "help", "-h", "--help":
		usage()
		return nil
	default:
		usage()
		return fmt.Errorf("unknown command %q", os.Args[1])
	}
}

// commonFlags holds everything that configures a scan.
type commonFlags struct {
	fs *flag.FlagSet

	token     string
	anonymous bool
	cachePath string
	noCache   bool
	verbose   bool

	deep           bool
	languages      bool
	forks          bool
	noPivot        bool
	noOrgRepos     bool
	maxRepos       int
	commitRepos    int
	commitsPerRepo int
	sinceYear      int
	only           string
	skip           string
	timeout        time.Duration

	resume bool
	fresh  bool

	noRelations      bool
	noExternal       bool
	contributorRepos int
	stargazerRepos   int
	stargazerPages   int
	relationTop      int
}

func newCommonFlags(name string) *commonFlags {
	c := &commonFlags{fs: flag.NewFlagSet(name, flag.ContinueOnError)}
	// Registered so that a script still carrying it gets a worded answer
	// rather than "flag provided but not defined", and refused so that a
	// credential never reaches the command line. See tokenOnCommandLine.
	c.fs.StringVar(&c.token, "token", "", "refused: set GITHUB_TOKEN or GH_TOKEN instead, or sign in with gh")
	c.fs.BoolVar(&c.anonymous, "anonymous", false, "run with no credential at all, using only surfaces that need none (heavily reduced)")
	c.fs.StringVar(&c.cachePath, "cache", "", "cache database path (default: user cache dir)")
	c.fs.BoolVar(&c.noCache, "no-cache", false, "ignore the cache and refetch everything")
	c.fs.BoolVar(&c.verbose, "verbose", false, "log every API call to stderr")

	c.fs.BoolVar(&c.deep, "deep", true, "run the expensive collectors (per repo commits, PR slicing)")
	c.fs.BoolVar(&c.languages, "languages", false, "fetch the language breakdown (one extra core call per repo)")
	c.fs.BoolVar(&c.forks, "forks", false, "keep third party forks in the repository inventory")
	c.fs.BoolVar(&c.noPivot, "no-pivot", false, "skip identity pivots (they spend the scarce search bucket)")
	c.fs.BoolVar(&c.noOrgRepos, "no-org-repos", false, "do not enumerate every repository of each organization")
	c.fs.IntVar(&c.maxRepos, "max-repos", 0, "cap owned repositories collected (0 means no cap)")
	c.fs.IntVar(&c.commitRepos, "commit-repos", 25, "how many repositories get per commit detail (0 means every one)")
	c.fs.IntVar(&c.commitsPerRepo, "commits-per-repo", 300, "cap commits fetched per repository (0 means no cap)")
	c.fs.IntVar(&c.sinceYear, "since", 0, "earliest year to walk contributions (0 means account creation)")
	c.fs.StringVar(&c.only, "only", "", "comma separated collectors to run exclusively")
	c.fs.StringVar(&c.skip, "skip", "", "comma separated collectors to skip")
	c.fs.DurationVar(&c.timeout, "timeout", 30*time.Minute, "overall deadline for the scan")

	c.fs.BoolVar(&c.resume, "resume", false, "continue the last scan of this account if it was cut short, instead of starting over")
	c.fs.BoolVar(&c.fresh, "fresh", false, "discard any saved partial scan of this account before starting")
	c.fs.BoolVar(&c.noRelations, "no-relations", false, "skip the relationship ranking collector")
	c.fs.BoolVar(&c.noExternal, "no-external", false, "ask GitHub only: no package registry, Keybase, Wayback Machine or other outside service is told which account is being looked up")
	c.fs.IntVar(&c.contributorRepos, "contributor-repos", 25, "repositories to read contributor lists from, the co-coding signal (0 means every one)")
	c.fs.IntVar(&c.stargazerRepos, "stargazer-repos", 10, "owned repositories to read stargazers from (0 disables the star signal)")
	c.fs.IntVar(&c.stargazerPages, "stargazer-pages", 3, "pages of 100 stargazers per repository (0 disables the star signal)")
	c.fs.IntVar(&c.relationTop, "relation-top", 150, "how many ranked accounts to keep (0 means keep all of them)")
	return c
}

func (c *commonFlags) scanOptions() scan.Options {
	o := scan.DefaultOptions()
	// Flags override the defaults field by field. Building the struct from
	// scratch here would switch off every option that has no flag yet.
	opt := collect.DefaultOptions()
	opt.MaxRepos = c.maxRepos
	opt.FetchLanguages = c.languages
	opt.CommitRepos = c.commitRepos
	opt.CommitsPerRepo = c.commitsPerRepo
	opt.IncludeForks = c.forks
	opt.SinceYear = c.sinceYear
	opt.OrgRepos = !c.noOrgRepos
	opt.Pivot = !c.noPivot
	opt.Deep = c.deep
	opt.Relations = !c.noRelations
	opt.External = !c.noExternal
	opt.ContributorRepos = c.contributorRepos
	opt.StargazerRepos = c.stargazerRepos
	opt.StargazerPages = c.stargazerPages
	opt.RelationTop = c.relationTop
	o.Collect = opt
	o.Resume = c.resume
	o.Fresh = c.fresh
	// Checked in checkCollectorNames, which every command that builds these
	// calls before it spends anything.
	o.Only = splitList(c.only)
	o.Skip = splitList(c.skip)
	return o
}

func splitList(s string) []string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	parts := strings.Split(s, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// build wires a client and a store from the flags.
func (c *commonFlags) build() (*ghclient.Client, *store.Store, error) {
	if c.token != "" {
		return nil, nil, tokenOnCommandLine()
	}
	var st *store.Store
	if !c.noCache {
		s, err := store.Open(c.cachePath)
		if err != nil {
			return nil, nil, err
		}
		st = s
	}
	opts := []ghclient.Option{ghclient.WithVerbose(c.verbose), ghclient.WithAnonymous(c.anonymous)}
	if st != nil {
		opts = append(opts, ghclient.WithStore(st))
	}
	client := ghclient.New(opts...)
	if client.Anonymous() {
		// Supported, but it is a much smaller scan and the operator should
		// know that before they read the report, not after.
		fmt.Fprintln(os.Stderr,
			"warning: no GitHub token. Anonymous budgets are 60 core calls per hour, 10 search\n"+
				"         calls per minute, and GraphQL is unavailable, so cross repository\n"+
				"         contribution history cannot be collected. Run `gh auth login` or set\n"+
				"         GITHUB_TOKEN for a full scan.")
	}
	return client, st, nil
}

func cmdScan(ctx context.Context, args []string) error {
	c := newCommonFlags("scan")
	format := c.fs.String("format", "md", "output format: md, json, ndjson, csv")
	section := c.fs.String("section", "repos", "csv section: "+joinSections())
	outPath := c.fs.String("out", "", "write to this file instead of stdout")
	quiet := c.fs.Bool("quiet", false, "suppress progress output on stderr")
	pos, err := parsePositional(c.fs, args)
	if err != nil {
		return helpIsNotAnError(err)
	}
	if len(pos) < 1 {
		c.fs.Usage()
		return errors.New("scan needs a username")
	}
	if len(pos) > 1 {
		// Silently dropped before, so "scan torvalds -deep false" ran a deep
		// scan and threw the "false" away, and "scan a b" scanned only a.
		return fmt.Errorf("scan takes one username, got %d: %s", len(pos), strings.Join(pos, " "))
	}
	target := pos[0]
	// Before any work: a typo in either used to cost the whole scan, and
	// --out is created, and so truncated, before the format is looked at.
	if err := checkOutputChoice(*format, *section); err != nil {
		return err
	}
	if err := c.checkCollectors(); err != nil {
		return err
	}

	client, st, err := c.build()
	if err != nil {
		return err
	}
	if st != nil {
		defer st.Close()
	}

	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()

	// A typed nil pointer stored in an interface is not nil, so the store is
	// attached only when it actually exists.
	runner := &scan.Runner{Client: client}
	if st != nil {
		runner.Store = st
	}
	if !*quiet {
		runner.OnEvent = func(e scan.Event) {
			if e.Err != nil {
				fmt.Fprintf(os.Stderr, "  [%d/%d] %-11s %s\n", e.Done, e.Total, e.Collector, e.Message)
				return
			}
			if e.Total > 0 {
				fmt.Fprintf(os.Stderr, "  [%d/%d] %-11s %s\n", e.Done, e.Total, e.Collector, e.Message)
			} else {
				fmt.Fprintf(os.Stderr, "          %-11s %s\n", e.Collector, e.Message)
			}
		}
		fmt.Fprintf(os.Stderr, "gosint %s scanning %q\n", version, target)
	}

	report, err := runner.Run(ctx, target, c.scanOptions())
	if err != nil {
		return err
	}
	if !*quiet {
		printRateFooter(client)
	}
	if err := writeReport(&report, *format, *section, *outPath); err != nil {
		return err
	}
	// What the scan could not read, on the one surface a script reads. CSV
	// carries no warnings and --quiet hides the running commentary, so
	// without this a collector that failed and an account with nothing to
	// find produce the same bytes and the same status.
	if n := report.Gaps(); n > 0 {
		fmt.Fprintf(os.Stderr, "%d gap(s) recorded: the report says which, and what they leave unsaid\n", n)
	}
	// And a scan that was interrupted or ran out of time is not a scan that
	// finished. Run records that as a warning and returns no error, so
	// without this a wrapper testing the status cannot tell a complete scan
	// from one that stopped a quarter of the way through.
	if err := ctx.Err(); err != nil {
		fmt.Fprintf(os.Stderr, "the scan stopped early (%v); what was collected is in the report\n", err)
		return err
	}
	return nil
}

func writeReport(r *model.Report, format, section, outPath string) error {
	out := os.Stdout
	if outPath != "" {
		// A report is of data nobody can collect again at the same moment
		// in time, so replacing one is worth a word. The file is still
		// replaced: saying so is the whole of it.
		if info, err := os.Stat(outPath); err == nil && info.Mode().IsRegular() {
			fmt.Fprintf(os.Stderr, "replacing %s (%d bytes, last written %s)\n",
				outPath, info.Size(), info.ModTime().UTC().Format(time.RFC3339))
		}
		f, err := os.Create(outPath)
		if err != nil {
			return err
		}
		defer f.Close()
		out = f
	}
	switch strings.ToLower(format) {
	case "md", "markdown":
		return export.Markdown(out, r)
	case "json":
		return export.JSON(out, r)
	case "ndjson", "jsonl":
		return export.NDJSON(out, r)
	case "csv":
		return export.CSV(out, r, export.CSVSection(section))
	default:
		return fmt.Errorf("unknown format %q", format)
	}
}

func joinSections() string {
	all := export.Sections()
	out := make([]string, 0, len(all))
	for _, s := range all {
		out = append(out, string(s))
	}
	return strings.Join(out, ", ")
}

func printRateFooter(c *ghclient.Client) {
	parts := make([]string, 0, 5)
	for _, s := range c.RateSnapshot() {
		parts = append(parts, fmt.Sprintf("%s %d/%d", s.Bucket, s.Remaining, s.Limit))
	}
	fmt.Fprintf(os.Stderr, "\nquota left: %s\n\n", strings.Join(parts, "  "))
}

func cmdTUI(ctx context.Context, args []string) error {
	c := newCommonFlags("tui")
	pos, err := parsePositional(c.fs, args)
	if err != nil {
		return helpIsNotAnError(err)
	}
	client, st, err := c.build()
	if err != nil {
		return err
	}
	if st != nil {
		defer st.Close()
	}
	target := ""
	if len(pos) > 0 {
		target = pos[0]
	}
	if err := c.checkCollectors(); err != nil {
		return err
	}
	// The deadline this command took and then did not apply. Every scan the
	// TUI drives ran unbounded while --timeout sat in the usage text.
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	return tui.Run(ctx, tui.Config{
		Client:  client,
		Store:   st,
		Target:  target,
		Options: c.scanOptions(),
		Version: version,
	})
}

func cmdServe(ctx context.Context, args []string) error {
	c := newCommonFlags("serve")
	addr := c.fs.String("addr", "127.0.0.1:7788", "listen address")
	open := c.fs.Bool("open", false, "print the URL prominently on start")
	asHosted := c.fs.Bool("hosted", false, "serve the stateless interface a serverless deployment runs, for testing that path locally")
	pos, err := parsePositional(c.fs, args)
	if err != nil {
		return helpIsNotAnError(err)
	}
	client, st, err := c.build()
	if err != nil {
		return err
	}
	if st != nil {
		defer st.Close()
	}
	target := ""
	if len(pos) > 0 {
		target = pos[0]
	}
	return web.Serve(ctx, web.Config{
		Addr:          *addr,
		Client:        client,
		Store:         st,
		InitialTarget: target,
		Options:       c.scanOptions(),
		Version:       version,
		Announce:      *open,
		Hosted:        *asHosted,
	})
}

func cmdRuns(args []string) error {
	fs := flag.NewFlagSet("runs", flag.ContinueOnError)
	cachePath := fs.String("cache", "", "cache database path")
	limit := fs.Int("limit", 20, "how many runs to list (0 or less means the default of 20)")
	pos, err := parsePositional(fs, args)
	if err != nil {
		return helpIsNotAnError(err)
	}
	st, err := store.Open(*cachePath)
	if err != nil {
		return err
	}
	defer st.Close()
	target := ""
	if len(pos) > 0 {
		target = pos[0]
	}
	runs, err := st.ListRuns(target, *limit)
	if err != nil {
		return err
	}
	if len(runs) == 0 {
		fmt.Println("no runs stored yet at " + st.Path())
		return nil
	}
	// The kind is in the listing because the target alone does not say what a
	// row is: a repository history is filed under owner/name and a scan under
	// a login, and the two are not the same kind of report.
	fmt.Printf("%-6s %-12s %-30s %-20s %s\n", "ID", "KIND", "TARGET", "STARTED", "STATE")
	for _, r := range runs {
		state := "incomplete"
		if r.Complete {
			state = "complete"
		}
		fmt.Printf("%-6d %-12s %-30s %-20s %s\n", r.ID, runKindLabel(r.Kind), r.Target, r.StartedAt.Format("2006-01-02 15:04:05"), state)
	}
	return nil
}

// runKindLabel names a run's kind for a person reading a listing.
func runKindLabel(kind store.RunKind) string {
	if kind == store.KindRepoHistory {
		return "repo"
	}
	return "scan"
}

func cmdShow(args []string) error {
	fs := flag.NewFlagSet("show", flag.ContinueOnError)
	cachePath := fs.String("cache", "", "cache database path")
	format := fs.String("format", "md", "output format: md, json, ndjson, csv")
	section := fs.String("section", "repos", "csv section: "+joinSections())
	outPath := fs.String("out", "", "write to this file instead of stdout")
	pos, err := parsePositional(fs, args)
	if err != nil {
		return helpIsNotAnError(err)
	}
	if len(pos) < 1 {
		return errors.New("show needs a run id, or a name to show its latest run: a username, or a repository as owner/name. " +
			"GitHub allows an all digit login, so write @name to mean the account and not the run id")
	}
	st, err := store.Open(*cachePath)
	if err != nil {
		return err
	}
	defer st.Close()

	var blob []byte
	var kind store.RunKind
	arg := strings.TrimSpace(pos[0])
	name := strings.TrimPrefix(arg, "@")
	switch id, convErr := parseInt64(arg); {
	case strings.HasPrefix(arg, "@"):
		// Asked for by name, whatever the name looks like.
		blob, kind, err = st.LatestRunKind(name)
	case convErr == nil:
		blob, kind, err = st.LoadRunKind(id)
		// GitHub allows an all digit login, so "show 123" is ambiguous and
		// used to resolve against the account every time: a scan of the
		// account named 123 was unreachable by name and the answer was
		// "no such run". When no run carries the id, try the account
		// before giving up, and say which reading answered.
		if err != nil {
			if blob2, kind2, err2 := st.LatestRunKind(name); err2 == nil {
				fmt.Fprintf(os.Stderr, "no run has id %s; showing the latest run of the account named %s instead. "+
					"Write @%s to ask for the account outright\n", arg, name, name)
				blob, kind, err = blob2, kind2, nil
			}
		}
	default:
		blob, kind, err = st.LatestRunKind(name)
	}
	if err != nil {
		return err
	}
	// What the blob holds depends on the kind. Decoding a repository history
	// as a report would succeed and print an empty scan of an account that
	// was never scanned.
	if kind == store.KindRepoHistory {
		switch strings.ToLower(*format) {
		case "md", "markdown", "json":
		default:
			return fmt.Errorf("that run is a repository commit history, which is written as md or json, not %q", *format)
		}
		history, convErr := decodeHistory(blob)
		if convErr != nil {
			return convErr
		}
		return writeHistory(&history, *format, *outPath)
	}
	report, err := model.Decode(blob)
	if err != nil {
		return err
	}
	return writeReport(&report, *format, *section, *outPath)
}

func cmdCache(args []string) error {
	fs := flag.NewFlagSet("cache", flag.ContinueOnError)
	cachePath := fs.String("cache", "", "cache database path")
	olderThan := fs.Duration("older-than", 0, "only purge entries older than this (0 purges everything)")
	pos, err := parsePositional(fs, args)
	if err != nil {
		return helpIsNotAnError(err)
	}
	if len(pos) < 1 || pos[0] != "purge" {
		return errors.New("usage: gosint cache purge [-older-than 24h]")
	}
	st, err := store.Open(*cachePath)
	if err != nil {
		return err
	}
	defer st.Close()
	n, err := st.PurgeCache(*olderThan)
	if err != nil {
		return err
	}
	fmt.Printf("purged %d cached responses from %s\n", n, st.Path())
	return nil
}
