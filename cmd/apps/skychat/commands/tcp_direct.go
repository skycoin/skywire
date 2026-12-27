// Package commands cmd/apps/skychat/commands/tcp_direct.go c4-app-chat
//
// Noise-XK TCP transport for chat frames (#2706), working when dmsg, skynet or the visor fail.
// --tcp-listen accepts, --tcp-peer dials out from behind NAT, and --tcp-whitelist gates.
package commands

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/skycoin/skywire/pkg/app/appnet"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/tcpnoise"
)

// osGetenv passes through to os.Getenv and exists so tests can hook it later.
func osGetenv(k string) string { return os.Getenv(k) }

// readSKFromConfig reads only the "sk" field of a skywire.json style file, and errors if the
// file is missing, not JSON or has no sk.
func readSKFromConfig(path string) (cipher.SecKey, error) {
	var zero cipher.SecKey
	data, err := os.ReadFile(path) //nolint:gosec
	if err != nil {
		return zero, fmt.Errorf("read %s: %w", path, err)
	}
	var conf struct {
		SK string `json:"sk"`
	}
	if err := json.Unmarshal(data, &conf); err != nil {
		return zero, fmt.Errorf("parse %s: %w", path, err)
	}
	if conf.SK == "" {
		return zero, fmt.Errorf("%s has no sk field", path)
	}
	var sk cipher.SecKey
	if err := sk.Set(conf.SK); err != nil {
		return zero, fmt.Errorf("%s sk: %w", path, err)
	}
	return sk, nil
}

// tcpReconnectMin and tcpReconnectMax bound the dial backoff, so an unreachable peer does not
// burn CPU.
const (
	tcpReconnectMin = 1 * time.Second
	tcpReconnectMax = 60 * time.Second
)

// Flag-backed vars for TCP-direct, where zero values mean disabled. They are kept here so this
// file can later move to a shared package (#2706).
var (
	tcpListen     string   // --tcp-listen :PORT  (empty disables)
	tcpPeers      []string // --tcp-peer  tcp://<pk>@host:port  (repeatable)
	tcpWhitelist  string   // --tcp-whitelist <pk>,<pk>  (empty = any authenticated key)
	tcpSKFlag     string   // --sk <hex>  (overrides config / env / ephemeral)
	tcpConfigPath string   // -c / --config <path>  (reads SK from skywire.json)
)

// tcpDirectConn makes RemoteAddr() return an appnet.Addr, which handleConn asserts, so its
// whole frame path is reused.
type tcpDirectConn struct {
	net.Conn // tcpnoise.Conn — passes through LocalAddr/Close/etc
	rPK      cipher.PubKey
}

// RemoteAddr returns the noise-learned PK as an appnet.Addr. Net=TypeTCPDirect shows as the
// network field in SSE events.
func (c *tcpDirectConn) RemoteAddr() net.Addr {
	return appnet.Addr{Net: appnet.TypeTCPDirect, PubKey: c.rPK}
}

// parseTCPPeerSpec parses "tcp://<66-hex-pk>@host:port", returning ErrTCPPeerBadShape with the
// input on a format error.
func parseTCPPeerSpec(spec string) (cipher.PubKey, string, error) {
	const prefix = "tcp://"
	if !strings.HasPrefix(spec, prefix) {
		return cipher.PubKey{}, "", fmt.Errorf("tcp-peer: must start with %q: %s", prefix, spec)
	}
	rest := strings.TrimPrefix(spec, prefix)
	at := strings.IndexByte(rest, '@')
	if at <= 0 || at == len(rest)-1 {
		return cipher.PubKey{}, "", fmt.Errorf("tcp-peer: missing @ separator in %q", spec)
	}
	pkHex := rest[:at]
	addr := rest[at+1:]
	var pk cipher.PubKey
	if err := pk.Set(pkHex); err != nil {
		return cipher.PubKey{}, "", fmt.Errorf("tcp-peer: invalid pk %q: %w", pkHex, err)
	}
	if _, _, err := net.SplitHostPort(addr); err != nil {
		return cipher.PubKey{}, "", fmt.Errorf("tcp-peer: invalid host:port %q: %w", addr, err)
	}
	return pk, addr, nil
}

