//go:build android

// Package vpn pkg/vpn/tun_device_android.go c3-app-vpn
package vpn

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"sync"
	"time"

	"golang.org/x/sys/unix"
)

// Android TUN, whose descriptor the app's VpnService passes over an abstract unix socket
// (SCM_RIGHTS), driven by newline-delimited JSON `establish` and `down` requests.

const (
	// androidVPNSocketEnvKey names the env var holding the app's abstract unix socket, so the
	// app owns the name.
	androidVPNSocketEnvKey = "SKYWIRE_ANDROID_VPN_SOCKET"

	// The leading '@' is Go's spelling of Linux's abstract socket namespace
	// (a leading NUL byte) — the namespace Android's LocalServerSocket uses.
	androidVPNSocketDefault = "@com.skycoin.skywire.vpn"

	// androidTUNName is cosmetic, since the system names the interface. It only reaches logs
	// and SetupTUN's ignored ifcName.
	androidTUNName = "tun0"

	// Long enough to survive a busy main thread, short enough that a dead app fails the dial
	// rather than wedging the tunnel.
	androidTUNHandshakeTimeout = 10 * time.Second

	androidTUNOpEstablish = "establish"
	androidTUNOpDown      = "down"
	// androidTUNOpHolds asks whether the interface up is still the asker's.
	androidTUNOpHolds = "holds"

	// androidTUNModeDNS is SkyDNS's own tunnel: it routes only Route, and a
	// full tunnel takes its place.
	androidTUNModeDNS = "dns"
)

var (
	errAndroidTUNNotEstablished = errors.New("TUN is not established: the VPN service has not handed one over")
	errAndroidTUNNoFd           = errors.New("the VPN service acknowledged establish without sending a descriptor")
)

// androidTUNRequest is one control line to the app.
type androidTUNRequest struct {
	Op string `json:"op"`
	// Addr is the interface address in CIDR form and Gateway the server's peer address, sent
	// only so the app can log the pair.
	Addr    string `json:"addr,omitempty"`
	Gateway string `json:"gateway,omitempty"`
	MTU     int    `json:"mtu,omitempty"`
	// DNS is empty unless --dns is set, and the app then uses its own default, or a full tunnel
	// could strand the phone on an unreachable LAN resolver.
	DNS string `json:"dns,omitempty"`
	// Mode is empty for SkyVPN's full tunnel, androidTUNModeDNS for SkyDNS's.
	Mode string `json:"mode,omitempty"`
	// Route is the one CIDR a SkyDNS tunnel carries. A full tunnel carries all.
	Route string `json:"route,omitempty"`
}

// errAndroidTUNRefused is the app saying no, over a channel that works.
type errAndroidTUNRefused struct{ op, reason string }

func (e errAndroidTUNRefused) Error() string {
	return fmt.Sprintf("the VPN service refused %s: %s", e.op, e.reason)
}

// androidTUNReply is the app's answer to one request.
type androidTUNReply struct {
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
	// DNS lists the resolvers of the network the phone is on, outside every
	// tunnel. The app sends it to SkyDNS's own tunnel, which follows it.
	DNS []string `json:"dns,omitempty"`
}

// androidTUN is a TUNDevice whose descriptor comes from the app. It exists before it has
// one, since only SetupTUN knows the address.
type androidTUN struct {
	mu   sync.Mutex
	ctl  *net.UnixConn
	file *os.File
	// params is the request `file` was established with — an identical one
	// is satisfied by the interface already up.
	params androidTUNRequest
	closed bool
	// netDNS is what the app last reported as the phone network's resolvers.
	netDNS []string
}

func newTUNDevice() (TUNDevice, error) {
	return &androidTUN{}, nil
}

// Name implements TUNDevice.
func (t *androidTUN) Name() string { return androidTUNName }

// Read implements TUNDevice, reading one outbound packet from the phone.
func (t *androidTUN) Read(p []byte) (int, error) {
	f, err := t.established()
	if err != nil {
		return 0, err
	}

	return f.Read(p)
}

