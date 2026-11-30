package skymail

import (
	"testing"

	"github.com/skycoin/skywire/pkg/cipher"
)

// A bare public key is the mailbox mail@<pk>.skynet, as on the phone app.
func TestParseRcptAcceptsBarePublicKey(t *testing.T) {
	pk, _ := cipher.GenerateKeyPair()
	g, r, err := parseRcpt(pk.Hex())
	if err != nil {
		t.Fatalf("parseRcpt(%s): %v", pk.Hex(), err)
	}
	if g.pk != pk || r.PeerPK != pk {
		t.Fatalf("got key %s, want %s", g.pk.Hex(), pk.Hex())
	}
	if g.suffix != Suffixes[0] {
		t.Fatalf("got suffix %q, want %q", g.suffix, Suffixes[0])
	}
	if want := "mail@" + pk.DNSLabel() + Suffixes[0]; r.Original != want {
		t.Fatalf("got address %q, want %q", r.Original, want)
	}
	if _, _, err := parseRcpt("not-a-key"); err == nil {
		t.Fatal("a word that is not a key or an address was accepted")
	}
}
