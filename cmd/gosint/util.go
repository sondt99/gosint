package main

import (
	"errors"
	"flag"
	"fmt"
	"strconv"
	"strings"

	"github.com/sondt99/gosint/internal/export"
	"github.com/sondt99/gosint/internal/scan"
)

// parsePositional parses args allowing flags to appear after positional
// arguments. Go's flag package stops at the first non flag token, which makes
// the natural invocation "gosint scan torvalds --format json" silently ignore
// every flag. Looping the parser fixes that without a third party dependency.
func parsePositional(fs *flag.FlagSet, args []string) ([]string, error) {
	var positional []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		rest := fs.Args()
		if len(rest) == 0 {
			return positional, nil
		}
		positional = append(positional, rest[0])
		args = rest[1:]
	}
}

func parseInt64(s string) (int64, error) { return strconv.ParseInt(s, 10, 64) }

// checkOutputChoice refuses a format or a CSV section this build does not
// know, before any work is done.
//
// It used to be found out at the end: writeReport creates, and so truncates,
// --out before it looks at the format, and the CSV section is checked later
// still. A typo therefore cost a whole scan and emptied whatever the
// destination held. Every sibling command already checks first.
func checkOutputChoice(format, section string) error {
	switch strings.ToLower(format) {
	case "md", "markdown", "json", "ndjson", "jsonl":
		return nil
	case "csv":
		for _, s := range export.Sections() {
			if strings.EqualFold(string(s), section) {
				return nil
			}
		}
		return fmt.Errorf("unknown csv section %q, want one of: %s", section, joinSections())
	default:
		return fmt.Errorf("unknown format %q, want md, json, ndjson or csv", format)
	}
}

// checkCollectorNames refuses a collector name no collector answers to.
//
// --only with a name that matches nothing leaves an EMPTY pipeline: not one
// collector runs, and every section of the report says it was left out "by
// request", which is true of the thirty the caller did not name and false of
// the one they did.
func checkCollectorNames(what string, names []string) error {
	known := scan.Names()
	for _, want := range names {
		found := false
		for _, have := range known {
			if strings.EqualFold(have, want) {
				found = true
				break
			}
		}
		if !found {
			return fmt.Errorf("--%s names %q, which is not a collector; the collectors are: %s",
				what, want, strings.Join(known, ", "))
		}
	}
	return nil
}

// tokenOnCommandLine is the answer to --token.
//
// A credential on a command line is visible to every other user on the
// machine through the process list, and is written into the shell's history.
// This project states that rule for the database credential and used to
// break it for this one. There are four ways to hand the token over that do
// not put it there.
func tokenOnCommandLine() error {
	return errors.New("--token is refused: a credential on a command line is in the process list and the shell history. " +
		"Set GITHUB_TOKEN or GH_TOKEN in the environment instead, or sign in with \"gh auth login\" and this will find it")
}

// helpIsNotAnError turns the flag package's answer to -h into a clean exit.
//
// ContinueOnError hands back flag.ErrHelp after it has already printed the
// usage text the caller asked for. Returning that to main printed
// "error: flag: help requested" underneath and exited 1, on the very
// invocation the top level usage tells people to run.
func helpIsNotAnError(err error) error {
	if errors.Is(err, flag.ErrHelp) {
		return nil
	}
	return err
}

// checkCollectors refuses a collector name --only or --skip invents.
func (c *commonFlags) checkCollectors() error {
	if err := checkCollectorNames("only", splitList(c.only)); err != nil {
		return err
	}
	return checkCollectorNames("skip", splitList(c.skip))
}