// Write implements TUNDevice, injecting one inbound packet into the phone.
func (t *androidTUN) Write(p []byte) (int, error) {
	f, err := t.established()
	if err != nil {
		return 0, err
	}

	return f.Write(p)
}

// Close implements TUNDevice. Closing the control channel tells the app the core is gone,
// and with the killswitch on it keeps blocking.
func (t *androidTUN) Close() error {
	t.mu.Lock()
	defer t.mu.Unlock()

	if t.closed {
		return nil
	}
	t.closed = true

	var err error
	if t.file != nil {
		err = t.file.Close()
		t.file, t.params = nil, androidTUNRequest{}
	}
	t.dropCtl()

	return err
}

// establish asks the app for an interface carrying these parameters and takes
// over the descriptor it sends back. This is what SetupTUN does on Android.
func (t *androidTUN) establish(addrCIDR, gateway string, mtu int, dns string) error {
	return t.establishReq(androidTUNRequest{
		Op:      androidTUNOpEstablish,
		Addr:    addrCIDR,
		Gateway: gateway,
		MTU:     mtu,
		DNS:     dns,
	})
}

func (t *androidTUN) establishReq(req androidTUNRequest) error {
	t.mu.Lock()
	defer t.mu.Unlock()

	if t.closed {
		return os.ErrClosed
	}

	// An interface already up with these parameters is left alone, keeping a killswitched
	// reconnect seamless without swapping the descriptor.
	if t.file != nil && t.params == req {
		return nil
	}

	file, err := t.roundTrip(req)
	if err != nil {
		return err
	}

	// Our copy of the interface this one replaces. The app closes its own
	// when it establishes the new one, so nothing is left holding the old.
	if t.file != nil {
		_ = t.file.Close()
	}
	t.file, t.params = file, req

	return nil
}

// down drops the interface so the phone returns to normal networking. It is idempotent, as
// both half-space route deletes and a killswitched stop call it.
func (t *androidTUN) down() error {
	t.mu.Lock()
	defer t.mu.Unlock()

	if t.file == nil {
		return nil
	}

	// Ours first, so a Read still blocked on the old interface unblocks
	// rather than waiting for a packet that will never come.
	mode := t.params.Mode
	_ = t.file.Close()
	t.file, t.params = nil, androidTUNRequest{}

	if t.ctl == nil {
		return nil
	}
	// The mode says which kind of tunnel to drop, so SkyDNS cannot drop SkyVPN's.
	_, err := t.roundTrip(androidTUNRequest{Op: androidTUNOpDown, Mode: mode})

	return err
}

// holds reports whether the interface up is still this one. A full tunnel
// replaces SkyDNS's, and the old descriptor does not always error after that.
func (t *androidTUN) holds() bool {
	t.mu.Lock()
	defer t.mu.Unlock()

	if t.closed || t.file == nil {
		return false
	}
	_, err := t.roundTrip(androidTUNRequest{Op: androidTUNOpHolds})

	return err == nil
}

// forget drops a descriptor whose interface someone else has replaced,
// without telling the app: the interface up now is not this one to drop.
func (t *androidTUN) forget() {
	t.mu.Lock()
	defer t.mu.Unlock()

	if t.file != nil {
		_ = t.file.Close()
		t.file, t.params = nil, androidTUNRequest{}
	}
}

// established returns the live descriptor, or says why there isn't one.
func (t *androidTUN) established() (*os.File, error) {
	t.mu.Lock()
	defer t.mu.Unlock()

	switch {
	case t.closed:
		return nil, os.ErrClosed
	case t.file == nil:
		return nil, errAndroidTUNNotEstablished
	default:
		return t.file, nil
	}
}

// roundTrip sends a request and reads the reply, redialing once if the channel is dead,
// as after an app restart. Call with mu held.
func (t *androidTUN) roundTrip(req androidTUNRequest) (*os.File, error) {
	conn, err := t.dial()
	if err != nil {
		return nil, err
	}

	file, dns, err := requestTUN(conn, req)
	var refused errAndroidTUNRefused
	if err != nil && !errors.As(err, &refused) {
		t.dropCtl()
		conn, dialErr := t.dial()
		if dialErr != nil {
			return nil, fmt.Errorf("%w (redial: %v)", err, dialErr)
		}
		file, dns, err = requestTUN(conn, req)
	}
	if err == nil {
		t.netDNS = dns
	}

	return file, err
}

