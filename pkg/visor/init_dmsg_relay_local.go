// Package visor pkg/visor/init_dmsg_relay_local.go c3-vis-core
// The local dmsg relay for processes that must keep their own key. Access is gated by the
// socket's 0600 mode or allowed_keys, see dmsg.DmsgLocalRelayConfig.
package visor

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/dmsg/dmsgc/spec"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/skyenv"
	"github.com/skycoin/skywire/pkg/util/osutil"
)

const (
	// defaultLocalRelaySocketName is the relay socket under local_path when
	// dmsg.local_relay.socket is unset.
	defaultLocalRelaySocketName = "dmsg_relay.sock"

	// defaultLocalRelaySocketMode is owner only, because the mode is the access gate.
	defaultLocalRelaySocketMode os.FileMode = 0600

	// localRelaySocketDirMode closes the window between bind and chmod, but only for a
	// directory the visor creates. See warnIfLocalRelayDirPermissive.
	localRelaySocketDirMode os.FileMode = 0700

	// maxUnixSocketPath is the shortest sun_path limit on supported platforms, without the
	// NUL, used to explain a bare EINVAL.
	maxUnixSocketPath = 103
)

// initLocalDmsgRelay binds and serves the local relay. Bind errors are logged loudly and
// skipped, not fatal to startup.
func (v *Visor) initLocalDmsgRelay(ctx context.Context, dmsgC *dmsg.Client) {
	// The relay serves dmsg clients running beside the visor on its host, and a
	// browser tab has none. Its unix socket also leaves no file there to chmod.
	if runtime.GOOS == "js" || v.conf == nil || v.conf.Dmsg == nil {
		return
	}
	// No local_relay block means the default unix socket. See DmsgLocalRelayConfig.Enabled.
	conf := v.conf.Dmsg.LocalRelay
	if conf == nil {
		conf = &spec.DmsgLocalRelayConfig{}
	}
	if conf.Enabled != nil && !*conf.Enabled {
		return
	}
	log := v.MasterLogger().PackageLogger("dmsg_relay_local")

	allow, err := localRelayAllow(conf, v.conf.PK)
	if err != nil {
		log.WithError(err).Error("dmsg local relay disabled")
		return
	}

	if sock := localRelaySocketPath(conf, v.conf.LocalPath); sock != "" {
		if lis, err := listenLocalRelaySocket(sock, conf.SocketMode, log); err != nil {
			log.WithError(err).WithField("socket", sock).Error("dmsg local relay: unix listener failed")
		} else {
			log.WithField("socket", sock).WithField("allowed_keys", len(conf.AllowedKeys)).
				Info("dmsg local relay listening")
			v.serveLocalRelay(ctx, dmsgC, lis, allow, log)
		}
	}

	if conf.TCPAddress != "" {
		if err := checkLocalRelayTCP(conf); err != nil {
			log.WithError(err).WithField("tcp_address", conf.TCPAddress).
				Error("dmsg local relay: loopback listener refused")
		} else if lis, err := net.Listen("tcp", conf.TCPAddress); err != nil {
			log.WithError(err).WithField("tcp_address", conf.TCPAddress).
				Error("dmsg local relay: loopback listener failed")
		} else {
			log.WithField("tcp_address", conf.TCPAddress).WithField("allowed_keys", len(conf.AllowedKeys)).
				Info("dmsg local relay listening")
			v.serveLocalRelay(ctx, dmsgC, lis, allow, log)
		}
	}
}

// serveLocalRelay runs one acceptor and also closes it on the close stack, so a bound
// socket is not left for the next start.
func (v *Visor) serveLocalRelay(ctx context.Context, dmsgC *dmsg.Client, lis net.Listener, allow func(cipher.PubKey) bool, log *logging.Logger) {
	go func() {
		if err := dmsgC.ServeLocalRelay(ctx, lis, skyenv.DmsgRelayPort, allow); err != nil {
			log.WithError(err).Warn("dmsg local relay acceptor stopped")
		}
	}()
	v.pushCloseStack("dmsg_relay_local", func() error {
		return lis.Close()
	})
}

// localRelaySocketPath returns the configured or default socket path, or "" when set to
// "-" for loopback only.
func localRelaySocketPath(conf *spec.DmsgLocalRelayConfig, localPath string) string {
	switch conf.Socket {
	case "-":
		return ""
	case "":
		if localPath == "" {
			localPath = skyenv.LocalPath
		}
		return filepath.Join(localPath, defaultLocalRelaySocketName)
	default:
		return conf.Socket
	}
}

