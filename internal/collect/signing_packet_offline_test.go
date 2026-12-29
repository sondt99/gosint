package collect

import (
	"bytes"
	"testing"
)

// A packet header says how long its body is, in one of seven ways, and the
// number it says is a number somebody else wrote. These pin each of the
// seven, and pin what happens when the number is a lie. They are written out
// rather than fuzzed because a fuzzer is a thing you choose to run and these
// have to hold on every commit.

func TestAPacketIsReadInEachOfTheLengthFormats(t *testing.T) {
	body := []byte{1, 2, 3, 4}
	// The two byte form counts ((n-192)<<8) + next + 192, so the shortest
	// body it can describe is 192 bytes. A four byte body cannot be written
	// in it at all, which is the point of the form.
	long := bytes.Repeat([]byte{7}, 192)
	cases := []struct {
		name string
		raw  []byte
		want []byte
		tag  int
	}{
		// Old format: the top bit set, the tag in four bits, then two bits
		// saying how the length is counted. 0x88 is tag 2, one length byte.
		{"old format, one length byte", append([]byte{0x88, 4}, body...), body, 2},
		{"old format, two length bytes", append([]byte{0x89, 0, 4}, body...), body, 2},
		{"old format, four length bytes", append([]byte{0x8a, 0, 0, 0, 4}, body...), body, 2},
		// Length type 3 is indeterminate: the body is the rest of the stream.
		{"old format, length not given", append([]byte{0x8b}, body...), body, 2},

		// New format: the top two bits set, the tag in six.
		{"new format, one length byte", append([]byte{0xc2, 4}, body...), body, 2},
		// 192 to 223 counts in two bytes: ((n-192)<<8) + next + 192.
		{"new format, two length bytes", append([]byte{0xc2, 192, 0}, long...), long, 2},
		{"new format, five length bytes", append([]byte{0xc2, 255, 0, 0, 0, 4}, body...), body, 2},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, tag := pgpPacket(c.raw)
			if tag != c.tag {
				t.Errorf("tag = %d, want %d", tag, c.tag)
			}
			if !bytes.Equal(got, c.want) {
				t.Errorf("body = %v, want %v", got, c.want)
			}
		})
	}
}

// A length is a claim, and the reader must not act on one it cannot honour.
// Reading what a packet says it holds rather than what it brought is how a
// parser reads memory that is not its own.
func TestAPacketClaimingMoreThanItBroughtIsReadShort(t *testing.T) {
	cases := []struct {
		name string
		raw  []byte
	}{
		{"old format, one byte count", []byte{0x88, 200, 1, 2}},
		{"old format, two byte count", []byte{0x89, 0xff, 0xff, 1, 2}},
		{"old format, four byte count", []byte{0x8a, 0xff, 0xff, 0xff, 0xff, 1, 2}},
		{"new format, one byte count", []byte{0xc2, 100, 1, 2}},
		{"new format, five byte count", []byte{0xc2, 255, 0xff, 0xff, 0xff, 0xff, 1, 2}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, _ := pgpPacket(c.raw)
			if len(got) > len(c.raw) {
				t.Fatalf("read %d bytes out of %d", len(got), len(c.raw))
			}
		})
	}
}

func TestWhatIsNotAPacketIsNotRead(t *testing.T) {
	cases := []struct {
		name string
		raw  []byte
	}{
		{"nothing at all", nil},
		{"one byte", []byte{0x88}},
		// The top bit of a packet header is always set. Without it this is
		// not a packet stream, and reading on would be reading noise.
		{"top bit clear", []byte{0x08, 4, 1, 2, 3, 4}},
		// A partial length body, which a signature packet never has.
		{"new format, partial length", []byte{0xc2, 224, 1, 2, 3, 4}},
		// The counts are there but the stream stops inside them.
		{"old format, count cut short", []byte{0x89, 0}},
		{"new format, count cut short", []byte{0xc2, 255, 0, 0}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got, tag := pgpPacket(c.raw); got != nil || tag != 0 {
				t.Errorf("read %v with tag %d out of what is not a packet", got, tag)
			}
		})
	}
}

// An area whose count runs past the end of the body is the same claim in a
// different place, and gets the same answer: nothing, rather than a slice of
// whatever follows.
func TestASubpacketAreaCountedPastTheEndIsNotRead(t *testing.T) {
	// Four bytes of header, then a two byte count saying 200 in a body that
	// holds six more.
	body := []byte{4, 0, 0, 0, 0x00, 200, 1, 2, 3, 4}
	hashed, unhashed := pgpSubpacketAreas(body, 4, 2)
	if hashed != nil || unhashed != nil {
		t.Errorf("read %v and %v out of a body that does not hold them", hashed, unhashed)
	}
	// A width the format never uses is refused rather than guessed at.
	if h, u := pgpSubpacketAreas(body, 4, 3); h != nil || u != nil {
		t.Errorf("a three byte count was read: %v %v", h, u)
	}
}

// GitHub's own word for why a signature did not verify is turned into a
// sentence. The ones it does not have a sentence for are passed through: an
// unknown reason shown as it came is a reader being told what GitHub said,
// and a guess at it is the tool inventing a fact.
func TestAnUnknownSigningReasonIsPassedThroughUntouched(t *testing.T) {
	known := []string{
		"unknown_key", "expired_key", "not_signing_key", "unverified_email",
		"bad_email", "no_user", "malformed_signature", "invalid",
		"unknown_signature_type", "bad_cert", "ocsp_pending", "ocsp_error",
		"ocsp_revoked", "gpgverify_error", "gpgverify_unavailable",
	}
	for _, r := range known {
		got := signingReasonWords(r)
		if got == r {
			t.Errorf("%q came back as itself, so the reader is shown GitHub's word rather than a sentence", r)
		}
		if got == "" {
			t.Errorf("%q came back empty", r)
		}
	}
	for _, r := range []string{"", "something_new", "valid"} {
		if got := signingReasonWords(r); got != r {
			t.Errorf("signingReasonWords(%q) = %q, want it passed through rather than guessed at", r, got)
		}
	}
}
