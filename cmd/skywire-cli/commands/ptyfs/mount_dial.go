//go:build !android && !(js && wasm)

// Package cliptyfs cmd/skywire-cli/commands/ptyfs/mount_dial.go c4-vis-cli
//
// The ways to reach the peer, shared by the FUSE mount and the WebDAV drive.
package cliptyfs

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/spf13/cobra"

	internal "github.com/skycoin/skywire/cmd/skywire-cli/cliutil"
	"github.com/skycoin/skywire/deployment"
	"github.com/skycoin/skywire/pkg/cipher"
	dmsg "github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/dmsg/dmsgboot"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/pty"
	"github.com/skycoin/skywire/pkg/skyenv"
)

// Flags of every command that opens a peer's files.
var (
	mountReadOnly   bool
	mountRemoteRoot string
	mountStandalone bool
	mountRemoteUser string
)

func mountDialFlagsAdd(cmd *cobra.Command) {
	cmd.Flags().BoolVar(&mountStandalone, "standalone", false,
		"dmsg-standalone: dial over an ephemeral dmsg client instead of bridging through the local visor (peer must whitelist --sk; default uses the visor)")
	cmd.Flags().BoolVar(&mountReadOnly, "ro", false,
		"mount read-only")
	cmd.Flags().StringVar(&mountRemoteRoot, "remote-root", "/",
		"absolute path on the remote to expose as the mount root")
	cmd.Flags().StringVar(&mountRemoteUser, "remote-user", "",
		"ask the remote to serve the files as this user; the remote allows it only if its pty.key_access lists that user for your key")
}

func mountRemoteUserCheck() error {
	if mountRemoteUser != "" && !pty.RemoteUserNameValid(mountRemoteUser) {
		return fmt.Errorf("ptyfs: --remote-user %q is not a valid user name", mountRemoteUser)
	}
	return nil
}

// mountDial opens a peer's sftp sessions.
type mountDial struct {
	dial    func() (io.ReadWriteCloser, error)
	pk      cipher.PubKey
	display string // names the peer and the way to it
	stop    func()
}

// mountDialResolve picks the way to the peer. transport and target are from
// mountTransportResolve. The caller defers stop.
func mountDialResolve(ctx context.Context, cmd *cobra.Command, transport, target string) (mountDial, error) {
	d := mountDial{stop: func() {}}
	if transport == internal.TransportTCP {
		if mountStandalone {
			return d, fmt.Errorf("ptyfs: --standalone is for the bare-<pk> dmsg path; a <pk>@host:port target is already standalone TCP")
		}
		// --visor-key wins over --no-visor-key. Only direct TCP uses it, since a second dmsg client
		// on the visor's PK collides.
		useVisorKey := ptyfsVisorKey
		if !cmd.Flags().Changed("visor-key") && cmd.Flags().Changed("no-visor-key") {
			useVisorKey = !ptyfsNoVisor
		}
		rPK, addr, err := parsePTYFSDestination(injectDefaultPort(target, ptyfsDefPort))
		if err != nil {
			return d, err
		}
		myPK, mySK := resolvePTYFSIdentity(ptyfsSK, useVisorKey)
		d.pk, d.display = rPK, fmt.Sprintf("%s@%s (tcp)", rPK, addr)
		d.dial = func() (io.ReadWriteCloser, error) {
			return pty.DialSftpTCP(ctx, addr, myPK, mySK, rPK, mountRemoteUser)
		}
		return d, nil
	}
	if mountStandalone && transport == internal.TransportSkynet {
		return d, fmt.Errorf("ptyfs: --standalone dials over dmsg; skynet goes through the local visor")
	}
	rPK, err := parseBarePK(target)
	if err != nil {
		return d, err
	}
	d.pk = rPK
	if !mountStandalone {
		// The local visor dials as itself, so no CLI key needs whitelisting.
		d.display = fmt.Sprintf("%s (via-visor %s)", rPK, transport)
		d.dial = bridgeSftpDial(transport, rPK, mountRemoteUser)
		return d, nil
	}
	// Never use the visor SK here, since a second client on its PK collides in dmsg discovery.
	myPK, mySK := resolvePTYFSIdentity(ptyfsSK, false)
	dmsgC, stop, err := startPTYFSDmsgClient(ctx, myPK, mySK)
	if err != nil {
		return d, err
	}
	d.stop, d.display = stop, fmt.Sprintf("%s (dmsg-standalone)", rPK)
	d.dial = func() (io.ReadWriteCloser, error) {
		return pty.DialSftpDmsg(ctx, dmsgC, rPK, skyenv.DmsgPtyPort, mountRemoteUser)
	}
	return d, nil
}

// parseBarePK parses a bare 66-hex public key target (the via-visor and
// dmsg-standalone forms), with an error that points at the TCP form.
func parseBarePK(target string) (cipher.PubKey, error) {
	var pk cipher.PubKey
	if err := pk.Set(strings.TrimSpace(target)); err != nil {
		return cipher.PubKey{}, fmt.Errorf("ptyfs: target %q must be a bare 66-hex pk (via-visor / --standalone) or <pk>@host:port (tcp): %w", target, err)
	}
	return pk, nil
}

// startPTYFSDmsgClient starts an ephemeral dmsg client, never with the visor's identity,
// which would collide in discovery. The caller defers the stop func.
func startPTYFSDmsgClient(ctx context.Context, pk cipher.PubKey, sk cipher.SecKey) (*dmsg.Client, func(), error) {
	log := logging.MustGetLogger("ptyfs-dmsg")
	// Bootstrap with the embedded prod server set + dmsg-only Entry()
	// fallback. No plain-HTTP egress to dmsg-discovery occurs.
	bootstrap, err := dmsgboot.BootstrapDmsg(ctx, log, pk, sk, dmsg.Prod.DmsgServers,
		"", deployment.Prod.DmsgDiscoveryDmsg, "")
	if err != nil {
		return nil, nil, fmt.Errorf("ptyfs: dmsg bootstrap: %w", err)
	}
	select {
	case <-ctx.Done():
		bootstrap.Close()
		return nil, nil, ctx.Err()
	case <-bootstrap.Client.Ready():
		log.Debug("dmsg client ready")
	case <-time.After(30 * time.Second):
		bootstrap.Close()
		return nil, nil, fmt.Errorf("ptyfs: timeout waiting for dmsg client")
	}
	return bootstrap.Client, bootstrap.Close, nil
}
