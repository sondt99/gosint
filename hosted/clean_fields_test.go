package hosted

import (
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/sondt99/gosint/internal/model"
)

// TestCleanRefusesACraftedAddressAtTheDoor. An address goes into a code
// search between quotes. One carrying a quote closes it and has the rest
// read as qualifiers on the deployment's own token, which turns the
// collector into an oracle for whether a string appears in somebody's
// private code. The collector refuses it too; this is the door it came
// through, and a report's own fields were never looked at here.
func TestCleanRefusesACraftedAddressAtTheDoor(t *testing.T) {
	for _, addr := range []string{
		`x" org:acme path:/ "`,
		`a@b.com" OR "c`,
		"spaced out@example.com",
		"no-at-sign",
		"trailing@example.com ",
		`"@example.com`,
	} {
		rep := model.Report{Target: "target", Emails: []model.Email{{Address: addr}}}
		if n := Clean(&rep); n != 1 || len(rep.Emails) != 0 {
			t.Errorf("Clean kept %q: dropped %d, %d left", addr, n, len(rep.Emails))
		}
	}
	// And an ordinary one is kept, so the guard is a shape test and not a
	// section that always empties.
	rep := model.Report{Target: "target", Emails: []model.Email{{Address: "a.friend@example.com", Count: 3}}}
	if n := Clean(&rep); n != 0 || len(rep.Emails) != 1 {
		t.Errorf("an ordinary address was dropped: %d dropped, %d left", n, len(rep.Emails))
	}
}

// TestCleanChecksTheOtherListsThatCarryAName: a login, a repository, a
// branch and an advisory id each become part of a request made with the
// deployment's credential, and none of these lists was looked at.
func TestCleanChecksTheOtherListsThatCarryAName(t *testing.T) {
	rep := model.Report{
		Target:     "target",
		Identities: []model.Identity{{Login: "../../etc"}, {Login: "a-friend"}},
		Forks: []model.Fork{
			{Repo: "owner/name", ParentDefault: "main"},
			{Repo: "owner/name", ParentDefault: "ma in?q=x"},
			{Repo: "not a repo"},
		},
		Advisories: []model.Advisory{{GHSAID: "GHSA-xxxx-xxxx-xxxx"}, {GHSAID: "../../x"}},
		Activity:   []model.Activity{{Repo: "owner/name"}, {Repo: "owner/../x"}},
		Relations: []model.Relation{
			{Login: "a-friend", SharedRepos: []string{"owner/name"}},
			{Login: "a-friend", SharedRepos: []string{"owner/name; rm -rf /"}},
			{Login: "a-friend", SharedOrgs: []string{"not an org"}},
		},
	}
	dropped := Clean(&rep)
	if len(rep.Identities) != 1 || len(rep.Forks) != 1 || len(rep.Advisories) != 1 ||
		len(rep.Activity) != 1 || len(rep.Relations) != 1 {
		t.Fatalf("identities %d forks %d advisories %d activity %d relations %d, want one each",
			len(rep.Identities), len(rep.Forks), len(rep.Advisories), len(rep.Activity), len(rep.Relations))
	}
	if dropped != 7 {
		t.Errorf("dropped = %d, want 7", dropped)
	}
}

// TestTheAdminTokenIsNeverForwardedToGitHub. One header, two credentials:
// the write and removal routes read Authorization as this deployment's own
// admin token, and Token reads it as a visitor's GitHub token. An operator
// who sent the admin token to a scan route would have the deployment's
// secret forwarded to api.github.com.
func TestTheAdminTokenIsNeverForwardedToGitHub(t *testing.T) {
	const admin = "an-admin-secret-nobody-should-send-to-github"
	t.Setenv(adminTokenVar, admin)

	r := httptest.NewRequest(http.MethodGet, "/api/step", nil)
	r.Header.Set("Authorization", "Bearer "+admin)
	if got := Token(r); got != "" {
		t.Errorf("the deployment's own secret was handed out as a GitHub token: %q", got)
	}

	// A visitor's own token on the same header still works.
	r2 := httptest.NewRequest(http.MethodGet, "/api/step", nil)
	r2.Header.Set("Authorization", "Bearer "+visitorToken)
	if got := Token(r2); got != visitorToken {
		t.Errorf("Token = %q, want the visitor's own token", got)
	}

	// With no admin token configured, an empty header matches nothing.
	os.Unsetenv(adminTokenVar)
	if isAdminToken("") || isAdminToken("anything") {
		t.Errorf("isAdminToken matched with no admin token configured")
	}
}
