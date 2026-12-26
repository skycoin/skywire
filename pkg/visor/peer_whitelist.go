// Package visor pkg/visor/peer_whitelist.go c3-vis-core
// peerWhitelist is the one live list of PKs that may manage the visor. A hypervisor adds its
// own hypervisors through AddPtyWhitelist, so trust flows up the chain.
package visor

import (
	"slices"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/pty"
	"github.com/skycoin/skywire/pkg/util/rpcutil"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

// newPeerWhitelist builds the shared whitelist from the visor's PK, its hypervisors and the
// pty whitelist.
func newPeerWhitelist(conf *visorconfig.V1) pty.Whitelist {
	wl := pty.NewMemoryWhitelist()
	pks := []cipher.PubKey{conf.PK}
	pks = append(pks, conf.Hypervisors...)
	if conf.Pty != nil {
		pks = append(pks, conf.Pty.Whitelist...)
	}
	_ = wl.Add(pks...) //nolint:errcheck,gosec // memoryWhitelist.Add never errors
	return wl
}

// newPtyWhitelist is who gets shell and files. Under hypervisor_rpc_restricted (phone) it is
// pty.whitelist only, without own PK since a hypervisor can make the visor dial itself.
func newPtyWhitelist(conf *visorconfig.V1, peers pty.Whitelist) pty.Whitelist {
	if !conf.HypervisorRPCRestricted {
		return peers
	}
	wl := pty.NewMemoryWhitelist()
	if conf.Pty != nil {
		_ = wl.Add(conf.Pty.Whitelist...) //nolint:errcheck,gosec // memoryWhitelist.Add never errors
	}
	return wl
}

// AddPtyWhitelist merges PKs into the live whitelist, granting pty and RPC trust. It is
// idempotent and logs every change with full PKs.
func (v *Visor) AddPtyWhitelist(pks []cipher.PubKey) error {
	if v.peerWhitelist == nil || len(pks) == 0 {
		return nil
	}
	for _, pk := range pks {
		v.log.WithField("pk", pk.String()).
			Info("Adding PK to peer whitelist (transitive hypervisor trust)")
	}
	if err := v.peerWhitelist.Add(pks...); err != nil {
		return err
	}
	// Re-apply CXO allowlists so a newly trusted hypervisor can subscribe at once.
	v.refreshGatedCXOAllowlists()
	return nil
}

// AddPtyWhitelist is the RPC gateway for Visor.AddPtyWhitelist.
func (r *RPC) AddPtyWhitelist(in *visorapi.AddPtyWhitelistIn, _ *struct{}) (err error) {
	defer rpcutil.LogCall(r.log, "AddPtyWhitelist", in)(nil, &err)

	if r.link == nil || r.link.hvPK.Null() {
		return errVouchNotHypervisor
	}
	if v, ok := r.visor.(*Visor); ok {
		v.vouchedKeysAdd(r.link.hvPK, in.PKs)
	}
	return r.visor.AddPtyWhitelist(in.PKs)
}

// setPtyWhitelistLive replaces the configured pty whitelist. Removed keys lose trust unless
// they are this visor or a configured hypervisor.
func (v *Visor) setPtyWhitelistLive(want []cipher.PubKey) error {
	var had []cipher.PubKey
	if v.conf.Pty != nil {
		had = append(had, v.conf.Pty.Whitelist...)
	}
	if err := v.conf.UpdatePtyWhitelist(want); err != nil {
		return err
	}
	if v.rpcRestricted() && v.ptyWhitelist != nil {
		if err := v.ptyWhitelist.Add(want...); err != nil {
			return err
		}
		for _, pk := range had {
			if pkIn(want, pk) {
				continue
			}
			if err := v.ptyWhitelist.Remove(pk); err != nil {
				return err
			}
			v.peerSessionsEnd(pk)
		}
	}
	if v.peerWhitelist == nil {
		return nil
	}
	if len(want) > 0 {
		if err := v.peerWhitelist.Add(want...); err != nil {
			return err
		}
	}
	for _, pk := range had {
		if pkIn(want, pk) || pkIn(v.configuredHypervisors(), pk) {
			continue
		}
		v.dropPeerTrust(pk)
	}
	v.refreshGatedCXOAllowlists()
	return nil
}

func pkIn(set []cipher.PubKey, pk cipher.PubKey) bool {
	return slices.Contains(set, pk)
}
