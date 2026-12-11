//go:build !js

package genvisor

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/pqidentity"
	"github.com/skycoin/skywire/pkg/proxyroute"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

// TestMustMarshalJSONNative_MatchesStdlib compares the hand-rolled
// streaming serializer (MustMarshalJSONNative — generated from
// marshal_js.go with the build tag stripped and symbol prefix
// added) against json.MarshalIndent over Generate output. The
// hand-rolled marshaler is what TinyGo WASM ships as
// genvisor.MustMarshalJSON; this comparison catches drift between
// the two implementations.
func TestMustMarshalJSONNative_MatchesStdlib(t *testing.T) {
	cases := []struct {
		name   string
		opts   Options
		mutate func(*visorconfig.V1)
	}{
		{"defaults", Options{}, nil},
		{"hypervisor", Options{Hypervisor: true}, nil},
		{"gc-trace-samples", Options{}, func(v *visorconfig.V1) { v.GCTraceSamples = 720 }},
		{"reward+public", Options{
			RewardAddress: "2jnZqqJsCMB1v4VUKk6f1PDN9EuLZQxqoqp",
			Public:        true,
		}, nil},
		{"pinned-sk", func() Options {
			_, sk := cipher.GenerateKeyPair()
			return Options{SecretKey: sk}
		}(), nil},
		{"resolver-rules-tls", Options{}, func(v *visorconfig.V1) {
			rules := []proxyroute.Rule{{Suffix: "example.com", Upstream: "127.0.0.1:1081"}, {Suffix: "lan.example", Upstream: proxyroute.Direct}}
			if v.DmsgWeb == nil {
				v.DmsgWeb = &visorconfig.DmsgWebConfig{}
			}
			if v.SkynetWeb == nil {
				v.SkynetWeb = &visorconfig.SkynetWebConfig{}
			}
			v.DmsgWeb.UpstreamRules, v.DmsgWeb.TLSMITM, v.DmsgWeb.TLSPort, v.DmsgWeb.TLSUpstreamPort = rules, true, 443, 8080
			v.SkynetWeb.UpstreamRules, v.SkynetWeb.TLSMITM, v.SkynetWeb.TLSUpstreamPort = rules, true, 8080
			v.Resolvers = []visorconfig.ResolverConfig{{Name: "lan", Enable: true, ProxyPort: 4447, UpstreamRules: rules, TLSUpstreamPort: 8080}}
		}},
		{"host-bridge", Options{}, func(v *visorconfig.V1) {
			v.HostBridge = &visorconfig.HostBridgeConfig{Secret: "ab12", URL: "ws://127.0.0.1:3438/t", Forwards: []visorconfig.HostBridgeForwardConfig{{Host: "127.0.0.1:1080", Local: "127.0.0.1:1080"}, {Host: "0.0.0.0:7000", Local: "127.0.0.1:7000"}}}
		}},
		{"host-bridge-no-forwards", Options{}, func(v *visorconfig.V1) {
			v.HostBridge = &visorconfig.HostBridgeConfig{URL: "ws://127.0.0.1:3438/t", Forwards: []visorconfig.HostBridgeForwardConfig{}}
		}},
		{"pq-seeds", Options{}, func(v *visorconfig.V1) {
			seeds, err := pqidentity.SeedsGenerate()
			if err != nil {
				panic(err)
			}
			v.PQSeeds = seeds
		}},
		{"pq-seeds-older-recovery", Options{}, func(v *visorconfig.V1) {
			seeds, err := pqidentity.SeedsGenerate()
			if err != nil {
				panic(err)
			}
			if err := seeds.RecoveryRotate(); err != nil {
				panic(err)
			}
			seeds.RecoverySeedOlderAdd(pqidentity.RecoverySeed{Algorithm: 2, Seed: "ab", Digest: seeds.RecoveryDigest})
			v.PQSeeds = seeds
		}},
		{"pq-seeds-develop-build", Options{}, func(v *visorconfig.V1) {
			v.PQSeeds = &pqidentity.Seeds{MLKEM: "aa", MLDSA: "bb"}
		}},
		{"autoconnect-limits", Options{}, func(v *visorconfig.V1) {
			k := 3
			v.Transport.Autoconnect = visorconfig.Autoconnect{SiteLinks: &k, SiteTypes: []string{"sudph", "webrtc"}, MaxPerType: map[string]int{"webrtc": 10, "sudph": 64}, MaxTotal: 200}
		}},
		{"autoconnect-site-links-off", Options{}, func(v *visorconfig.V1) {
			k := 0
			v.Transport.Autoconnect.SiteLinks = &k
		}},
		{"tcp-notsent-lowat", Options{}, func(v *visorconfig.V1) {
			n := 0
			v.Transport.TCPNotSentLowat = &n
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			v, err := Generate(c.opts)
			if err == nil && c.mutate != nil {
				c.mutate(v)
			}
			if err != nil {
				t.Fatalf("Generate: %v", err)
			}

			want, err := json.MarshalIndent(v, "", "  ")
			if err != nil {
				t.Fatalf("stdlib MarshalIndent: %v", err)
			}
			got := MustMarshalJSONNative(v)

			// Parse both as generic JSON and compare structurally.
			// Byte-for-byte equality is too strict — our hand-rolled
			// emitter may order map keys differently for the
			// STCP.pk_table map, and omitempty edge cases on the
			// stdlib side aren't perfectly reproducible without
			// reflect. Structural equality on the parsed shape is
			// what actually matters: the visor's loader uses
			// json.Unmarshal which is permissive on formatting.
			var wantTree, gotTree any
			if err := json.Unmarshal(want, &wantTree); err != nil {
				t.Fatalf("stdlib output not valid JSON: %v\n%s", err, want)
			}
			if err := json.Unmarshal(got, &gotTree); err != nil {
				t.Fatalf("hand-rolled output not valid JSON: %v\n%s", err, got)
			}

			// Compare via canonical (sorted-keys) JSON form. The
			// re-marshal of an already-parsed map[string]interface{}
			// can't fail under any realistic conditions, so the
			// error returns are intentionally swallowed.
			wantCanon, err := json.Marshal(wantTree)
			if err != nil {
				t.Fatalf("canonical re-marshal of stdlib output: %v", err)
			}
			gotCanon, err := json.Marshal(gotTree)
			if err != nil {
				t.Fatalf("canonical re-marshal of hand-rolled output: %v", err)
			}
			if string(wantCanon) != string(gotCanon) {
				t.Errorf("JSON structural mismatch\nstdlib: %s\nhand:   %s", wantCanon, gotCanon)
			}
		})
	}
}

