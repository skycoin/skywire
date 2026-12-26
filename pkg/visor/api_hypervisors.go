// Package visor pkg/visor/api_hypervisors.go c3-vis-core
package visor

import (
	"context"
	"fmt"
	"slices"
	"sync"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/skyenv"
)

// AddHypervisor connects a hypervisor at runtime and saves it to the config and
// HYPERVISORPKS in skywire.conf, so it survives restarts and package updates.
func (v *Visor) AddHypervisor(hvPK cipher.PubKey) error {
	if v.dmsgC == nil {
		return fmt.Errorf("DMSG client not running")
	}

	v.initLock.Lock()
	if _, ok := v.connectedHypervisors[hvPK]; ok {
		v.initLock.Unlock()
		return fmt.Errorf("already connected to hypervisor %s", hvPK)
	}
	v.initLock.Unlock()

	log := v.MasterLogger().PackageLogger("hypervisor_client").WithField("hypervisor_pk", hvPK)

	addr := dmsg.Addr{PK: hvPK, Port: skyenv.DmsgHypervisorPort}
	rpcS, link, err := newHypervisorRPCServer(v, addr.PK)
	if err != nil {
		return fmt.Errorf("failed to start RPC server for hypervisor %s: %w", hvPK, err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	wg := new(sync.WaitGroup)
	wg.Add(1)

	hvErrs := make(chan error, 1)
	go func() {
		defer wg.Done()
		defer func() {
			v.initLock.Lock()
			delete(v.connectedHypervisors, hvPK)
			delete(v.hypervisorCancels, hvPK)
			v.initLock.Unlock()
		}()
		v.initLock.Lock()
		v.connectedHypervisors[hvPK] = true
		v.hypervisorCancels[hvPK] = cancel
		v.initLock.Unlock()
		ServeRPCClient(ctx, log, v.tpM, v.dmsgC, rpcS, link, addr, hvErrs)
	}()

	v.pushCloseStack("hypervisor.runtime."+hvPK.String()[:shortHashLen], func() error {
		cancel()
		wg.Wait()
		return nil
	})

	// Persist so the change survives a restart (the operator is configuring this
	// hypervisor, not just connecting once). Best-effort — see persistHypervisors.
	v.persistHypervisors(addPK(v.configuredHypervisors(), hvPK))

	// A hypervisor uses RPC and pty, so whitelist it now rather than at the next restart
	// (#4484).
	if v.peerWhitelist != nil {
		if err := v.peerWhitelist.Add(hvPK); err == nil {
			v.refreshGatedCXOAllowlists()
		}
	}
	v.hvPairingState().forget(hvPK)

	return nil
}

// configuredHypervisors returns a copy of the visor's configured hypervisor PKs.
// It locks because the mailbox app reads it while an operator may change it.
func (v *Visor) configuredHypervisors() []cipher.PubKey {
	if v.conf == nil {
		return nil
	}
	return v.conf.GetHypervisors()
}

// addPK returns pks with pk appended if not already present.
func addPK(pks []cipher.PubKey, pk cipher.PubKey) []cipher.PubKey {
	if slices.Contains(pks, pk) {
		return pks
	}
	return append(pks, pk)
}

// removePK returns pks without pk.
func removePK(pks []cipher.PubKey, pk cipher.PubKey) []cipher.PubKey {
	out := pks[:0:0]
	for _, p := range pks {
		if p != pk {
			out = append(out, p)
		}
	}
	return out
}

// persistHypervisors saves want to the config and HYPERVISORPKS. A write error is only
// logged, as a wasm or STDIN config cannot write.
func (v *Visor) persistHypervisors(want []cipher.PubKey) {
	if v.conf == nil || v.conf.Path() == "" {
		return // not file-backed; runtime change stands without persistence
	}
	if err := v.conf.UpdateHypervisors(want); err != nil {
		v.log.WithError(err).Warn("failed to persist hypervisors to config")
	}
}

// RemoveHypervisor tears down a runtime-added hypervisor connection. It returns nil if pk is
// not one.
func (v *Visor) RemoveHypervisor(hvPK cipher.PubKey) error {
	v.initLock.Lock()
	cancel, ok := v.hypervisorCancels[hvPK]
	v.initLock.Unlock()
	// Tell the hypervisor first, so it records a detach and does not alert.
	v.sayGoodbye(byeDetached, hvPK)
	if ok {
		// The goroutine's deferred cleanup removes hvPK. This also works for config-loaded
		// hypervisors.
		cancel()
	}
	// Persist the removal regardless (even if the connection was already gone or
	// never tracked) so the visor doesn't reconnect to it on the next restart.
	v.persistHypervisors(removePK(v.configuredHypervisors(), hvPK))
	v.dropPeerTrust(hvPK)
	return nil
}

// dropPeerTrust removes a removed hypervisor from the live whitelist, unless Pty.Whitelist
// has it or it is this visor.
func (v *Visor) dropPeerTrust(pk cipher.PubKey) {
	if v.peerWhitelist == nil || v.conf == nil || pk == v.conf.PK {
		return
	}
	v.vouchedKeysDrop(pk)
	if v.conf.Pty != nil {
		if slices.Contains(v.conf.Pty.Whitelist, pk) {
			return
		}
	}
	if err := v.peerWhitelist.Remove(pk); err == nil {
		v.peerSessionsEnd(pk)
		v.refreshGatedCXOAllowlists()
	}
}

// RemoveAllHypervisors disconnects every runtime-added hypervisor and returns the count.
func (v *Visor) RemoveAllHypervisors() (int, error) {
	v.initLock.Lock()
	cancels := make([]context.CancelFunc, 0, len(v.hypervisorCancels))
	removed := v.configuredHypervisors()
	for pk, c := range v.hypervisorCancels {
		cancels = append(cancels, c)
		removed = append(removed, pk)
	}
	v.initLock.Unlock()
	v.sayGoodbye(byeDetached)
	for _, c := range cancels {
		c()
	}
	// Persist an empty configured set so none reconnect on restart (now that
	// config-loaded hypervisors are tracked + canceled here too).
	v.persistHypervisors(nil)
	for _, pk := range removed {
		v.dropPeerTrust(pk)
	}
	return len(cancels), nil
}

// SetHypervisorPassword changes the HV UI admin password over local RPC, erroring if this
// visor hosts no hypervisor.
func (v *Visor) SetHypervisorPassword(oldPassword, newPassword string) error {
	if v.hvInstance == nil {
		return fmt.Errorf("hypervisor not running on this visor")
	}
	return v.hvInstance.users.ChangeAdminPassword(oldPassword, newPassword)
}

// SetHypervisorPasswordForce sets the admin password without the old one, creating the
// account if needed. It is for the privileged local RPC.
func (v *Visor) SetHypervisorPasswordForce(newPassword string) error {
	if v.hvInstance == nil {
		return fmt.Errorf("hypervisor not running on this visor")
	}
	return v.hvInstance.users.SetAdminPassword(newPassword)
}