// runTCPListen accepts noise XK conns on tcpListenAddr until the listener errors or ctx is
// canceled. An empty whitelist accepts any authenticated key.
func runTCPListen(
	ctx context.Context,
	listenAddr string,
	localPK cipher.PubKey,
	localSK cipher.SecKey,
	whitelist map[cipher.PubKey]struct{},
) error {
	lis, err := net.Listen("tcp", listenAddr)
	if err != nil {
		return fmt.Errorf("tcp-listen %s: %w", listenAddr, err)
	}
	appLog("skychat: tcp-direct listening on %s", listenAddr)
	go func() {
		<-ctx.Done()
		_ = lis.Close() //nolint:errcheck
	}()

	for {
		raw, err := lis.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) || ctx.Err() != nil {
				return nil
			}
			appLog("skychat: tcp-direct Accept: %v", err)
			return err
		}
		go acceptTCPConn(raw, localPK, localSK, whitelist)
	}
}

// acceptTCPConn runs the noise handshake, checks the PK against the whitelist, registers the
// conn and starts handleConn.
func acceptTCPConn(
	raw net.Conn,
	localPK cipher.PubKey,
	localSK cipher.SecKey,
	whitelist map[cipher.PubKey]struct{},
) {
	wrapped, rPK, err := tcpnoise.Accept(raw, localPK, localSK)
	if err != nil {
		appLog("skychat: tcp-direct handshake failed from %s: %v", raw.RemoteAddr(), err)
		return
	}
	// An empty whitelist is open to any peer, as is usual in skywire. The handshake still
	// authenticates the PK.
	if len(whitelist) > 0 {
		if _, ok := whitelist[rPK]; !ok {
			appLog("skychat: tcp-direct rejecting %s: not on whitelist", rPK)
			_ = wrapped.Close() //nolint:errcheck
			return
		}
	}

	tdc := &tcpDirectConn{Conn: wrapped, rPK: rPK}
	appLog("skychat: tcp-direct conn accepted from %s", rPK)
	// Serve caches the conn (by its appnet.Addr RemoteAddr) and runs it through
	// the shared DM read loop, exactly as the dmsg/skynet accept path does.
	chatCtrl.Serve(tdc)
}

// runTCPPeerDialers starts one persistent dialer per --tcp-peer and returns at once. Old conns
// are not pre-evicted, since a slow peer may still be live.
func runTCPPeerDialers(
	ctx context.Context,
	peers []string,
	localPK cipher.PubKey,
	localSK cipher.SecKey,
) {
	for _, spec := range peers {
		pk, addr, err := parseTCPPeerSpec(spec)
		if err != nil {
			appLog("skychat: tcp-peer skipping bad spec %q: %v", spec, err)
			continue
		}
		go peerDialLoop(ctx, pk, addr, localPK, localSK)
	}
}

// peerDialLoop dials, serves until disconnect, backs off and repeats. Backoff resets on a
// successful handshake, so a flapping peer recovers quickly.
func peerDialLoop(
	ctx context.Context,
	rPK cipher.PubKey,
	addr string,
	localPK cipher.PubKey,
	localSK cipher.SecKey,
) {
	backoff := tcpReconnectMin
	for {
		if ctx.Err() != nil {
			return
		}
		dialCtx, cancel := context.WithTimeout(ctx, tcpnoise.DialTimeout+tcpnoise.HandshakeTimeout)
		conn, err := tcpnoise.Dial(dialCtx, addr, localPK, localSK, rPK)
		cancel()
		if err != nil {
			appLog("skychat: tcp-peer dial %s@%s failed: %v (backoff %s)", rPK, addr, err, backoff)
			select {
			case <-time.After(backoff):
			case <-ctx.Done():
				return
			}
			backoff *= 2
			if backoff > tcpReconnectMax {
				backoff = tcpReconnectMax
			}
			continue
		}
		// Successful dial — reset backoff so any subsequent disconnect
		// retries quickly before extending the gap.
		backoff = tcpReconnectMin

		tdc := &tcpDirectConn{Conn: conn, rPK: rPK}
		appLog("skychat: tcp-peer connected to %s@%s", rPK, addr)
		// Serve replaces any prior conn for this PK and blocks until disconnect, then we redial.
		chatCtrl.Serve(tdc)
		appLog("skychat: tcp-peer disconnected from %s@%s", rPK, addr)
		// A peer that accepts and hangs up at once is not dialed in a tight loop.
		select {
		case <-time.After(tcpReconnectMin):
		case <-ctx.Done():
			return
		}
	}
}