// networkDNS is the first resolver the app last reported for the phone's
// network, or "" when it reported none.
func (t *androidTUN) networkDNS() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(t.netDNS) == 0 {
		return ""
	}
	return t.netDNS[0]
}

// dial returns the control channel, opening it on first use. Call with mu held.
func (t *androidTUN) dial() (*net.UnixConn, error) {
	if t.ctl != nil {
		return t.ctl, nil
	}

	name := os.Getenv(androidVPNSocketEnvKey)
	if name == "" {
		name = androidVPNSocketDefault
	}

	conn, err := net.DialUnix("unix", nil, &net.UnixAddr{Name: name, Net: "unix"})
	if err != nil {
		return nil, fmt.Errorf("error reaching the VPN service on %s (is it running?): %w", name, err)
	}
	t.ctl = conn

	return conn, nil
}

// dropCtl closes the control channel so the next request redials. Call with
// mu held.
func (t *androidTUN) dropCtl() {
	if t.ctl == nil {
		return
	}
	_ = t.ctl.Close()
	t.ctl = nil
}

// requestTUN writes one control line and reads the reply, which for an
// establish carries the interface's descriptor as ancillary data.
func requestTUN(conn *net.UnixConn, req androidTUNRequest) (*os.File, []string, error) {
	line, err := json.Marshal(req)
	if err != nil {
		return nil, nil, err
	}

	if err := conn.SetDeadline(time.Now().Add(androidTUNHandshakeTimeout)); err != nil {
		return nil, nil, err
	}
	defer func() { _ = conn.SetDeadline(time.Time{}) }()

	if _, err := conn.Write(append(line, '\n')); err != nil {
		return nil, nil, fmt.Errorf("error sending %s to the VPN service: %w", req.Op, err)
	}

	buf := make([]byte, 4096)
	oob := make([]byte, unix.CmsgSpace(4))
	n, oobn, _, _, err := conn.ReadMsgUnix(buf, oob)
	if err != nil {
		return nil, nil, fmt.Errorf("error reading the VPN service's %s reply: %w", req.Op, err)
	}

	var reply androidTUNReply
	if err := json.Unmarshal(bytes.TrimSpace(buf[:n]), &reply); err != nil {
		return nil, nil, fmt.Errorf("malformed %s reply from the VPN service: %w", req.Op, err)
	}
	if !reply.OK {
		return nil, nil, errAndroidTUNRefused{op: req.Op, reason: reply.Error}
	}
	if req.Op != androidTUNOpEstablish {
		return nil, reply.DNS, nil
	}

	file, err := parseTUNFd(oob[:oobn])
	return file, reply.DNS, err
}

// parseTUNFd picks the handed-over descriptor out of the ancillary data.
func parseTUNFd(oob []byte) (*os.File, error) {
	msgs, err := unix.ParseSocketControlMessage(oob)
	if err != nil {
		return nil, fmt.Errorf("error parsing the TUN control message: %w", err)
	}

	for i := range msgs {
		fds, err := unix.ParseUnixRights(&msgs[i])
		if err != nil || len(fds) == 0 {
			continue
		}
		// Exactly one is expected; anything else is a protocol error whose
		// descriptors must not be leaked into this process.
		for _, extra := range fds[1:] {
			_ = unix.Close(extra)
		}

		return tunFile(fds[0])
	}

	return nil, errAndroidTUNNoFd
}

// tunFile wraps the fd non-blocking so the netpoller lets Close unblock a pending Read,
// which would otherwise hang the copy goroutine.
func tunFile(fd int) (*os.File, error) {
	if err := unix.SetNonblock(fd, true); err != nil {
		_ = unix.Close(fd)
		return nil, fmt.Errorf("error putting the TUN descriptor in non-blocking mode: %w", err)
	}

	return os.NewFile(uintptr(fd), androidTUNName), nil
}
