// Package dmsgclient pkg/dmsg/dmsgclient/flags.go c1-net-dmsg
//
// CLI flag wiring (cobra), excluded from TinyGo builds. TinyGo wasm uses StartDmsgSeeded.
package dmsgclient

import (
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/disc"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
)

var (
	// DmsgDiscURL is the dmsg discovery URL
	DmsgDiscURL = dmsg.DiscURL()

	// DmsgDiscAddr is the dmsg discovery dmsg address
	DmsgDiscAddr = dmsg.DiscAddr()

	// DmsgSessions is the default number of sessions i.e. servers to connect to
	DmsgSessions = 2

	// DmsgHTTPPath is the path to the dmsghttp-config.json which overrides embedded defaults
	DmsgHTTPPath string

	// UseDC use dmsg direct client with embedded dmsg server configuration and don't connect to discovery server
	UseDC = false

	// DmsgServerAddr specifies a specific dmsg server to connect through.
	// Format: pk@ip:port (e.g., 02a2d4c3...@45.79.124.73:30082)
	DmsgServerAddr string

	// NoRegister suppresses the dmsg discovery entry of tools that only dial out. It does not
	// affect dialing or resolving. Binaries that accept inbound dials leave it false.
	NoRegister = false

	// DmsgAttach is the local visor relay acceptor to attach to instead of dialing dmsg servers,
	// a unix socket path or "tcp://host:port" on loopback. The tool keeps its own key.
	DmsgAttach string
)

// AttachTarget splits DmsgAttach into network and address. A bare path is a unix socket, and
// the visor serves "tcp://" only when it has an explicit key allowlist.
func AttachTarget(s string) (network, addr string) {
	if rest, ok := strings.CutPrefix(s, "tcp://"); ok {
		return "tcp", rest
	}
	return "unix", strings.TrimPrefix(s, "unix://")
}

// InitFlags sets the command flags for the above variables. Discovery is reached over dmsg
// only, via -A, while -B uses the embedded server set with no discovery.
func InitFlags(cmd *cobra.Command) {
	cmd.Flags().BoolVarP(&UseDC, "direct", "B", UseDC, "use dmsg-direct client & don't connect to DMSG Discovery")
	cmd.Flags().StringVarP(&DmsgDiscAddr, "disc-addr", "A", DmsgDiscAddr, "DMSG Discovery dmsg address")
	cmd.Flags().StringVarP(&DmsgHTTPPath, "dmsgconf", "D", "", "dmsghttp-config path")
	cmd.Flags().IntVarP(&DmsgSessions, "sess", "e", DmsgSessions, "number of DMSG Servers to connect to")
	cmd.Flags().StringVarP(&DmsgServerAddr, "srv", "S", "", "connect via specific dmsg server `pk@ip:port`")
	cmd.Flags().StringVar(&DmsgAttach, "attach", "", "attach to a local visor's dmsg relay `socket` (holds no server sessions, publishes no entry, keeps this key)")
}

// ParseServerAddr parses the --srv flag value into a disc.Entry.
// Format: pk@ip:port
func ParseServerAddr(s string) (*disc.Entry, error) {
	parts := strings.SplitN(s, "@", 2)
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return nil, fmt.Errorf("invalid server address %q, expected pk@ip:port", s)
	}
	var pk cipher.PubKey
	if err := pk.Set(parts[0]); err != nil {
		return nil, fmt.Errorf("invalid server public key: %w", err)
	}
	return &disc.Entry{
		Version: "0.0.1",
		Static:  pk,
		Server:  &disc.Server{Address: parts[1], AvailableSessions: 2048},
	}, nil
}

// InitConfig is used to set command flags for the above variables
func InitConfig() error {
	var err error
	if DmsgHTTPPath != "" {
		dmsg.DmsghttpJSON, err = os.ReadFile(DmsgHTTPPath) //nolint
		if err != nil {
			return err
		}
		err = dmsg.InitConfig()
		if err != nil {
			return err
		}
	}
	return err

}