// resolveTCPIdentity returns the SK and PK from --sk, then DMSGCURL_SK, then -c config. With
// none it fails, as ephemeral keys defeat PK pinning.
func resolveTCPIdentity() (cipher.PubKey, cipher.SecKey, string, error) {
	var zero cipher.SecKey
	if tcpSKFlag != "" {
		var sk cipher.SecKey
		if err := sk.Set(tcpSKFlag); err != nil {
			return cipher.PubKey{}, zero, "", fmt.Errorf("--sk: %w", err)
		}
		pk, err := sk.PubKey()
		if err != nil {
			return cipher.PubKey{}, zero, "", fmt.Errorf("--sk: derive pk: %w", err)
		}
		return pk, sk, "flag", nil
	}
	if env := osGetenv("DMSGCURL_SK"); env != "" {
		var sk cipher.SecKey
		if err := sk.Set(env); err == nil {
			pk, err := sk.PubKey()
			if err == nil {
				return pk, sk, "env", nil
			}
		}
	}
	if tcpConfigPath != "" {
		sk, err := readSKFromConfig(tcpConfigPath)
		if err != nil {
			return cipher.PubKey{}, zero, "", fmt.Errorf("-c %s: %w", tcpConfigPath, err)
		}
		pk, err := sk.PubKey()
		if err != nil {
			return cipher.PubKey{}, zero, "", fmt.Errorf("-c %s: derive pk: %w", tcpConfigPath, err)
		}
		return pk, sk, "config", nil
	}
	return cipher.PubKey{}, zero, "", errors.New(
		"TCP-direct enabled but no identity configured " +
			"(set --sk, DMSGCURL_SK env, or -c /path/to/skywire.json)")
}

// startTCPDirect starts the accept and dial loops, or does nothing with neither flag set. Call
// it after the dmsg and skynet listenLoops, so the conns map exists.
func startTCPDirect(ctx context.Context) error {
	if tcpListen == "" && len(tcpPeers) == 0 {
		return nil
	}
	pk, sk, source, err := resolveTCPIdentity()
	if err != nil {
		return fmt.Errorf("tcp-direct: %w", err)
	}
	appLog("skychat: tcp-direct identity pk=%s (source: %s)", pk, source)

	whitelist := tcpWhitelistSet(tcpWhitelist)
	if tcpListen != "" {
		if len(whitelist) == 0 {
			appLog("skychat: tcp-direct OPEN MODE — --tcp-listen set without --tcp-whitelist; accepting ANY authenticated peer key (set --tcp-whitelist to restrict)")
		}
		go func() {
			if err := runTCPListen(ctx, tcpListen, pk, sk, whitelist); err != nil {
				appLog("skychat: tcp-direct listener exited: %v", err)
			}
		}()
	}
	if len(tcpPeers) > 0 {
		runTCPPeerDialers(ctx, tcpPeers, pk, sk)
	}
	return nil
}

// tcpWhitelistSet builds a PK set from a comma-separated hex list, logging and skipping bad
// entries.
func tcpWhitelistSet(commaSep string) map[cipher.PubKey]struct{} {
	out := make(map[cipher.PubKey]struct{})
	if commaSep == "" {
		return out
	}
	mu := sync.Mutex{}
	for raw := range strings.SplitSeq(commaSep, ",") {
		hex := strings.TrimSpace(raw)
		if hex == "" {
			continue
		}
		var pk cipher.PubKey
		if err := pk.Set(hex); err != nil {
			appLog("skychat: tcp-whitelist skipping invalid pk %q: %v", hex, err)
			continue
		}
		mu.Lock()
		out[pk] = struct{}{}
		mu.Unlock()
	}
	return out
}
