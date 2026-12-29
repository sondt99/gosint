package collect

import (
	"encoding/hex"
	"strings"
	"testing"
)

// The armoured fuzz target next door feeds this parser through base64, so
// most of what it generates dies at the decode and never reaches the packet
// reader at all. This one hands the bytes straight to it.
//
// What is being asked. Every length in an OpenPGP packet is a number read
// out of the packet itself, which is to say a number chosen by whoever wrote
// it. The reader must never believe one: a packet that claims more bytes
// than it brought, a subpacket area counted past the end of the body, a
// length that goes negative when a four byte count is read into an int. The
// answer to any of those is a short read, never a slice past the end.
//
// So the invariant is not that the parse is right. It is that nothing the
// parser hands back can point outside what it was given.

func within(t *testing.T, what string, part, whole []byte) {
	t.Helper()
	if len(part) > len(whole) {
		t.Fatalf("%s is %d bytes out of %d: the reader believed a length it was told", what, len(part), len(whole))
	}
}

func FuzzPGPPacketBounds(f *testing.F) {
	keyID, _ := hex.DecodeString("B5690EEEBB952194")
	f.Add(pgpSig(&testing.T{}, subpacket(16, keyID), nil))
	f.Add([]byte{0x88, 0xff})                               // old format, a length byte and no body
	f.Add([]byte{0xc2, 0xff, 0xff, 0xff, 0xff, 0xff})       // new format, five byte length, claims four billion
	f.Add([]byte{0x88, 0x06, 0x04, 0x00, 0x00, 0x00, 0xff}) // a hashed area counted past the end
	f.Add([]byte{0x80})
	f.Add([]byte{})

	f.Fuzz(func(t *testing.T, raw []byte) {
		body, tag := pgpPacket(raw)
		within(t, "the packet body", body, raw)
		if tag < 0 || tag > 63 {
			t.Fatalf("tag %d is outside what a packet header can hold", tag)
		}

		// The two counted areas, read the way a signature packet is read:
		// version 4 and 5 count them in two bytes, version 6 in four.
		for _, width := range []int{2, 4} {
			hashed, unhashed := pgpSubpacketAreas(body, 4, width)
			within(t, "the hashed area", hashed, body)
			within(t, "the unhashed area", unhashed, body)
			if len(hashed)+len(unhashed) > len(body) {
				t.Fatalf("the two areas are %d bytes out of a %d byte body", len(hashed)+len(unhashed), len(body))
			}
			for _, area := range [][]byte{hashed, unhashed} {
				total := 0
				for _, sp := range pgpSubpackets(area) {
					within(t, "a subpacket", sp.body, area)
					if sp.kind < 0 {
						t.Fatalf("subpacket kind %d", sp.kind)
					}
					total += len(sp.body)
					if total > len(area) {
						t.Fatalf("the subpackets are %d bytes out of a %d byte area", total, len(area))
					}
				}
			}
		}
	})
}

// The whole chain, from the armour down, answering the question the report
// actually asks: whose key signed this. An issuer is written into a record a
// reader is told came from GitHub, so a wrong one is worse than none. It is
// either empty or a hex string of one of the three lengths a key id or a
// fingerprint has, upper case, and nothing else.
func FuzzPGPIssuerIsAKeyOrNothing(f *testing.F) {
	keyID, _ := hex.DecodeString("B5690EEEBB952194")
	f.Add(armor("PGP SIGNATURE", pgpSig(&testing.T{}, subpacket(16, keyID), nil)))
	f.Add("-----BEGIN PGP SIGNATURE-----\n\nAAAAAAAA\n-----END PGP SIGNATURE-----")
	f.Add("")

	f.Fuzz(func(t *testing.T, armored string) {
		got := pgpIssuer(armored)
		if got == "" {
			return
		}
		switch len(got) {
		case 16, 40, 64: // key id, v4 fingerprint, v5 and v6 fingerprint
		default:
			t.Fatalf("issuer %q is %d characters: not a key id and not a fingerprint", got, len(got))
		}
		if got != strings.ToUpper(got) {
			t.Fatalf("issuer %q is not upper case, so two spellings of one key would not match", got)
		}
		if _, err := hex.DecodeString(got); err != nil {
			t.Fatalf("issuer %q is not hex: %v", got, err)
		}
	})
}
