package main

import (
	"errors"
	"flag"
	"strings"
	"testing"

	"github.com/sondt99/gosint/internal/scan"
)

// TestACredentialIsNeverTakenOnTheCommandLine. A token given as --token is
// in the process list for every other user on the machine, and in the shell
// history afterwards. This project states that rule for the database
// credential and broke it for this one. There are four ways to hand the
// token over that do not put it there, so the flag bought nothing.
func TestACredentialIsNeverTakenOnTheCommandLine(t *testing.T) {
	c := newCommonFlags("scan")
	if _, err := parsePositional(c.fs, []string{"--token", "ghp_example", "octocat"}); err != nil {
		t.Fatalf("the flag no longer parses, so a script carrying it gets no worded answer: %v", err)
	}
	_, _, err := c.build()
	if err == nil {
		t.Fatal("a token on the command line was accepted")
	}
	for _, says := range []string{"process list", "shell history", "GITHUB_TOKEN"} {
		if !strings.Contains(err.Error(), says) {
			t.Errorf("the refusal does not mention %q: %v", says, err)
		}
	}
	if strings.Contains(err.Error(), "ghp_example") {
		t.Errorf("the refusal repeats the credential: %v", err)
	}
}

// TestAnInventedCollectorNameIsRefused. --only with a name no collector
// answers to left an EMPTY pipeline: not one collector ran, and every
// section of the report said it was left out "by request", which is true of
// the thirty the caller did not name and false of the one they did.
func TestAnInventedCollectorNameIsRefused(t *testing.T) {
	real := scan.Names()
	if len(real) == 0 {
		t.Fatal("no collectors to test against")
	}
	for _, c := range []struct {
		what, name string
		wantErr    bool
	}{
		{"only", "commit", true}, // the collector is "commits"
		{"skip", "nonesuch", true},
		{"only", real[0], false},
		{"only", strings.ToUpper(real[0]), false}, // matching ignores case
	} {
		err := checkCollectorNames(c.what, []string{c.name})
		if (err != nil) != c.wantErr {
			t.Errorf("--%s %q: err = %v, want error %v", c.what, c.name, err, c.wantErr)
		}
		if err != nil && !strings.Contains(err.Error(), real[0]) {
			t.Errorf("--%s %q does not list the real collectors: %v", c.what, c.name, err)
		}
	}
}

// TestTheOutputChoiceIsCheckedBeforeAnythingIsSpent. writeReport creates,
// and so truncates, --out before it looks at the format, and the CSV section
// was checked later still. A typo cost a whole scan and emptied whatever the
// destination held.
func TestTheOutputChoiceIsCheckedBeforeAnythingIsSpent(t *testing.T) {
	for _, c := range []struct {
		format, section string
		wantErr         bool
	}{
		{"md", "repos", false},
		{"json", "anything", false}, // the section is only read for csv
		{"csv", "repos", false},
		{"csv", "repoz", true},
		{"pdf", "repos", true},
	} {
		err := checkOutputChoice(c.format, c.section)
		if (err != nil) != c.wantErr {
			t.Errorf("format %q section %q: err = %v, want error %v", c.format, c.section, err, c.wantErr)
		}
	}
}

// TestAskingForHelpIsNotAFailure. ContinueOnError hands back flag.ErrHelp
// after printing the usage text that was asked for. Returning it printed
// "error: flag: help requested" underneath and exited 1, on the very
// invocation the top level usage tells people to run.
func TestAskingForHelpIsNotAFailure(t *testing.T) {
	if err := helpIsNotAnError(flag.ErrHelp); err != nil {
		t.Errorf("-h came back as an error: %v", err)
	}
	real := errors.New("flag provided but not defined: -nonesuch")
	if err := helpIsNotAnError(real); err == nil {
		t.Error("a real flag error was swallowed")
	}
}
