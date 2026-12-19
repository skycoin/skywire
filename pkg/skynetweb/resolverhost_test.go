package skynetweb

import (
	"testing"

	"github.com/google/uuid"

	"github.com/skycoin/skywire/pkg/cipher"
)

func mustPK(t *testing.T, hex string) cipher.PubKey {
	t.Helper()
	var pk cipher.PubKey
	if err := pk.Set(hex); err != nil {
		t.Fatalf("bad test PK %q: %v", hex, err)
	}
	return pk
}

func pkLabel(pk cipher.PubKey) RouteLabel { return RouteLabel{PK: pk} }
func tpLabel(id uuid.UUID) RouteLabel     { return RouteLabel{ByTpID: true, TpID: id} }

func TestParseResolverHost(t *testing.T) {
	dest := "0323272a60895f56aad82cb767fb5c413807adcf7c9fb0578b1b1c5807c7f29d4c"
	hop1 := "027087fe40d97f7f0be4a0dc768462ddbb371d4b9e7679d4f11f117d757b9856ed"
	hop2 := "02f9aa588dffa20b205e1c10bd0236130f080af157044d0eaa35753d2f2fcd6c36"
	tp1 := "8d91173a-6101-0989-ba81-684a359c0cd9"

	dp := mustPK(t, dest)
	h1 := mustPK(t, hop1)
	h2 := mustPK(t, hop2)
	t1 := uuid.MustParse(tp1)

	aliases := map[string]cipher.PubKey{"skywire": dp}

	cases := []struct {
		name      string
		host      string
		suffix    string
		aliases   map[string]cipher.PubKey
		wantVhost string
		wantRoute []RouteLabel
		wantDest  cipher.PubKey
		wantPort  uint16
		wantErr   bool
	}{
		{"bare dest", dest + ".dmsg", ".dmsg", nil, "", nil, dp, 80, false},
		{"vhost + dest", "example.com." + dest + ".dmsg", ".dmsg", nil, "example.com", nil, dp, 80, false},
		{"pinned server (PK)", "example.com." + hop1 + "." + dest + ".dmsg", ".dmsg", nil, "example.com", []RouteLabel{pkLabel(h1)}, dp, 80, false},
		{"two-hop skynet PKs (source order)", "site." + hop1 + "." + hop2 + "." + dest + ".skynet", ".skynet", nil, "site", []RouteLabel{pkLabel(h1), pkLabel(h2)}, dp, 80, false},
		{"tpid hop", "site." + tp1 + "." + dest + ".skynet", ".skynet", nil, "site", []RouteLabel{tpLabel(t1)}, dp, 80, false},
		{"mixed tpid + pk hop", tp1 + "." + hop2 + "." + dest + ".skynet", ".skynet", nil, "", []RouteLabel{tpLabel(t1), pkLabel(h2)}, dp, 80, false},
		{"explicit port", dest + ".dmsg:8080", ".dmsg", nil, "", nil, dp, 8080, false},
		{"alias dest", "skywire.skynet", ".skynet", aliases, "", nil, dp, 80, false},
		{"alias dest + port", "skywire.dmsg:8080", ".dmsg", aliases, "", nil, dp, 8080, false},
		{"alias with hop", hop1 + ".skywire.skynet", ".skynet", aliases, "", []RouteLabel{pkLabel(h1)}, dp, 80, false},
		{"wrong suffix", dest + ".onion", ".dmsg", nil, "", nil, cipher.PubKey{}, 0, true},
		{"bad dest", "notapk.dmsg", ".dmsg", nil, "", nil, cipher.PubKey{}, 0, true},
		{"unknown alias (no map)", "skywire.dmsg", ".dmsg", nil, "", nil, cipher.PubKey{}, 0, true},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			vhost, route, gotDest, port, err := ParseResolverHost(c.host, c.suffix, c.aliases)
			if c.wantErr {
				if err == nil {
					t.Fatalf("expected error, got none")
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if vhost != c.wantVhost {
				t.Errorf("vhost = %q, want %q", vhost, c.wantVhost)
			}
			if port != c.wantPort {
				t.Errorf("port = %d, want %d", port, c.wantPort)
			}
			if gotDest != c.wantDest {
				t.Errorf("dest = %s, want %s", gotDest, c.wantDest)
			}
			if len(route) != len(c.wantRoute) {
				t.Fatalf("route len = %d, want %d (%v)", len(route), len(c.wantRoute), route)
			}
			for i := range route {
				if route[i] != c.wantRoute[i] {
					t.Errorf("route[%d] = %+v, want %+v", i, route[i], c.wantRoute[i])
				}
			}
		})
	}
}

func TestResolverNamesParse(t *testing.T) {
	home := mustPK(t, "0323272a60895f56aad82cb767fb5c413807adcf7c9fb0578b1b1c5807c7f29d4c")
	self := mustPK(t, "027087fe40d97f7f0be4a0dc768462ddbb371d4b9e7679d4f11f117d757b9856ed")
	n := ResolverNames{
		Aliases: map[string]cipher.PubKey{"skywire": self},
		Lookup: func(label string) (cipher.PubKey, map[string]uint16, bool) {
			switch label {
			case "myhomeserver":
				return home, map[string]uint16{"jellyfin": 8096}, true
			case "skywire":
				return home, nil, true
			}
			return cipher.PubKey{}, nil, false
		},
	}
	for _, tc := range []struct {
		host        string
		dest        cipher.PubKey
		vhost       string
		port, wport uint16
	}{
		{"myhomeserver.dmsg:8096", home, "", 8096, 8096},
		{"myhomeserver.skynet", home, "", 80, 80},
		{"jellyfin.myhomeserver.skynet", home, "", 80, 8096},
		{"Jellyfin.MyHomeServer.dmsg", home, "", 80, 8096},
		{"jellyfin.myhomeserver.dmsg:9000", home, "", 9000, 9000},
		{"blog.myhomeserver.dmsg", home, "blog", 80, 80},
		{"skywire.dmsg", self, "", 80, 80}, // an alias beats a contact
		{self.Hex() + ".dmsg", self, "", 80, 80},
	} {
		h, err := n.Parse(tc.host, ".dmsg")
		if tc.host[len(tc.host)-7:] == ".skynet" {
			h, err = n.Parse(tc.host, ".skynet")
		}
		if err != nil {
			t.Fatalf("%s: %v", tc.host, err)
		}
		if h.Dest != tc.dest || h.Vhost != tc.vhost || h.Port != tc.port || h.WebPort(h.Port) != tc.wport {
			t.Fatalf("%s: got dest %s vhost %q port %d web port %d", tc.host, h.Dest, h.Vhost, h.Port, h.WebPort(h.Port))
		}
	}
	if _, err := n.Parse("nobody.dmsg", ".dmsg"); err == nil {
		t.Fatal("an unknown name must not resolve")
	}
}
