//go:build linux

// Package visorconfig pkg/visor/visorconfig/values_linux.go c3-vis-core
package visorconfig

import (
	"os"
	"os/user"
	"time"

	"github.com/google/uuid"
	"github.com/jaypipes/ghw"
	"github.com/zcalusic/sysinfo"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/skyenv"
)

// UserConfig contains installation paths for running skywire as the user
func UserConfig() skyenv.PkgConfig {
	usrConfig := skyenv.PkgConfig{
		LauncherBinPath: "/opt/skywire/apps",
		LocalPath:       HomePath() + "/.skywire/local",
		DbPath:          HomePath() + "/.skywire/users.db",
		EnableAuth:      true,
	}
	return usrConfig
}

// Survey system hardware survey struct
type Survey struct {
	Timestamp      time.Time       `json:"timestamp"`
	PubKey         cipher.PubKey   `json:"public_key,omitempty"`
	SkycoinAddress string          `json:"skycoin_address,omitempty"`
	GOOS           string          `json:"go_os,omitempty"`
	GOARCH         string          `json:"go_arch,omitempty"`
	SYSINFO        sysinfo.SysInfo `json:"zcalusic_sysinfo,omitempty"`
	IPAddr         string          `json:"ip_address,omitempty"`
	// IPProof is the dmsg server's signed answer that IPAddr came from.
	IPProof        *dmsg.IPProof    `json:"ip_proof,omitempty"`
	Disks          *ghw.BlockInfo   `json:"ghw_blockinfo,omitempty"`
	Product        *ghw.ProductInfo `json:"ghw_productinfo,omitempty"`
	Memory         *ghw.MemoryInfo  `json:"ghw_memoryinfo,omitempty"`
	UUID           uuid.UUID        `json:"uuid,omitempty"`
	SkywireVersion string           `json:"skywire_version,omitempty"`
	ServicesURLs   Services         `json:"services,omitempty"`
	DmsgServers    []string         `json:"dmsg_servers,omitempty"`
	// Container names the container the visor runs in, and BootID is the
	// host kernel's boot id, which containers on one host share.
	Container string `json:"container,omitempty"`
	BootID    string `json:"boot_id,omitempty"`
}

// RunningAsRoot checks euid first, since on static builds with no passwd entry user.Current()
// returns nil and every command panicked in init().
func RunningAsRoot() bool {
	if os.Geteuid() == 0 {
		return true
	}
	// Non-zero euid: still honor a username match for the rare setup where
	// "root" is a non-zero uid, but guard the nil user.
	if u, err := user.Current(); err == nil && u != nil {
		return u.Username == "root"
	}
	return false
}
