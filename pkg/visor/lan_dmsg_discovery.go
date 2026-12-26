// Package visor pkg/visor/lan_dmsg_discovery.go c3-vis-core
// Auto-discovery of LAN DMSG servers from hypervisors.
package visor

import (
	"context"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	dmsgdisc "github.com/skycoin/skywire/pkg/dmsg/disc"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

// dialLANTimeout bounds each attempt on the hypervisor's dmsg server, so a bad LAN entry
// soon gives way to the public address.
const dialLANTimeout = 5 * time.Second

// discoverLANDmsgServer tries the saved dmsg server entries of each hypervisor in turn. With
// none saved, the hypervisor pushes them through SetLANDmsgServer.
func (v *Visor) discoverLANDmsgServer() {
	log := v.MasterLogger().PackageLogger("lan_dmsg_discovery")

	if err := v.mustWaitDmsgReady(); err != nil {
		log.WithError(err).Warn("DMSG not ready, skipping LAN server discovery")
		return
	}

	if v.conf.Dmsg == nil || len(v.conf.Dmsg.LANServers) == 0 {
		log.Debug("No saved LAN DMSG server — waiting for hypervisor to push LAN server info")
		return
	}

	for _, entry := range v.conf.Dmsg.LANServers {
		log.Infof("Trying saved embedded DMSG server: %s @ %s", entry.Static.String(), entry.Server.Address)
		ctx, cancel := context.WithTimeout(context.Background(), dialLANTimeout*2)
		err := v.dmsgC.EnsureSession(ctx, entry)
		cancel()
		if err == nil {
			log.Infof("Connected to saved embedded DMSG server @ %s", entry.Server.Address)
			return
		}
		log.WithError(err).Debugf("Saved embedded DMSG server unreachable @ %s — trying next", entry.Server.Address)
	}

	log.Debug("No saved embedded DMSG server reachable — waiting for hypervisor to push LAN server info")
}

// SetLANDmsgServer is the RPC by which a hypervisor hands over its dmsg server. The visor
// connects (LAN first, then public) and saves both to config for restarts.
func (v *Visor) SetLANDmsgServer(info visorapi.LANDmsgServerInfo) error {
	log := v.MasterLogger().PackageLogger("lan_dmsg_discovery")

	if !info.Enabled || info.PK.Null() {
		return nil
	}
	if info.Address == "" && info.PublicAddress == "" {
		return nil
	}

	log.Infof("Hypervisor pushed embedded DMSG server: PK=%s Address=%s PublicAddress=%s",
		info.PK.String(), info.Address, info.PublicAddress)

	addresses := candidateAddresses(&info)

	var connectedAddr string
	for _, addr := range addresses {
		entry := serverEntry(info.PK, addr)
		ctx, cancel := context.WithTimeout(context.Background(), dialLANTimeout)
		err := v.dmsgC.EnsureSession(ctx, entry)
		cancel()
		if err == nil {
			connectedAddr = addr
			break
		}
		log.WithError(err).Debugf("Pushed embedded DMSG server unreachable @ %s — trying next", addr)
	}

	if connectedAddr == "" {
		log.Warn("Failed to connect to any pushed embedded DMSG server address")
		// Still save what we got — a future restart may succeed even if this push didn't.
		v.saveLANServerToConfig(&info)
		v.saveHypervisorDiscoveryURL(info.DiscoveryURL)
		return nil
	}

	log.Infof("Connected to embedded DMSG server @ %s", connectedAddr)
	v.saveLANServerToConfig(&info)
	v.saveHypervisorDiscoveryURL(info.DiscoveryURL)
	return nil
}

// saveHypervisorDiscoveryURL saves the hypervisor's dmsg discovery proxy URL, used from the
// next restart. An empty string clears it.
func (v *Visor) saveHypervisorDiscoveryURL(url string) {
	log := v.MasterLogger().PackageLogger("lan_dmsg_discovery")
	if v.conf == nil || v.conf.Dmsg == nil {
		return
	}
	if v.conf.Dmsg.HypervisorDiscovery == url {
		// No change — skip the disk write.
		return
	}
	v.conf.Dmsg.HypervisorDiscovery = url
	if len(v.conf.Dmsg.Deployments) > 0 {
		v.conf.Dmsg.Deployments[0].HypervisorDiscovery = url
	}
	if url != "" {
		log.Infof("Saved hypervisor dmsg-discovery URL to config (effective on next restart): %s", url)
	} else {
		log.Info("Cleared hypervisor dmsg-discovery URL from config")
	}
	if err := v.conf.Flush(); err != nil {
		log.WithError(err).Warn("Failed to persist hypervisor discovery URL to config")
	}
}

// candidateAddresses returns the addresses to try, in order: LAN first,
// public second. Empty slots are skipped; identical LAN/public collapse.
func candidateAddresses(info *visorapi.LANDmsgServerInfo) []string {
	addresses := make([]string, 0, 2)
	if info.Address != "" {
		addresses = append(addresses, info.Address)
	}
	if info.PublicAddress != "" && info.PublicAddress != info.Address {
		addresses = append(addresses, info.PublicAddress)
	}
	return addresses
}

func serverEntry(pk cipher.PubKey, address string) *dmsgdisc.Entry {
	return &dmsgdisc.Entry{
		Static: pk,
		Server: &dmsgdisc.Server{
			Address:           address,
			AvailableSessions: 100,
		},
	}
}

// saveLANServerToConfig saves both LAN and public address entries to the
// visor's config so future startups can re-attempt either path.
func (v *Visor) saveLANServerToConfig(info *visorapi.LANDmsgServerInfo) {
	log := v.MasterLogger().PackageLogger("lan_dmsg_discovery")

	if v.conf == nil || v.conf.Dmsg == nil {
		return
	}

	addresses := candidateAddresses(info)
	if len(addresses) == 0 {
		return
	}

	entries := make([]*dmsgdisc.Entry, 0, len(addresses))
	for _, addr := range addresses {
		entries = append(entries, serverEntry(info.PK, addr))
	}

	v.conf.Dmsg.LANServers = entries
	log.Infof("Saved embedded DMSG server entries to config: PK=%s addresses=%v", info.PK.String(), addresses)

	if err := v.conf.Flush(); err != nil {
		log.WithError(err).Warn("Failed to persist config with embedded DMSG server entries")
	}
}
