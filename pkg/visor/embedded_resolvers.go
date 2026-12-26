// Package visor pkg/visor/embedded_resolvers.go c3-vis-core
// Additional resolving proxies from the `resolvers` config list. Ports are validated first,
// because a second listener on a used port only logs an error while its app says running.
package visor

import (
	"context"
	"fmt"

	"github.com/skycoin/skywire/pkg/app/appcommon"
	"github.com/skycoin/skywire/pkg/app/launcher"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/skyenv"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

// embeddedResolver pairs one `resolvers` entry with the runtime it drives.
// Exactly one of dmsg / skynet is non-nil, selected by the entry's kind.
type embeddedResolver struct {
	// name is the entry's resolver name; appName is the launcher row
	// ("resolver-<name>").
	name    string
	appName string
	// enable mirrors the config at construction, so initLauncher can decide
	// autostart without re-deriving it from the (possibly reordered) list.
	enable bool
	dmsg   *EmbeddedDmsgWeb
	skynet *EmbeddedSkynetWeb
}

// initEmbeddedResolvers builds every extra resolver, even disabled ones, as launcher app
// "resolver-<name>". It must run after the router module so a skynet entry has v.router.
func initEmbeddedResolvers(ctx context.Context, v *Visor, log *logging.Logger) error {
	if v.conf == nil || len(v.conf.Resolvers) == 0 {
		return nil
	}

	// One check covers extras and primaries. On a conflict none are built, because picking a
	// winner would not tell the operator which entry was dropped.
	if err := v.conf.ValidateResolvers(); err != nil {
		log.WithError(err).Error("resolvers config rejected; no additional resolving proxies will run")
		return nil
	}

	aliases, dmsgSet := resolverAliasesAndDmsgServers(v)
	out := make([]*embeddedResolver, 0, len(v.conf.Resolvers))
	for i := range v.conf.Resolvers {
		rc := &v.conf.Resolvers[i]
		rlog := v.MasterLogger().PackageLogger("resolver_" + rc.Name)
		er := &embeddedResolver{name: rc.Name, appName: rc.AppName(), enable: rc.Enable}

		if rc.Skynet() {
			if v.router == nil {
				log.WithField("resolver", rc.Name).Warn("skynet resolver configured but router not available; skipping")
				continue
			}
			cfg := rc.ToSkynetWeb()
			applyResolverChain(v, rc, &cfg.UpstreamSOCKS, rlog)
			rt := newEmbeddedSkynetWeb(ctx, v.router, v.tpM, &v.skynetFwdMux, v.conf.PK,
				v.services.SelfDial, v.services.SelfDialAs, cfg, rlog)
			rt.names = v.contactNameLookup
			rt.statusProvider = v.proxyStatusProvider()
			v.wireLocalResolverPublish(rt)
			v.wireResolverRequests(rt)
			er.skynet = rt
		} else {
			if v.dmsgC == nil {
				log.WithField("resolver", rc.Name).Warn("dmsg resolver configured but dmsg client not available; skipping")
				continue
			}
			cfg := rc.ToDmsgWeb()
			applyResolverChain(v, rc, &cfg.UpstreamSOCKS, rlog)
			// Falling back to the visor's identity is not fatal, but the log must say so, because the
			// survey whitelist is keyed on the identity.
			resolverC, resolverPK := v.dmsgC, v.conf.PK
			if guest, guestPK, err := v.dmsgWebGuestClient(ctx, "resolver_"+rc.Name, cfg, rlog); err != nil {
				log.WithError(err).WithField("resolver", rc.Name).
					Error("resolver secret_key configured but its client could not be attached; " +
						"falling back to the visor's identity")
			} else if guest != nil {
				resolverC, resolverPK = guest, guestPK
			}
			rt := newEmbeddedDmsgWeb(ctx, resolverC, v.dmsgDC, resolverPK,
				v.services.SelfDial, v.services.SelfDialAs, aliases, dmsgSet, cfg, rlog)
			rt.statusProvider = v.proxyStatusProvider()
			v.wireLocalResolverPublish(rt)
			v.wireResolverRequests(rt)
			if resolverC == v.dmsgC {
				rt.skynetDial = v.dmsgWebSkynetDial
				rt.homePage = v.homePage
				rt.names = v.contactNameLookup
			}
			er.dmsg = rt
		}

		launcher.RegisterApp(er.appName, buildResolverAppFunc(er, rlog))
		out = append(out, er)
		log.WithField("resolver", er.name).
			WithField("kind", resolverKindLabel(rc)).
			WithField("listen", visorconfig.ResolverListenAddr(rc.ProxyAddr, rc.ProxyPort)).
			WithField("enable", rc.Enable).
			Info("Constructed additional resolving proxy")
	}

	v.initLock.Lock()
	v.embeddedResolvers = out
	v.initLock.Unlock()
	return nil
}

// resolverKindLabel renders an entry's kind for logs, spelling the empty
// (default) kind out as "dmsg" rather than showing a blank field.
func resolverKindLabel(rc *visorconfig.ResolverConfig) string {
	if rc.Skynet() {
		return visorconfig.ResolverKindSkynet
	}
	return visorconfig.ResolverKindDmsg
}

// applyResolverChain fills an empty upstream like the primary's auto-chain, unless opted
// out with chain:false. A chained LAN-facing resolver would be an open clearnet relay.
func applyResolverChain(v *Visor, rc *visorconfig.ResolverConfig, upstream *string, log *logging.Logger) {
	if *upstream != "" || !rc.Chained() {
		return
	}
	if rc.Skynet() {
		if v.conf.Launcher == nil {
			return
		}
		for _, ac := range v.conf.Launcher.Apps {
			if ac.Name == skyenv.SkysocksClientName && ac.AutoStart {
				*upstream = skyenv.SkysocksClientAddr
				log.WithField("upstream", *upstream).Info("Auto-chaining resolver → skysocks-client for clearnet")
				return
			}
		}
		return
	}
	if v.conf.SkynetWeb == nil {
		return
	}
	// An extra .dmsg resolver can sit on skynet_web's port, and chaining to itself would loop.
	port := v.conf.SkynetWeb.ProxyPort
	if port == 0 {
		port = defaultSkynetWebProxyPort
	}
	if port == rc.ProxyPort {
		return
	}
	*upstream = fmt.Sprintf("127.0.0.1:%d", port)
	log.WithField("upstream", *upstream).Info("Auto-chaining resolver → skynetweb for unified proxy")
}

// buildResolverAppFunc wraps an additional resolver as a launcher AppFunc.
// See buildDmsgWebAppFunc for why the app client handshake is opened here.
func buildResolverAppFunc(er *embeddedResolver, log *logging.Logger) appcommon.AppFunc {
	if er.dmsg != nil {
		return buildDmsgWebAppFunc(er.dmsg, log)
	}
	return buildSkynetWebAppFunc(er.skynet, log)
}