// listenLocalRelaySocket binds the socket with the configured mode, first unlinking a
// stale one left by a killed visor.
func listenLocalRelaySocket(path string, mode string, log *logging.Logger) (net.Listener, error) {
	fileMode, err := parseSocketMode(mode)
	if err != nil {
		return nil, err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, localRelaySocketDirMode); err != nil {
		return nil, fmt.Errorf("failed to prepare directory for dmsg local relay socket: %w", err)
	}
	// MkdirAll keeps an existing parent's mode, so check it. This only warns, as the socket
	// is 0600 and the operator may want it relaxed.
	warnIfLocalRelayDirPermissive(dir, log)
	if err := osutil.UnlinkSocketFiles(path); err != nil {
		return nil, fmt.Errorf("failed to unlink stale dmsg local relay socket: %w", err)
	}
	lis, err := net.Listen("unix", path)
	if err != nil {
		// A too long socket path fails with a bare EINVAL, so say what is wrong.
		if len(path) >= maxUnixSocketPath {
			return nil, fmt.Errorf("failed to bind dmsg local relay socket (path is %d bytes; unix sockets allow about %d): %w", len(path), maxUnixSocketPath, err)
		}
		return nil, err
	}
	// Chmod after bind. A failure is fatal to the listener, since the mode may be its only
	// access control.
	if err := os.Chmod(path, fileMode); err != nil {
		_ = lis.Close() //nolint:errcheck
		return nil, fmt.Errorf("failed to set dmsg local relay socket mode: %w", err)
	}
	return lis, nil
}

// parseSocketMode parses an octal mode string, since JSON has no octal literal.
// Empty is the default.
func parseSocketMode(mode string) (os.FileMode, error) {
	if mode == "" {
		return defaultLocalRelaySocketMode, nil
	}
	m, err := strconv.ParseUint(mode, 8, 32)
	if err != nil {
		return 0, fmt.Errorf("dmsg.local_relay.socket_mode %q is not an octal file mode: %w", mode, err)
	}
	return os.FileMode(m), nil
}

// checkLocalRelayTCP refuses a non-loopback address or an empty key list, since a TCP
// port does not show who opened it.
func checkLocalRelayTCP(conf *spec.DmsgLocalRelayConfig) error {
	if len(conf.AllowedKeys) == 0 {
		return fmt.Errorf("dmsg.local_relay.tcp_address requires a non-empty allowed_keys: a TCP listener has no filesystem gate")
	}
	host, _, err := net.SplitHostPort(conf.TCPAddress)
	if err != nil {
		return fmt.Errorf("dmsg.local_relay.tcp_address %q is not a host:port: %w", conf.TCPAddress, err)
	}
	if host == "localhost" {
		return nil
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return fmt.Errorf("dmsg.local_relay.tcp_address %q must name a loopback IP (or localhost)", conf.TCPAddress)
	}
	if !ip.IsLoopback() {
		return fmt.Errorf("dmsg.local_relay.tcp_address %q is not a loopback address", conf.TCPAddress)
	}
	return nil
}

// localRelayAllow admits keys after the Noise handshake, by allowed_keys only. The
// visor's own key is refused, since shared keys evict each other.
func localRelayAllow(conf *spec.DmsgLocalRelayConfig, selfPK cipher.PubKey) (func(cipher.PubKey) bool, error) {
	allowed := make(map[cipher.PubKey]struct{}, len(conf.AllowedKeys))
	for _, pk := range conf.AllowedKeys {
		if pk.Null() {
			return nil, fmt.Errorf("dmsg.local_relay.allowed_keys contains a null public key")
		}
		if pk == selfPK {
			return nil, fmt.Errorf("dmsg.local_relay.allowed_keys contains this visor's own key %s", pk)
		}
		allowed[pk] = struct{}{}
	}
	return func(pk cipher.PubKey) bool {
		if pk.Null() || pk == selfPK {
			return false
		}
		if len(allowed) == 0 {
			return true // the listener is the gate; see the package comment
		}
		_, ok := allowed[pk]
		return ok
	}, nil
}

// warnIfLocalRelayDirPermissive logs when group or others can reach the socket's parent
// directory. The socket's 0600 remains the real gate.
func warnIfLocalRelayDirPermissive(dir string, log *logging.Logger) {
	fi, err := os.Stat(dir)
	if err != nil {
		return
	}
	if perm := fi.Mode().Perm(); perm&0o077 != 0 {
		log.WithField("dir", dir).
			WithField("mode", fmt.Sprintf("%#o", perm)).
			Warnf("dmsg local-relay socket directory is reachable by group/other; "+
				"the socket itself is %#o so this is only exposed under a permissive umask, "+
				"but chmod 0700 %s closes it entirely", defaultLocalRelaySocketMode, dir)
	}
}
