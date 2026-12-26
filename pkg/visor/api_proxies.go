// Package visor pkg/visor/api_proxies.go c3-vis-core
// Runtime status and live toggling for the in-process resolving proxies. Toggling does not
// rewrite the config, so a restart reverts to it.
package visor

import (
	"fmt"

	"github.com/skycoin/skywire/pkg/dmsgweb"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/skyenv"
	"github.com/skycoin/skywire/pkg/skynetweb"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

// EmbeddedProxies reports each resolver's state, so the UI can tell "disabled" from
// "absent".
func (v *Visor) EmbeddedProxies() (*visorapi.EmbeddedProxiesStatus, error) {
	out := &visorapi.EmbeddedProxiesStatus{}
	if v == nil || v.conf == nil {
		return out, nil
	}

	v.initLock.RLock()
	dmsgRuntime := v.embeddedDmsgWeb
	skynetRuntime := v.embeddedSkynetWeb
	bridgeRuntime := v.embeddedSkymailBridge
	v.initLock.RUnlock()

	// Also report from the runtime, since a resolver can be built by RPC without a config
	// section.
	if cfg := v.conf.DmsgWeb; cfg != nil {
		out.DmsgWeb = dmsgProxyInfo(cfg, dmsgRuntime)
	} else if dmsgRuntime != nil {
		// Runtime exists but config is nil — constructed on-the-fly.
		out.DmsgWeb = dmsgProxyInfo(&visorconfig.DmsgWebConfig{Enable: true}, dmsgRuntime)
	}
	if cfg := v.conf.SkynetWeb; cfg != nil {
		out.SkynetWeb = skynetProxyInfo(cfg, skynetRuntime)
	} else if skynetRuntime != nil {
		out.SkynetWeb = skynetProxyInfo(&visorconfig.SkynetWebConfig{Enable: true}, skynetRuntime)
	}
	if cfg := v.conf.SkymailBridge; cfg != nil {
		out.SkymailBridge = skymailBridgeInfo(cfg, bridgeRuntime)
	} else if bridgeRuntime != nil {
		out.SkymailBridge = skymailBridgeInfo(&visorconfig.SkymailBridgeConfig{Enable: true}, bridgeRuntime)
	}
	return out, nil
}

// SetEmbeddedProxyEnabled starts or stops the "dmsg" or "skynet" resolver, building it with
// defaults if it has no config section.
func (v *Visor) SetEmbeddedProxyEnabled(kind string, enable bool) error {
	if v == nil {
		return fmt.Errorf("visor not initialized")
	}
	switch kind {
	case "dmsg", "dmsgweb", "dmsg_web":
		v.initLock.Lock()
		runtime := v.embeddedDmsgWeb
		if runtime == nil && enable {
			if v.dmsgC == nil {
				v.initLock.Unlock()
				return fmt.Errorf("dmsg client not available; cannot start dmsgweb resolver")
			}
			cfg := &visorconfig.DmsgWebConfig{Enable: true}
			// Chain dmsgweb's upstream to skynetweb's SOCKS5 port so the browser needs one proxy for
			// both .dmsg and .skynet.
			cfg.UpstreamSOCKS = fmt.Sprintf("127.0.0.1:%d", defaultSkynetWebProxyPort)
			log := logging.MustGetLogger("embedded_dmsgweb")
			aliases, dmsgSet := resolverAliasesAndDmsgServers(v)
			runtime = newEmbeddedDmsgWeb(v.ctx, v.dmsgC, v.dmsgDC, v.conf.PK, v.services.SelfDial, v.services.SelfDialAs, aliases, dmsgSet, cfg, log)
			runtime.skynetDial = v.dmsgWebSkynetDial
			runtime.homePage = v.homePage
			runtime.names = v.contactNameLookup
			v.wireLocalResolverPublish(runtime)
			v.wireResolverRequests(runtime)
			v.embeddedDmsgWeb = runtime
		}
		v.initLock.Unlock()
		if runtime == nil {
			if !enable {
				return nil
			}
			return fmt.Errorf("embedded dmsgweb could not be constructed")
		}
		if enable {
			if err := runtime.Start(); err != nil {
				return err
			}
			// Start skynetweb too so the chain works. It is optional, so errors are ignored.
			v.autoStartSkynetWeb()
			return nil
		}
		return runtime.Stop()
	case "skynet", "skynetweb", "skynet_web":
		v.initLock.Lock()
		runtime := v.embeddedSkynetWeb
		if runtime == nil && enable {
			if v.router == nil {
				v.initLock.Unlock()
				return fmt.Errorf("router not available; cannot start skynetweb resolver")
			}
			cfg := &visorconfig.SkynetWebConfig{Enable: true}
			log := logging.MustGetLogger("embedded_skynetweb")
			runtime = newEmbeddedSkynetWeb(v.ctx, v.router, v.tpM, &v.skynetFwdMux, v.conf.PK, v.services.SelfDial, v.services.SelfDialAs, cfg, log)
			runtime.names = v.contactNameLookup
			v.wireLocalResolverPublish(runtime)
			v.wireResolverRequests(runtime)
			v.embeddedSkynetWeb = runtime
		}
		v.initLock.Unlock()
		if runtime == nil {
			if !enable {
				return nil
			}
			return fmt.Errorf("embedded skynetweb could not be constructed")
		}
		if enable {
			return runtime.Start()
		}
		return runtime.Stop()
	case "bridge", "skymail", "skymail_bridge", "skymailbridge":
		v.initLock.Lock()
		runtime := v.embeddedSkymailBridge
		if runtime == nil && enable {
			if v.dmsgC == nil {
				v.initLock.Unlock()
				return fmt.Errorf("dmsg client not available; cannot start skymail-bridge")
			}
			cfg := &visorconfig.SkymailBridgeConfig{Enable: true}
			log := logging.MustGetLogger("embedded_skymail_bridge")
			runtime = newEmbeddedSkymailBridge(v.ctx, v.dmsgC, cfg, log)
			v.embeddedSkymailBridge = runtime
		}
		v.initLock.Unlock()
		if runtime == nil {
			if !enable {
				return v.persistSkymailBridge(false)
			}
			return fmt.Errorf("embedded skymail-bridge could not be constructed")
		}
		if enable {
			if err := runtime.Start(); err != nil {
				return err
			}
		} else if err := runtime.Stop(); err != nil {
			return err
		}
		return v.persistSkymailBridge(enable)
	default:
		return fmt.Errorf("unknown proxy kind %q (want \"dmsg\", \"skynet\", or \"bridge\")", kind)
	}
}

// SetEmbeddedProxyUpstream sets a resolver's upstream SOCKS5 address and restarts it. ""
// clears the upstream.
func (v *Visor) SetEmbeddedProxyUpstream(kind, addr string) error {
	switch kind {
	case "dmsg", "dmsgweb", "dmsg_web":
		v.initLock.Lock()
		runtime := v.embeddedDmsgWeb
		v.initLock.Unlock()
		if runtime == nil {
			return fmt.Errorf("dmsgweb resolver not initialized")
		}
		return runtime.SetUpstream(addr)
	case "skynet", "skynetweb", "skynet_web":
		v.initLock.Lock()
		runtime := v.embeddedSkynetWeb
		v.initLock.Unlock()
		if runtime == nil {
			return fmt.Errorf("skynetweb resolver not initialized")
		}
		return runtime.SetUpstream(addr)
	default:
		return fmt.Errorf("unknown proxy kind %q (want \"dmsg\" or \"skynet\")", kind)
	}
}

// SetEmbeddedProxyBind sets and persists the SOCKS5 bind host, "" being loopback. On
// autoconfig hosts set DMSGWEBADDR in skywire.conf or it is reset.
func (v *Visor) SetEmbeddedProxyBind(kind, addr string) error {
	if v == nil {
		return fmt.Errorf("visor not initialized")
	}
	switch kind {
	case "dmsg", "dmsgweb", "dmsg_web":
		v.initLock.Lock()
		runtime := v.embeddedDmsgWeb
		if v.conf.DmsgWeb == nil {
			v.conf.DmsgWeb = &visorconfig.DmsgWebConfig{}
		}
		v.conf.DmsgWeb.Enable = true
		v.conf.DmsgWeb.ProxyAddr = addr
		v.initLock.Unlock()
		if runtime != nil {
			if err := runtime.SetBind(addr); err != nil {
				return err
			}
		}
		return v.conf.Flush()
	case "skynet", "skynetweb", "skynet_web":
		v.initLock.Lock()
		runtime := v.embeddedSkynetWeb
		if v.conf.SkynetWeb == nil {
			v.conf.SkynetWeb = &visorconfig.SkynetWebConfig{}
		}
		v.conf.SkynetWeb.Enable = true
		v.conf.SkynetWeb.ProxyAddr = addr
		v.initLock.Unlock()
		if runtime != nil {
			if err := runtime.SetBind(addr); err != nil {
				return err
			}
		}
		return v.conf.Flush()
	default:
		return fmt.Errorf("unknown proxy kind %q (want \"dmsg\" or \"skynet\")", kind)
	}
}

func dmsgProxyInfo(cfg *visorconfig.DmsgWebConfig, runtime *EmbeddedDmsgWeb) *visorapi.EmbeddedProxyInfo {
	info := &visorapi.EmbeddedProxyInfo{
		Enabled:       cfg.Enable,
		DomainSuffix:  stringOrDefault(cfg.DomainSuffix, dmsgweb.DefaultDomainSuffix),
		SocksAddr:     localSocksAddr(true, uintOrDefault(cfg.ProxyPort, defaultDmsgWebProxyPort)),
		UpstreamSOCKS: cfg.UpstreamSOCKS,
		UpstreamRules: cfg.UpstreamRules,
	}
	if runtime != nil {
		info.Running = runtime.Running()
		info.Stats = dmsgStatsToAPI(runtime.Stats())
		info.UpstreamRules = runtime.UpstreamRules()
		if u := runtime.Upstream(); u != "" {
			info.UpstreamSOCKS = u
		}
	}
	return info
}

// skymailBridgeInfo renders SMTP bridge status. The bridge has no SOCKS5 or upstream.
func skymailBridgeInfo(cfg *visorconfig.SkymailBridgeConfig, runtime *EmbeddedSkymailBridge) *visorapi.EmbeddedSkymailInfo {
	info := &visorapi.EmbeddedSkymailInfo{
		Enabled: cfg.Enable,
		Addr:    cfg.Addr,
		Mode:    cfg.Mode,
		Suffix:  cfg.Suffix,
	}
	if info.Addr == "" {
		info.Addr = defaultSkymailBridgeAddr
	}
	if info.Mode == "" {
		info.Mode = "b"
	}
	if info.Suffix == "" {
		info.Suffix = ".skynet"
	}
	if runtime != nil {
		info.Running = runtime.Running()
		if a := runtime.Addr(); a != "" {
			info.Addr = a
		}
		if m := runtime.Mode(); m != "" {
			info.Mode = m
		}
	}
	return info
}

func skynetProxyInfo(cfg *visorconfig.SkynetWebConfig, runtime *EmbeddedSkynetWeb) *visorapi.EmbeddedProxyInfo {
	info := &visorapi.EmbeddedProxyInfo{
		Enabled:       cfg.Enable,
		DomainSuffix:  stringOrDefault(cfg.DomainSuffix, skynetweb.DefaultDomainSuffix),
		SocksAddr:     localSocksAddr(true, uintOrDefault(cfg.ProxyPort, defaultSkynetWebProxyPort)),
		UpstreamSOCKS: cfg.UpstreamSOCKS,
		UpstreamRules: cfg.UpstreamRules,
	}
	if runtime != nil {
		info.Running = runtime.Running()
		info.Stats = skynetStatsToAPI(runtime.Stats())
		info.UpstreamRules = runtime.UpstreamRules()
		if u := runtime.Upstream(); u != "" {
			info.UpstreamSOCKS = u
		}
	}
	return info
}

// autoStartSkynetWeb best-effort starts skynetweb after dmsgweb so the chain works. Errors
// are ignored since .dmsg still resolves.
func (v *Visor) autoStartSkynetWeb() {
	v.initLock.Lock()
	runtime := v.embeddedSkynetWeb
	if runtime == nil {
		if v.router == nil {
			v.initLock.Unlock()
			return
		}
		cfg := &visorconfig.SkynetWebConfig{Enable: true}
		log := logging.MustGetLogger("embedded_skynetweb")
		runtime = newEmbeddedSkynetWeb(v.ctx, v.router, v.tpM, &v.skynetFwdMux, v.conf.PK, v.services.SelfDial, v.services.SelfDialAs, cfg, log)
		runtime.names = v.contactNameLookup
		v.wireLocalResolverPublish(runtime)
		v.wireResolverRequests(runtime)
		v.embeddedSkynetWeb = runtime
	}
	v.initLock.Unlock()
	if !runtime.Running() {
		_ = runtime.Start() //nolint:errcheck
	}
}

// localSocksAddr returns the localhost listener, or "" when disabled so a configured port is
// not advertised.
func localSocksAddr(enabled bool, port uint) string {
	if !enabled || port == 0 {
		return ""
	}
	return fmt.Sprintf("127.0.0.1:%d", port)
}

// dmsgStatsToAPI and skynetStatsToAPI are duplicated because the source types differ per
// package.
func dmsgStatsToAPI(s dmsgweb.StatsSnapshot) *visorapi.EmbeddedProxyStats {
	return &visorapi.EmbeddedProxyStats{
		StartedAt:     s.StartedAt,
		UptimeSec:     s.UptimeSec,
		TotalRequests: s.TotalRequests,
		Successful:    s.Successful,
		Failed:        s.Failed,
		Active:        s.Active,
		LastRequestAt: s.LastRequestAt,
		LastSuccessAt: s.LastSuccessAt,
		LastFailureAt: s.LastFailureAt,
		LastError:     s.LastError,
	}
}

func skynetStatsToAPI(s skynetweb.StatsSnapshot) *visorapi.EmbeddedProxyStats {
	return &visorapi.EmbeddedProxyStats{
		StartedAt:     s.StartedAt,
		UptimeSec:     s.UptimeSec,
		TotalRequests: s.TotalRequests,
		Successful:    s.Successful,
		Failed:        s.Failed,
		Active:        s.Active,
		LastRequestAt: s.LastRequestAt,
		LastSuccessAt: s.LastSuccessAt,
		LastFailureAt: s.LastFailureAt,
		LastError:     s.LastError,
	}
}

// persistSkymailBridge saves a bridge toggle, which the flush mirrors to SKYMAILBRIDGE so it
// survives autoconfig.
func (v *Visor) persistSkymailBridge(enable bool) error {
	if v.conf == nil {
		return nil
	}
	if v.conf.SkymailBridge == nil {
		if !enable {
			return nil
		}
		v.conf.SkymailBridge = &visorconfig.SkymailBridgeConfig{Addr: skyenv.SkymailBridgeAddr, Mode: "b"}
	}
	v.conf.SkymailBridge.Enable = enable
	return v.conf.Flush()
}
