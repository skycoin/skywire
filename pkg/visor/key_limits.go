// Package visor pkg/visor/key_limits.go c3-vis-core
package visor

import (
	"errors"
	"slices"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/pty"
)

var errVouchNotHypervisor = errors.New("AddPtyWhitelist is only served to a hypervisor")

// unlimitedWhitelist refuses the keys that pty.key_access limits. It guards
// services that cannot apply such a limit.
type unlimitedWhitelist struct {
	pty.Whitelist
	limited func(cipher.PubKey) bool
}

// Get reports whether pk is whitelisted and has no limits.
func (w unlimitedWhitelist) Get(pk cipher.PubKey) (bool, error) {
	ok, err := w.Whitelist.Get(pk)
	return ok && err == nil && !w.limited(pk), err
}

func (v *Visor) unlimitedOnly(whitelist pty.Whitelist) pty.Whitelist {
	if whitelist == nil {
		return nil
	}
	return unlimitedWhitelist{Whitelist: whitelist, limited: v.conf.PtyKeyLimited}
}

// managerWhitelist is who may control this visor over the network. A limited
// key may not, because it could lift its own limits.
func (v *Visor) managerWhitelist() pty.Whitelist { return v.unlimitedOnly(v.peerWhitelist) }

func (v *Visor) vouchedKeysAdd(hvPK cipher.PubKey, pks []cipher.PubKey) {
	v.vouchedKeysMu.Lock()
	defer v.vouchedKeysMu.Unlock()
	if v.vouchedKeys == nil {
		v.vouchedKeys = make(map[cipher.PubKey][]cipher.PubKey)
	}
	for _, pk := range pks {
		if !slices.Contains(v.vouchedKeys[hvPK], pk) {
			v.vouchedKeys[hvPK] = append(v.vouchedKeys[hvPK], pk)
		}
	}
}

// vouchedKeysDrop takes trust from the keys that only hvPK vouched for.
func (v *Visor) vouchedKeysDrop(hvPK cipher.PubKey) {
	v.vouchedKeysMu.Lock()
	vouched := v.vouchedKeys[hvPK]
	delete(v.vouchedKeys, hvPK)
	keep := append([]cipher.PubKey{v.conf.PK}, v.configuredHypervisors()...)
	for _, pks := range v.vouchedKeys {
		keep = append(keep, pks...)
	}
	v.vouchedKeysMu.Unlock()
	if v.conf.Pty != nil {
		keep = append(keep, v.conf.Pty.Whitelist...)
	}
	for _, pk := range vouched {
		if slices.Contains(keep, pk) {
			continue
		}
		if err := v.peerWhitelist.Remove(pk); err != nil {
			v.log.WithError(err).WithField("pk", pk.String()).Warn("Could not remove a key a hypervisor vouched for")
		}
		v.peerSessionsEnd(pk)
	}
}
