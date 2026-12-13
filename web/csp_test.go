package web

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"os"
	"regexp"
	"strings"
	"testing"
)

// The content security policy is written down twice: here, for the server
// this package is, and in vercel.json, for the deployment, which never runs
// this code. Two copies of one rule drift, and the way this one would drift
// is the worst way: a policy that is merely out of date on the deployment
// still looks right in the repository.
//
// So both are checked here, against each other and against the page itself.

// inlineScript finds a script with a body and no src. The policy's hash is
// over exactly the bytes between the tags, which is why this takes them
// untouched: a single space added to the built file is a different hash and
// a page whose script the browser then refuses to run.
var inlineScript = regexp.MustCompile(`(?s)<script(?:\s[^>]*)?>(.*?)</script>`)

func inlineHashes(t *testing.T, html string) []string {
	t.Helper()
	var out []string
	for _, m := range inlineScript.FindAllStringSubmatch(html, -1) {
		whole, body := m[0], m[1]
		// A tag with a src is a file, which 'self' covers.
		if strings.Contains(strings.SplitN(whole, ">", 2)[0], " src=") {
			continue
		}
		if strings.TrimSpace(body) == "" {
			continue
		}
		sum := sha256.Sum256([]byte(body))
		out = append(out, "'sha256-"+base64.StdEncoding.EncodeToString(sum[:])+"'")
	}
	return out
}

// TestEveryInlineScriptOnThePageIsAllowedByItsHash. The page carries one, and
// it has to be one: the colour the reader chose must be on the document
// before anything is painted, and the bundle is a module, which runs after
// the document is parsed. Allowing it by hash is what keeps script-src from
// having to say 'unsafe-inline', which would allow every inline script on
// the page including one that arrived in text somebody else wrote.
//
// This test is also how the hash is kept right. Change the script and this
// fails with the value to paste.
func TestEveryInlineScriptOnThePageIsAllowedByItsHash(t *testing.T) {
	html := string(IndexHTML())
	if html == "" {
		t.Fatal("the built page is not embedded")
	}
	hashes := inlineHashes(t, html)
	if len(hashes) == 0 {
		// Not a failure to fix by deleting this test: if the inline script
		// has gone, the hash in the policy is dead weight and should go too.
		if strings.Contains(contentSecurityPolicy, "sha256-") {
			t.Error("the policy allows a script by hash and the page has no inline script left; remove the hash")
		}
		return
	}
	for _, want := range hashes {
		if !strings.Contains(contentSecurityPolicy, want) {
			t.Errorf("the page has an inline script the policy does not allow.\npaste into script-src: %s\npolicy: %s", want, contentSecurityPolicy)
		}
	}
	// And nothing is allowed that is not on the page any more.
	for _, part := range strings.Fields(contentSecurityPolicy) {
		if !strings.HasPrefix(part, "'sha256-") {
			continue
		}
		part = strings.TrimSuffix(part, ";")
		found := false
		for _, want := range hashes {
			if part == want {
				found = true
			}
		}
		if !found {
			t.Errorf("the policy allows %s, which no script on the page matches", part)
		}
	}
}

// TestTheDeploymentSendsTheSamePolicyThisServerDoes. vercel.json is what runs
// in front of readers, and nothing in the Go tests would otherwise notice it
// saying something else.
func TestTheDeploymentSendsTheSamePolicyThisServerDoes(t *testing.T) {
	blob, err := os.ReadFile("../vercel.json")
	if err != nil {
		t.Fatalf("vercel.json could not be read: %v", err)
	}
	var conf struct {
		Headers []struct {
			Source  string `json:"source"`
			Headers []struct {
				Key   string `json:"key"`
				Value string `json:"value"`
			} `json:"headers"`
		} `json:"headers"`
	}
	if err := json.Unmarshal(blob, &conf); err != nil {
		t.Fatalf("vercel.json is not JSON: %v", err)
	}
	found := ""
	for _, rule := range conf.Headers {
		for _, h := range rule.Headers {
			if strings.EqualFold(h.Key, "Content-Security-Policy") {
				found = h.Value
			}
		}
	}
	if found == "" {
		t.Fatal("vercel.json sends no content security policy at all")
	}
	if found != contentSecurityPolicy {
		t.Errorf("the deployment and this server send different policies.\ndeployment: %s\nserver:     %s", found, contentSecurityPolicy)
	}
}

// TestThePolicyStillRefusesWhatItIsFor. A hash was added to
// script-src, and the thing to be sure of after that is that it was added and
// nothing was loosened on the way past.
func TestThePolicyStillRefusesWhatItIsFor(t *testing.T) {
	for _, must := range []string{
		"default-src 'self'",
		"object-src 'none'",
		"base-uri 'none'",
		"frame-ancestors 'none'",
		"form-action 'self'",
		"connect-src 'self'",
	} {
		if !strings.Contains(contentSecurityPolicy, must) {
			t.Errorf("the policy no longer says %q", must)
		}
	}
	// 'unsafe-inline' and 'unsafe-eval' are the two the hash exists to avoid.
	// style-src has the first and that is a separate, older decision: Tailwind
	// writes style attributes. Script must have neither.
	script := ""
	for _, part := range strings.Split(contentSecurityPolicy, ";") {
		if strings.HasPrefix(strings.TrimSpace(part), "script-src") {
			script = part
		}
	}
	if script == "" {
		t.Fatal("the policy says nothing about scripts")
	}
	for _, never := range []string{"'unsafe-inline'", "'unsafe-eval'", "*", "data:", "https:"} {
		if strings.Contains(script, never) {
			t.Errorf("script-src allows %s: %q", never, strings.TrimSpace(script))
		}
	}
}
