package contacts

import (
	"bytes"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
)

func TestLabel(t *testing.T) {
	for in, want := range map[string]string{
		"myhomeserver":                  "myhomeserver",
		"My Home Server":                "my-home-server",
		"  Alice's  PC!! ":              "alice-s-pc",
		"a--b__c":                       "a-b-c",
		"Zoë":                           "zo",
		"!!!":                           "",
		strings.Repeat("a", 62) + " bc": strings.Repeat("a", 62),
		strings.Repeat("a", 70):         strings.Repeat("a", 63),
	} {
		require.Equal(t, want, Label(in), in)
	}
}

func TestParseService(t *testing.T) {
	s, err := ParseService("Jellyfin = 8096")
	require.NoError(t, err)
	require.Equal(t, Service{Name: "jellyfin", Port: 8096}, s)
	for _, bad := range []string{"jellyfin", "=8096", "x=0", "x=70000", "x=port"} {
		_, err := ParseService(bad)
		require.Error(t, err, bad)
	}
}

func TestServicesRoundTripThroughVCard(t *testing.T) {
	pk, _ := cipher.GenerateKeyPair()
	s, err := OpenStore(t.TempDir())
	require.NoError(t, err)
	_, err = s.Put(Contact{Name: "myhomeserver", Keys: []cipher.PubKey{pk}, Services: []Service{{Name: "Jellyfin", Port: 8096}}})
	require.NoError(t, err)

	var buf bytes.Buffer
	require.NoError(t, s.Export(&buf))
	require.Contains(t, buf.String(), "X-SKYWIRE-SERVICE:jellyfin=8096")

	other, err := OpenStore(t.TempDir())
	require.NoError(t, err)
	_, err = other.Import(&buf)
	require.NoError(t, err)
	list, err := other.List()
	require.NoError(t, err)
	require.Len(t, list, 1)
	require.Equal(t, []Service{{Name: "jellyfin", Port: 8096}}, list[0].Services)
}

func TestResolverNames(t *testing.T) {
	a, _ := cipher.GenerateKeyPair()
	b, _ := cipher.GenerateKeyPair()
	c, _ := cipher.GenerateKeyPair()
	list := []Contact{
		{Name: "My Home Server", Keys: []cipher.PubKey{a}, Services: []Service{{Name: "jellyfin", Port: 8096}}},
		{Name: "Two Keys", Keys: []cipher.PubKey{a, b}},
		{Name: "Home", Keys: []cipher.PubKey{b}},
		{Name: "dup", Keys: []cipher.PubKey{b}},
		{Name: "DUP", Keys: []cipher.PubKey{c}},
		{Name: "mail only", Mail: []string{"x@example.com"}},
		{Name: "???", Keys: []cipher.PubKey{c}},
	}
	names, problems := ResolverNames(list)
	require.Equal(t, map[string]NamedVisor{
		"my-home-server": {Name: "My Home Server", PK: a, Services: map[string]uint16{"jellyfin": 8096}},
	}, names)
	require.Len(t, problems, 4)
}

func TestReservedLabel(t *testing.T) {
	for _, l := range []string{"skywire", "home", "status", "tpd", "rsn", "rsn3", "dmsg12", "rewards"} {
		require.True(t, ReservedLabel(l), l)
	}
	for _, l := range []string{"myhomeserver", "dmsgx", "homes", "art"} {
		require.False(t, ReservedLabel(l), l)
	}
}