// TestMustMarshalJSONNative_ResolverBlocks compares the hand-rolled serializer
// against encoding/json for a config whose resolver blocks are FULLY populated
// — the `resolvers` list plus every optional field of dmsg_web / skynet_web.
//
// The table-driven test above can't reach these: it feeds Generate() output,
// which leaves proxy_addr, secret_key, alias and self_loopback* unset, so a
// marshaler that dropped them matched the stdlib anyway. It did drop them, for
// exactly that reason. This case pins the fields themselves.
func TestMustMarshalJSONNative_ResolverBlocks(t *testing.T) {
	v, err := Generate(Options{})
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	_, sk := cipher.GenerateKeyPair()
	yes, no := true, false
	v.DmsgWeb = &visorconfig.DmsgWebConfig{
		Enable: true, SecretKey: &sk, ProxyPort: 4445, ProxyAddr: "0.0.0.0",
		WebPort: 8080, DomainSuffix: ".dmsg", UpstreamSOCKS: "127.0.0.1:4446",
		TLSMITM: true, TLSPort: 443, TLSCAPath: "/ca.pem", TLSCAKeyPath: "/ca.key",
		SelfLoopback: &no, Alias: "gw", SelfLoopbackAuthenticated: &yes,
		ForwardProxy: true, ForwardPort: 84,
	}
	v.SkynetWeb = &visorconfig.SkynetWebConfig{
		Enable: true, ProxyPort: 4446, ProxyAddr: "192.168.1.2", WebPort: 8081,
		DomainSuffix: ".skynet", UpstreamSOCKS: "127.0.0.1:1080",
		RouteTimeout: visorconfig.Duration(time.Hour),
		TLSMITM:      true, TLSPort: 443, TLSCAPath: "/ca.pem", TLSCAKeyPath: "/ca.key",
		SelfLoopback: &no, Alias: "gw", SelfLoopbackAuthenticated: &yes,
	}
	v.Wisp = &visorconfig.WispConfig{
		UpstreamSOCKS: "127.0.0.1:1080", Buffer: 128,
	}
	v.Skymail = &visorconfig.SkymailConfig{Enable: true, Dir: "/opt/skywire/mail", MaxMessageSize: 2 << 20, MaxTotalSize: -1, MaxAge: visorconfig.Duration(72 * time.Hour)}
	v.Resolvers = []visorconfig.ResolverConfig{
		{
			Name: "lan", Kind: visorconfig.ResolverKindDmsg, Enable: true, SecretKey: &sk,
			ProxyPort: 4447, ProxyAddr: "0.0.0.0", DomainSuffix: ".dmsg",
			UpstreamSOCKS: "127.0.0.1:1080", Chain: &no, Alias: "lan",
			SelfLoopback: &no, SelfLoopbackAuthenticated: &no,
			TLSMITM: true, TLSPort: 8443, TLSCAPath: "/ca.pem", TLSCAKeyPath: "/ca.key",
		},
		{
			Name: "alt", Kind: visorconfig.ResolverKindSkynet, Enable: false,
			ProxyPort: 4448, RouteTimeout: visorconfig.Duration(time.Minute),
		},
	}

	want, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		t.Fatalf("stdlib MarshalIndent: %v", err)
	}
	got := MustMarshalJSONNative(v)
	var wantTree, gotTree any
	if err := json.Unmarshal(want, &wantTree); err != nil {
		t.Fatalf("stdlib output not valid JSON: %v\n%s", err, want)
	}
	if err := json.Unmarshal(got, &gotTree); err != nil {
		t.Fatalf("hand-rolled output not valid JSON: %v\n%s", err, got)
	}
	wantCanon, _ := json.Marshal(wantTree) //nolint:errcheck
	gotCanon, _ := json.Marshal(gotTree)   //nolint:errcheck
	if string(wantCanon) != string(gotCanon) {
		t.Errorf("JSON structural mismatch\nstdlib: %s\nhand:   %s", wantCanon, gotCanon)
	}
}
