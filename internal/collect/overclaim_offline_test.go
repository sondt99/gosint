package collect

import "testing"

// Two over-claims found by reading the collectors against what GitHub
// actually returns. Both wrote model.Verified onto something that was not
// so, which is the one defect this whole tool is built to avoid: a reader
// takes a verified row as GitHub's own word.

// A discussion that says @benjamin does not address @ben. The excerpt was
// searched with a plain Contains, so a longer login containing the target's
// as a prefix promoted the row from a text match that "could be another use
// of the same word" to a verified mention, with a note telling the reader
// the quoted passage addresses the account by name.
func TestADiscussionNamingALongerLoginDoesNotAddressThisOne(t *testing.T) {
	for _, c := range []struct {
		text, login string
		want        bool
	}{
		{"thanks @ben for the fix", "ben", true},
		{"@ben", "ben", true},
		{"(@ben)", "ben", true},
		{"cc @ben, @carol", "ben", true},
		{"@BEN please look", "ben", true},
		{"ping @ben-smith", "ben-smith", true},

		// The name goes on, so it is not this account.
		{"thanks @benjamin for the fix", "ben", false},
		{"cc @ben-smith", "ben", false},
		{"@ben2 opened this", "ben", false},
		// The @ is in an address, not a mention.
		{"mail someone@ben.example", "ben", false},
		{"see list@ben", "ben", false},
		// A longer login is not addressed by a shorter one either.
		{"thanks @ben", "benjamin", false},
		{"no mention here", "ben", false},
		{"", "ben", false},
		{"@ben", "", false},

		// A scoped package name is not a mention. A login holds letters,
		// digits and hyphens and nothing else, so only those characters
		// used to say the @ had started some other word, and a slash went
		// straight through: every discussion quoting @babel/core read as
		// the babel organization being addressed, marked verified, with a
		// note saying the quoted passage addresses the account by name.
		// babel, types and vue are all real organizations on GitHub.
		{"upgrade @babel/core to 7", "babel", false},
		{"install @types/node", "types", false},
		{"we use @vue/cli here", "vue", false},
		// A team is not the account either.
		{"cc @acme/platform-team", "acme", false},
		// An underscore cannot be in a login, so the word is not the login.
		{"the @ben_old account", "ben", false},
		{"see https://example.com/@ben", "ben", false},
		// The scope itself, addressed on its own, still is one.
		{"thanks @babel", "babel", true},
		{"@babel.", "babel", true},
	} {
		if got := textAddressesAccount(c.text, c.login); got != c.want {
			t.Errorf("textAddressesAccount(%q, %q) = %v, want %v", c.text, c.login, got, c.want)
		}
	}
}

// A signature names its key by fingerprint and GitHub lists keys by id, so
// the two were never equal and every key read off a commit was reported as
// one the profile no longer lists: "it was rotated, removed, or never
// uploaded", at the top of the signing table, marked verified, about a key
// sitting on the profile in plain sight.
func TestAFingerprintAndTheKeyIDGitHubListsAreTheSameKey(t *testing.T) {
	const id = "B5690EEEBB952194"
	for _, c := range []struct {
		name, issuer, want string
	}{
		{"a key id is already an id", id, id},
		{"a version 4 fingerprint ends with its id", "968479A1AFF927E37D1A566B" + id, id},
		{"a version 5 fingerprint begins with its id", id + "968479A1AFF927E37D1A566B968479A1AFF927E37D1A566B", id},
		{"lower case is the same key", "968479a1aff927e37d1a566bb5690eeebb952194", id},
		{"spacing is not part of a key", "  " + id + "  ", id},
		// Nothing is invented out of a length the format does not use.
		{"a length the format does not use is handed back", "ABCD", "ABCD"},
		{"nothing stays nothing", "", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := pgpKeyID(c.issuer); got != c.want {
				t.Errorf("pgpKeyID(%q) = %q, want %q", c.issuer, got, c.want)
			}
		})
	}
}

// Both spellings of GitHub's own web flow keys must reach the table that
// names them, or a commit made through the web interface is kept as a key of
// the account's own and then reported as a key it no longer lists.
func TestBothSpellingsOfGitHubsWebKeyAreRecognised(t *testing.T) {
	for _, issuer := range []string{
		"B5690EEEBB952194",
		"968479A1AFF927E37D1A566BB5690EEEBB952194",
		"4AEE18F83AFDEB23",
		// The earlier key as a fingerprint: this is the spelling that used
		// to miss the table entirely.
		"5DE3E0509C47EA3CF04A42D34AEE18F83AFDEB23",
	} {
		if _, web := githubWebKeys[pgpKeyID(issuer)]; !web {
			t.Errorf("%q was not recognised as GitHub's web flow key", issuer)
		}
	}
	// A real person's key is not GitHub's.
	for _, issuer := range []string{
		"0123456789ABCDEF",
		"968479A1AFF927E37D1A566B0123456789ABCDEF",
	} {
		if _, web := githubWebKeys[pgpKeyID(issuer)]; web {
			t.Errorf("%q was taken for GitHub's web flow key", issuer)
		}
	}
}
