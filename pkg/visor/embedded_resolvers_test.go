package visor

import (
	"context"
	"net"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/app/appserver"
	"github.com/skycoin/skywire/pkg/app/launcher"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/direct"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

// resolverTestVisor builds the minimum Visor that initEmbeddedResolvers reads.
// No network is touched because the dmsg client is never served.
func resolverTestVisor(t *testing.T, resolvers []visorconfig.ResolverConfig) *Visor {
	t.Helper()
	_, sk := cipher.GenerateKeyPair()
	common, err := visorconfig.NewCommon(nil, filepath.Join(t.TempDir(), "skywire-config.json"), &sk)
	require.NoError(t, err)
	conf := &visorconfig.V1{
		Common:    common,
		DmsgWeb:   &visorconfig.DmsgWebConfig{Enable: true},
		SkynetWeb: &visorconfig.SkynetWebConfig{Enable: true},
		Resolvers: resolvers,
	}
	log := conf.MasterLogger().PackageLogger("test")
	dc := dmsg.NewClient(conf.PK, sk, direct.NewClient(nil, log), &dmsg.Config{MinSessions: 0})
	return &Visor{conf: conf, dmsgC: dc, services: NewServiceRegistry(), initLock: new(sync.RWMutex)}
}

// TestInitEmbeddedResolvers_StartsN checks that N entries become N runtimes, each with its
// own listener and launcher app row.
func TestInitEmbeddedResolvers_StartsN(t *testing.T) {
	v := resolverTestVisor(t, []visorconfig.ResolverConfig{
		{Name: "one", Enable: true, ProxyPort: 24447, ProxyAddr: "0.0.0.0"},
		{Name: "two", Enable: true, ProxyPort: 24448, DomainSuffix: ".alt"},
		{Name: "off", ProxyPort: 24449},
	})
	log := v.conf.MasterLogger().PackageLogger("test")
	require.NoError(t, initEmbeddedResolvers(context.Background(), v, log))

	require.Len(t, v.embeddedResolvers, 3, "every entry, enabled or not, is constructed")
	for _, name := range []string{"resolver-one", "resolver-two", "resolver-off"} {
		_, ok := launcher.GetApp(name)
		require.Truef(t, ok, "launcher app %q not registered", name)
	}

	// A shared config pointer would give every resolver the last entry's port.
	require.Equal(t, "0.0.0.0:24447", v.embeddedResolvers[0].dmsg.ListenAddr())
	require.Equal(t, "127.0.0.1:24448", v.embeddedResolvers[1].dmsg.ListenAddr())
	require.Equal(t, ".alt", v.embeddedResolvers[1].dmsg.Suffix())
	require.Equal(t, ".dmsg", v.embeddedResolvers[0].dmsg.Suffix())

	// initLauncher turns the constructed set into app rows whose AutoStart
	// mirrors each entry's enable flag.
	apps := resolverAppRows(v)
	require.Equal(t, map[string]bool{
		"resolver-one": true, "resolver-two": true, "resolver-off": false,
	}, apps)
}

// resolverAppRows mirrors the loop initLauncher runs over v.embeddedResolvers,
// so the autostart wiring is testable without standing up a full launcher.
func resolverAppRows(v *Visor) map[string]bool {
	out := map[string]bool{}
	var apps []appserver.AppConfig
	for _, er := range v.embeddedResolvers {
		if appsContains(apps, er.appName) {
			continue
		}
		apps = append(apps, appserver.AppConfig{Name: er.appName, AutoStart: er.enable})
	}
	for _, a := range apps {
		out[a.Name] = a.AutoStart
	}
	return out
}

// TestInitEmbeddedResolvers_PortConflictConstructsNothing checks that two enabled
// resolvers on one port yield no resolvers at all.
func TestInitEmbeddedResolvers_PortConflictConstructsNothing(t *testing.T) {
	v := resolverTestVisor(t, []visorconfig.ResolverConfig{
		{Name: "a", Enable: true, ProxyPort: 24447},
		{Name: "b", Enable: true, ProxyPort: 24447},
	})
	log := v.conf.MasterLogger().PackageLogger("test")
	require.NoError(t, initEmbeddedResolvers(context.Background(), v, log))
	require.Empty(t, v.embeddedResolvers)
}

// TestInitEmbeddedResolvers_ConflictWithPrimary checks a conflict with dmsg_web's default
// port, which a config never spells out.
func TestInitEmbeddedResolvers_ConflictWithPrimary(t *testing.T) {
	v := resolverTestVisor(t, []visorconfig.ResolverConfig{
		{Name: "a", Enable: true, ProxyPort: visorconfig.DefaultDmsgWebProxyPort},
	})
	log := v.conf.MasterLogger().PackageLogger("test")
	require.NoError(t, initEmbeddedResolvers(context.Background(), v, log))
	require.Empty(t, v.embeddedResolvers)
}

// TestInitEmbeddedResolvers_Chaining checks that chaining is the default and that a
// resolver with chain:false stays unchained.
func TestInitEmbeddedResolvers_Chaining(t *testing.T) {
	v := resolverTestVisor(t, []visorconfig.ResolverConfig{
		{Name: "chained", Enable: true, ProxyPort: 24447},
		{Name: "lan", Enable: true, ProxyPort: 24448, ProxyAddr: "0.0.0.0", Chain: new(bool)},
		{Name: "explicit", Enable: true, ProxyPort: 24449, UpstreamSOCKS: "127.0.0.1:9999"},
	})
	log := v.conf.MasterLogger().PackageLogger("test")
	require.NoError(t, initEmbeddedResolvers(context.Background(), v, log))
	require.Len(t, v.embeddedResolvers, 3)
	require.Equal(t, "127.0.0.1:4446", v.embeddedResolvers[0].dmsg.Upstream())
	require.Equal(t, "", v.embeddedResolvers[1].dmsg.Upstream())
	require.Equal(t, "127.0.0.1:9999", v.embeddedResolvers[2].dmsg.Upstream())
}

// TestInitEmbeddedResolvers_SkynetNeedsRouter: a skynet entry on a visor with
// no router is skipped with a warning rather than nil-panicking in the dialer.
func TestInitEmbeddedResolvers_SkynetNeedsRouter(t *testing.T) {
	v := resolverTestVisor(t, []visorconfig.ResolverConfig{
		{Name: "sky", Kind: visorconfig.ResolverKindSkynet, Enable: true, ProxyPort: 24450},
	})
	log := v.conf.MasterLogger().PackageLogger("test")
	require.NoError(t, initEmbeddedResolvers(context.Background(), v, log))
	require.Empty(t, v.embeddedResolvers)
}

// TestInitEmbeddedResolvers_Absent: the backward-compatible case. No
// `resolvers` key means no work and no resolvers — exactly today's behavior.
func TestInitEmbeddedResolvers_Absent(t *testing.T) {
	v := resolverTestVisor(t, nil)
	log := v.conf.MasterLogger().PackageLogger("test")
	require.NoError(t, initEmbeddedResolvers(context.Background(), v, log))
	require.Nil(t, v.embeddedResolvers)
}

// TestInitEmbeddedResolvers_Bind checks that N resolvers accept on N ports. It is skipped
// under -short because serve() waits for a dmsg client that never becomes ready.
func TestInitEmbeddedResolvers_Bind(t *testing.T) {
	if testing.Short() {
		t.Skip("bounded dmsg-readiness wait makes this slow")
	}
	v := resolverTestVisor(t, []visorconfig.ResolverConfig{
		{Name: "b1", Enable: true, ProxyPort: 24457},
		{Name: "b2", Enable: true, ProxyPort: 24458},
	})
	log := v.conf.MasterLogger().PackageLogger("test")
	require.NoError(t, initEmbeddedResolvers(context.Background(), v, log))
	require.Len(t, v.embeddedResolvers, 2)
	for _, er := range v.embeddedResolvers {
		require.NoError(t, er.dmsg.Start())
		defer er.dmsg.Stop() //nolint:errcheck
	}
	for _, addr := range []string{"127.0.0.1:24457", "127.0.0.1:24458"} {
		require.Eventually(t, func() bool {
			c, err := net.DialTimeout("tcp", addr, time.Second)
			if err != nil {
				return false
			}
			_ = c.Close() //nolint:errcheck
			return true
		}, 40*time.Second, 200*time.Millisecond, "resolver never bound %s", addr)
	}
}
