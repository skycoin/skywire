// Package address pkg/skychat/address/address_test.go c3-app-chat
//
// Round trip and rejection tests. Every malformed input must fail with a message, or it
// would cost a dial to disprove.
package address

import (
	"errors"
	"strings"
	"testing"

	"github.com/skycoin/skywire/pkg/cipher"
)

// testPK is a valid compressed secp256k1 key in the shape every skychat
// surface uses (02-prefixed, 66 hex chars).
const testPK = "0248c948affc71f4dd6b0b6b47e5d5f1e0e13bc39d3f5d5f4e1f3d3a6e6c0b2b7f"

const testGID = "9c1e4b7a-2d3f-4c5e-8a9b-0d1e2f3a4b5c"

func mustPK(t *testing.T, hex string) cipher.PubKey {
	t.Helper()
	var pk cipher.PubKey
	if err := pk.Set(hex); err != nil {
		t.Fatalf("test key %q is not a valid public key: %v", hex, err)
	}
	return pk
}

func TestParseDM(t *testing.T) {
	pk := mustPK(t, testPK)
	// The scheme is optional, and trailing slashes and spaces come from copy, paste and QR.
	for _, in := range []string{
		Scheme + testPK,
		testPK,
		"  " + Scheme + testPK + "  ",
		Scheme + testPK + "/",
		"SKYCHAT://" + testPK,
		Scheme + strings.ToUpper(testPK),
	} {
		got, err := Parse(in)
		if err != nil {
			t.Fatalf("Parse(%q): unexpected error: %v", in, err)
		}
		if got.PK != pk {
			t.Errorf("Parse(%q): pk = %s, want %s", in, got.PK.Hex(), pk.Hex())
		}
		if got.GroupID != "" {
			t.Errorf("Parse(%q): group id = %q, want empty", in, got.GroupID)
		}
		if got.Kind() != KindDM {
			t.Errorf("Parse(%q): kind = %q, want %q", in, got.Kind(), KindDM)
		}
		if got.TargetsGroup() {
			t.Errorf("Parse(%q): TargetsGroup() = true, want false", in)
		}
	}
}

func TestParseGroup(t *testing.T) {
	pk := mustPK(t, testPK)
	for _, in := range []string{
		Scheme + testPK + "/" + testGID,
		testPK + "/" + testGID,
		Scheme + testPK + "/" + testGID + "/",
	} {
		got, err := Parse(in)
		if err != nil {
			t.Fatalf("Parse(%q): unexpected error: %v", in, err)
		}
		if got.PK != pk {
			t.Errorf("Parse(%q): pk = %s, want %s", in, got.PK.Hex(), pk.Hex())
		}
		if got.GroupID != testGID {
			t.Errorf("Parse(%q): group id = %q, want %q", in, got.GroupID, testGID)
		}
		if got.Kind() != KindGroup {
			t.Errorf("Parse(%q): kind = %q, want %q", in, got.Kind(), KindGroup)
		}
		if !got.TargetsGroup() {
			t.Errorf("Parse(%q): TargetsGroup() = false, want true", in)
		}
	}
}

func TestStringRoundTrip(t *testing.T) {
	pk := mustPK(t, testPK)
	for _, a := range []Address{DM(pk), Group(pk, testGID)} {
		back, err := Parse(a.String())
		if err != nil {
			t.Fatalf("Parse(%q): %v", a.String(), err)
		}
		if back != a {
			t.Errorf("round trip of %q: got %+v, want %+v", a.String(), back, a)
		}
	}
}

// A canonical address is lowercase, because the UI keys its contact list
// on the string: two spellings of one identity must not read as two.
func TestStringIsLowercase(t *testing.T) {
	pk := mustPK(t, strings.ToUpper(testPK))
	got := DM(pk).String()
	if got != Scheme+strings.ToLower(testPK) {
		t.Errorf("String() = %q, want lowercase %q", got, Scheme+strings.ToLower(testPK))
	}
}

// An invite link must be told apart from a malformed address, since one box takes both.
func TestParseRejectsInviteWithSentinel(t *testing.T) {
	for _, in := range []string{
		"skychat:invite:eyJpZCI6IngifQ",
		"  SKYCHAT:INVITE:eyJpZCI6IngifQ  ",
	} {
		_, err := Parse(in)
		if !errors.Is(err, ErrIsInvite) {
			t.Errorf("Parse(%q): err = %v, want ErrIsInvite", in, err)
		}
		if !LooksLikeInvite(in) {
			t.Errorf("LooksLikeInvite(%q) = false, want true", in)
		}
	}
	if LooksLikeInvite(Scheme + testPK) {
		t.Error("LooksLikeInvite reported true for a plain address")
	}
}

func TestParseRejects(t *testing.T) {
	tests := []struct {
		name string
		in   string
	}{
		{"empty", ""},
		{"whitespace only", "   "},
		{"scheme only", Scheme},
		{"short key", Scheme + testPK[:64]},
		{"long key", Scheme + testPK + "ab"},
		{"non-hex key", Scheme + strings.Repeat("z", 66)},
		{"group id not a uuid", Scheme + testPK + "/not-a-uuid"},
		{"extra path segment", Scheme + testPK + "/" + testGID + "/extra"},
		{"empty key with group", Scheme + "/" + testGID},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got, err := Parse(tt.in); err == nil {
				t.Errorf("Parse(%q) = %+v, want error", tt.in, got)
			}
		})
	}
}

// ErrEmpty is separate so a caller can stay quiet while the user is still typing.
func TestParseEmptySentinel(t *testing.T) {
	for _, in := range []string{"", "   ", Scheme, Scheme + "/"} {
		if _, err := Parse(in); !errors.Is(err, ErrEmpty) {
			t.Errorf("Parse(%q): err = %v, want ErrEmpty", in, err)
		}
	}
}
