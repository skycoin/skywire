// Package visor pkg/visor/pty_whitelist.go c3-vis-core
//
// Live editing of pty.whitelist for `skywire cli pty whitelist` and the
// ui2 visor page. Edits go through SetConfigFields, so they reach the
// running pty host at once and are written to the config and skywire.conf.
package visor

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/util/rpcutil"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

// ptyWhitelistEditMu serializes the read, change and write of pty.whitelist.
var ptyWhitelistEditMu sync.Mutex

// errPtyNotConfigured is returned when the config has no pty block.
var errPtyNotConfigured = errors.New("this visor has no pty block in its config")

// PtyWhitelist implements visorapi.API.
func (v *Visor) PtyWhitelist() (*visorapi.PtyWhitelist, error) {
	if v.conf == nil {
		return nil, errors.New("visor has no current config")
	}
	var wl []cipher.PubKey
	if v.conf.Pty != nil {
		wl = append(wl, v.conf.Pty.Whitelist...)
	}
	hvs := v.configuredHypervisors()

	out := &visorapi.PtyWhitelist{Whitelist: wl, Entries: []visorapi.PtyWhitelistEntry{}}
	if out.Whitelist == nil {
		out.Whitelist = []cipher.PubKey{}
	}
	at := map[cipher.PubKey]int{}
	note := func(pk cipher.PubKey, src visorapi.PtyWhitelistSource) {
		i, ok := at[pk]
		if !ok {
			i = len(out.Entries)
			at[pk] = i
			out.Entries = append(out.Entries, visorapi.PtyWhitelistEntry{PK: pk})
		}
		e := &out.Entries[i]
		if !slices.Contains(e.Sources, src) {
			e.Sources = append(e.Sources, src)
		}
		if src != visorapi.PtyWhitelistSourceConfig {
			e.Implicit = true
		}
	}
	if v.rpcRestricted() {
		// Only pty.whitelist opens the pty here, see newPtyWhitelist.
		for _, pk := range wl {
			note(pk, visorapi.PtyWhitelistSourceConfig)
		}
		return out, nil
	}
	note(v.conf.PK, visorapi.PtyWhitelistSourceVisor)
	for _, pk := range hvs {
		note(pk, visorapi.PtyWhitelistSourceHypervisor)
	}
	for _, pk := range wl {
		note(pk, visorapi.PtyWhitelistSourceConfig)
	}
	// Keys a connected hypervisor vouched for (its own hypervisors).
	if v.peerWhitelist != nil {
		if all, err := v.peerWhitelist.All(); err == nil {
			var rest []cipher.PubKey
			for pk, ok := range all {
				if _, seen := at[pk]; ok && !seen {
					rest = append(rest, pk)
				}
			}
			slices.SortFunc(rest, func(a, b cipher.PubKey) int { return a.Big().Cmp(b.Big()) })
			for _, pk := range rest {
				note(pk, visorapi.PtyWhitelistSourceTransitive)
			}
		}
	}
	return out, nil
}

// PtyWhitelistEdit implements visorapi.API.
func (v *Visor) PtyWhitelistEdit(op string, pks []cipher.PubKey) (*visorapi.PtyWhitelist, error) {
	if v.conf == nil {
		return nil, errors.New("visor has no current config")
	}
	if v.conf.Pty == nil {
		return nil, errPtyNotConfigured
	}
	ptyWhitelistEditMu.Lock()
	defer ptyWhitelistEditMu.Unlock()

	cur, err := v.PtyWhitelist()
	if err != nil {
		return nil, err
	}
	want, err := ptyWhitelistApply(cur, op, pks)
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(want)
	if err != nil {
		return nil, err
	}
	if _, err := v.SetConfigFields(map[string]json.RawMessage{"pty.whitelist": raw}); err != nil {
		return nil, err
	}
	for _, pk := range pks {
		v.log.WithField("pk", pk.String()).WithField("op", op).Info("pty whitelist changed")
	}
	return v.PtyWhitelist()
}

// ptyWhitelistApply returns pty.whitelist after op. It refuses to remove a
// key that is allowed implicitly and says where that key comes from.
func ptyWhitelistApply(cur *visorapi.PtyWhitelist, op string, pks []cipher.PubKey) ([]cipher.PubKey, error) {
	switch op {
	case "clear":
		return []cipher.PubKey{}, nil
	case "add":
		if len(pks) == 0 {
			return nil, errors.New("add needs at least one PK")
		}
		out := append([]cipher.PubKey{}, cur.Whitelist...)
		for _, pk := range pks {
			if pk.Null() {
				return nil, errors.New("the null public key cannot be whitelisted")
			}
			if !slices.Contains(out, pk) {
				out = append(out, pk)
			}
		}
		return out, nil
	case "rm":
		if len(pks) == 0 {
			return nil, errors.New("rm needs at least one PK")
		}
		for _, pk := range pks {
			if e := ptyWhitelistEntryOf(cur, pk); e != nil && e.Implicit {
				return nil, ptyWhitelistImplicitError(*e)
			}
		}
		out := []cipher.PubKey{}
		for _, pk := range cur.Whitelist {
			if !slices.Contains(pks, pk) {
				out = append(out, pk)
			}
		}
		return out, nil
	}
	return nil, fmt.Errorf("unknown op %q: want add, rm or clear", op)
}

func ptyWhitelistEntryOf(cur *visorapi.PtyWhitelist, pk cipher.PubKey) *visorapi.PtyWhitelistEntry {
	for i := range cur.Entries {
		if cur.Entries[i].PK == pk {
			return &cur.Entries[i]
		}
	}
	return nil
}

func ptyWhitelistImplicitError(e visorapi.PtyWhitelistEntry) error {
	switch {
	case slices.Contains(e.Sources, visorapi.PtyWhitelistSourceVisor):
		return fmt.Errorf("%s is this visor's own key and is always allowed", e.PK)
	case slices.Contains(e.Sources, visorapi.PtyWhitelistSourceHypervisor):
		return fmt.Errorf("%s is allowed implicitly as a configured hypervisor; remove it from the hypervisor config with `skywire cli visor hv rm %s` (or HYPERVISORPKS in skywire.conf)", e.PK, e.PK)
	default:
		return fmt.Errorf("%s is allowed implicitly through a connected hypervisor's own hypervisor config; change that hypervisor's config", e.PK)
	}
}

// PtyWhitelist is the RPC gateway for Visor.PtyWhitelist.
func (r *RPC) PtyWhitelist(_ *struct{}, out *visorapi.PtyWhitelist) (err error) {
	defer rpcutil.LogCall(r.log, "PtyWhitelist", nil)(out, &err)
	wl, err := r.visor.PtyWhitelist()
	if wl != nil {
		*out = *wl
	}
	return err
}

// PtyWhitelistEdit is the RPC gateway for Visor.PtyWhitelistEdit.
func (r *RPC) PtyWhitelistEdit(in *visorapi.PtyWhitelistEditIn, out *visorapi.PtyWhitelist) (err error) {
	defer rpcutil.LogCall(r.log, "PtyWhitelistEdit", in)(out, &err)
	wl, err := r.visor.PtyWhitelistEdit(in.Op, in.PKs)
	if wl != nil {
		*out = *wl
	}
	return err
}
