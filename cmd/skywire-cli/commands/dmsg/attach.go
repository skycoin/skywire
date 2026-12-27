// Package clidmsg cmd/skywire-cli/commands/dmsg/attach.go c4-vis-cli
//
// `skywire cli dmsg attach` checks a local visor's dmsg relay acceptor, and with --sk
// whether a key is admitted. Without --sk it only reads the hello and mints no key.
package clidmsg

import (
	"context"
	"fmt"
	"path/filepath"
	"time"

	"github.com/spf13/cobra"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/dmsg/dmsgclient"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/skyenv"
)

var (
	// attachSocket is --attach, a unix socket path or "tcp://host:port". startDmsgClient reads
	// it so every standalone subcommand can run attached.
	attachSocket string
	attachDial   string
)

func init() {
	attachCmd.Flags().SortFlags = false
	attachCmd.Flags().VarP(&sk, "sk", "s",
		"secret key to attach with — omit to only probe the acceptor's identity")
	attachCmd.Flags().StringVar(&attachDial, "dial", "",
		"after attaching, dial `<pk>:<port>` over the relay to prove the path end to end")
	attachCmd.Flags().StringVarP(&logLvl, "loglvl", "l", "fatal",
		"[ debug | warn | error | fatal | panic | trace | info ]")
	RootCmd.AddCommand(attachCmd)
}

// defaultAttachSocket is the visor's socket when `dmsg.local_relay.socket` is unset. Keep it
// in step with defaultLocalRelaySocketName in pkg/visor.
func defaultAttachSocket() string {
	return filepath.Join(skyenv.LocalPath, "dmsg_relay.sock")
}

var attachCmd = &cobra.Command{
	Use:   "attach [socket]",
	Short: "Inspect a local visor's dmsg relay acceptor",
	Long: `Inspect a local visor's dmsg relay acceptor.

A process attached to the acceptor holds ONE dmsg session — to the visor, over
this socket — instead of sessions to dmsg servers, publishes no discovery
entry, and keeps its own key. Its streams ride the visor's sessions and
transports.

With no --sk this only reads the acceptor's identity and hangs up. With --sk it
completes the attach, which is what proves the key is admitted: the visor's
allowed_keys check runs after the session handshake has proven the key.

The socket defaults to <local_path>/dmsg_relay.sock. Prefix a "tcp://" address
instead to reach a visor serving the loopback listener.`,
	Args: cobra.MaximumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		target := defaultAttachSocket()
		if len(args) == 1 {
			target = args[0]
		}
		network, addr := dmsgclient.AttachTarget(target)
		log := logging.MustGetLogger("dmsg:attach")
		if lvl, err := logging.LevelFromString(logLvl); err == nil {
			logging.SetLevel(lvl)
		}

		ctx, cancel := context.WithTimeout(cmd.Context(), 30*time.Second)
		defer cancel()

		if sk.Null() {
			relayPK, port, err := dmsgclient.LocalRelayIdentity(ctx, network, addr)
			if err != nil {
				return err
			}
			cmd.Printf("acceptor: %s://%s\nvisor:    %s\nport:     %d\n", network, addr, relayPK, port)
			cmd.Println("pass --sk to complete an attach and confirm the key is admitted")
			return nil
		}

		pk, err := sk.PubKey()
		if err != nil {
			return fmt.Errorf("invalid secret key: %w", err)
		}
		dmsgC, stop, relayPK, err := dmsgclient.StartDmsgLocalRelay(ctx, log, pk, sk, network, addr)
		if err != nil {
			return err
		}
		defer stop()

		cmd.Printf("attached: %s\nvisor:    %s\n", pk, relayPK)
		for _, ses := range dmsgC.AllSessions() {
			cmd.Printf("session:  %s (%s)\n", ses.RemotePK(), ses.Protocol())
		}
		if attachDial == "" {
			return nil
		}
		dst, err := parseAttachDial(attachDial)
		if err != nil {
			return err
		}
		stream, err := dmsgC.DialStream(ctx, dst)
		if err != nil {
			return fmt.Errorf("dial %s over the relay: %w", dst, err)
		}
		defer stream.Close() //nolint:errcheck
		cmd.Printf("dialed:   %s over the relay\n", dst)
		return nil
	},
}

// parseAttachDial parses the --dial "<pk>:<port>" destination.
func parseAttachDial(s string) (dmsg.Addr, error) {
	var addr dmsg.Addr
	host, portStr, err := splitLastColon(s)
	if err != nil {
		return addr, err
	}
	var pk cipher.PubKey
	if err := pk.Set(host); err != nil {
		return addr, fmt.Errorf("--dial %q: %w", s, err)
	}
	var port uint16
	if _, err := fmt.Sscanf(portStr, "%d", &port); err != nil || port == 0 {
		return addr, fmt.Errorf("--dial %q: bad port", s)
	}
	return dmsg.Addr{PK: pk, Port: port}, nil
}

// splitLastColon splits "<pk>:<port>" on its final colon.
func splitLastColon(s string) (string, string, error) {
	for i := len(s) - 1; i >= 0; i-- {
		if s[i] == ':' {
			return s[:i], s[i+1:], nil
		}
	}
	return "", "", fmt.Errorf("%q is not <pk>:<port>", s)
}
