// Package visorconfig pkg/visor/visorconfig/walletconfig.go c3-vis-core
package visorconfig

// Wallet custody modes, meaning where keys and wallet files live. See
// docs/design/skycoin-web-wallet-architecture.md.
const (
	// WalletCustodyBrowser keeps keys in the browser, never seen by the host. It works
	// everywhere, so it is the default.
	WalletCustodyBrowser = "browser"

	// WalletCustodyDisk keeps wallet files at Wallet.Dir, served by skycoin-web, on native or
	// `hv serve` only. The host holds the keys.
	WalletCustodyDisk = "disk"

	// WalletCustodyRemote delegates to another visor's skycoin-web over dmsg (Wallet.RemotePK).
	// You trust that remote.
	WalletCustodyRemote = "remote"
)

// WalletConfig is the one wallet block for native, `hv serve` and wasm. The skycoinweb*
// config-gen flags are aliases into it.
type WalletConfig struct {
	// Serve turns the /wallet/ frontend on or off. It has no GUI toggle, since a GUI must not
	// turn off its own host surface.
	Serve bool `json:"serve"`

	// Custody is browser, disk or remote, empty meaning browser. An unrealizable value is
	// clamped by WalletCustody() instead of failing the load.
	Custody string `json:"custody,omitempty"`

	// Dir is the disk-custody directory, holding N seed files rather than a directory per coin,
	// since bip44 lets one seed span chains.
	Dir string `json:"dir,omitempty"`

	// User is the account the wallet server drops to, so a system user does not own the
	// operator's wallet files. Disk custody only.
	User string `json:"user,omitempty"`

	// RemotePK is the visor whose skycoin-web server holds the wallets, for
	// remote custody.
	RemotePK string `json:"remote_pk,omitempty"`
}

// WalletServe reports whether to serve the wallet. Nil-safe, and an omitted block serves it
// (opt-out).
func (v *V1) WalletServe() bool {
	if v == nil {
		return false
	}
	v.mu.RLock()
	defer v.mu.RUnlock()
	if v.Wallet == nil {
		return true
	}
	return v.Wallet.Serve
}

// WalletCustody returns the effective mode, default browser, degrading disk to browser where
// there is no filesystem. See walletCustodyDiskCapable.
func (v *V1) WalletCustody() string {
	if v == nil {
		return WalletCustodyBrowser
	}
	v.mu.RLock()
	defer v.mu.RUnlock()
	if v.Wallet == nil || v.Wallet.Custody == "" {
		return WalletCustodyBrowser
	}
	switch v.Wallet.Custody {
	case WalletCustodyDisk:
		if !walletCustodyDiskCapable {
			return WalletCustodyBrowser
		}
		return WalletCustodyDisk
	case WalletCustodyRemote:
		return WalletCustodyRemote
	default:
		return WalletCustodyBrowser
	}
}

// WalletDir returns the disk-custody wallet directory (empty unless disk
// custody is both selected and realizable).
func (v *V1) WalletDir() string {
	if v.WalletCustody() != WalletCustodyDisk {
		return ""
	}
	v.mu.RLock()
	defer v.mu.RUnlock()
	if v.Wallet == nil {
		return ""
	}
	return v.Wallet.Dir
}

// WalletRemotePK returns the remote-custody target (empty unless remote).
func (v *V1) WalletRemotePK() string {
	if v.WalletCustody() != WalletCustodyRemote {
		return ""
	}
	v.mu.RLock()
	defer v.mu.RUnlock()
	if v.Wallet == nil {
		return ""
	}
	return v.Wallet.RemotePK
}

// WalletCustodyOptions lists the modes this build can realize, disk only with a backend and
// filesystem.
func WalletCustodyOptions() []string {
	if walletCustodyDiskCapable {
		return []string{WalletCustodyBrowser, WalletCustodyDisk, WalletCustodyRemote}
	}
	return []string{WalletCustodyBrowser, WalletCustodyRemote}
}
