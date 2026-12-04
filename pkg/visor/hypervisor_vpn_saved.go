// Package visor pkg/visor/hypervisor_vpn_saved.go c3-vis-core
package visor

import (
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/skycoin/skywire/pkg/visor/ui2"
)

// The VPN client pages keep their saved servers (favorites, blocked,
// history, names and notes) and display settings on the hypervisor, in
// vpnSavedFile beside users.db. The Angular UI kept them in one browser's
// localStorage, so they did not follow the user to another browser.

const vpnSavedFile = "vpn-servers.json"

func (hv *Hypervisor) vpnSavedPath() string {
	if hv.c.DBPath == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(hv.c.DBPath), vpnSavedFile)
}

// vpnSavedLoad reads the file once. A hypervisor without a DB path, or one
// whose file cannot be read, starts empty and keeps the data in memory.
// The caller holds vpnSavedMu.
func (hv *Hypervisor) vpnSavedLoad() *ui2.VPNSaved {
	if hv.vpnSaved != nil {
		return hv.vpnSaved
	}
	hv.vpnSaved = &ui2.VPNSaved{}
	if path := hv.vpnSavedPath(); path != "" {
		if b, err := os.ReadFile(path); err == nil { //nolint:gosec // our own file
			if err := json.Unmarshal(b, hv.vpnSaved); err != nil && hv.logger != nil {
				hv.logger.WithError(err).Warn("Ignoring unreadable VPN saved servers file")
			}
		}
	}
	return hv.vpnSaved
}

// vpnSavedGet is a copy of the saved servers and settings.
func (hv *Hypervisor) vpnSavedGet() ui2.VPNSaved {
	hv.vpnSavedMu.Lock()
	defer hv.vpnSavedMu.Unlock()
	s := *hv.vpnSavedLoad()
	s.Servers = append([]ui2.VPNSavedServer(nil), s.Servers...)
	return s
}

// vpnSavedChange runs f on the saved data and writes the file.
func (hv *Hypervisor) vpnSavedChange(f func(*ui2.VPNSaved)) error {
	hv.vpnSavedMu.Lock()
	defer hv.vpnSavedMu.Unlock()
	s := hv.vpnSavedLoad()
	f(s)
	path := hv.vpnSavedPath()
	if path == "" {
		return nil
	}
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(path+".tmp", b, 0o600); err != nil {
		return err
	}
	return os.Rename(path+".tmp", path)
}
