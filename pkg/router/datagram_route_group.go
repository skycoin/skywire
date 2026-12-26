// Package router pkg/router/datagram_route_group.go c2-net-routing
//
// DatagramRouteGroup is the lossy net.PacketConn sibling of RouteGroup (#2607). No automatic
// rekey yet, single path, and only QUIC carries datagrams unreliably (RFC 9221).

package router

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/routing"
	"github.com/skycoin/skywire/pkg/transport"
	"github.com/skycoin/skywire/pkg/util/deadline"
)

// Group is the lifecycle interface shared by stream and datagram route groups. Read and
// write methods stay on the concrete types.
type Group interface {
	Close() error
	LocalAddr() net.Addr
	RemoteAddr() net.Addr
	Alive() bool
}

// MaxDatagramPayload is the wire cap from the uint16 size field, AEAD overhead included.
// Apps should use DatagramRouteGroup.MaxPayload().
const MaxDatagramPayload = math.MaxUint16

// ErrPayloadTooBig is returned by WriteTo for a datagram larger than MaxPayload.
var ErrPayloadTooBig = errors.New("datagram-route-group: payload exceeds MaxPayload")

// ErrClosed is returned by ReadFrom / WriteTo after Close.
var ErrClosed = errors.New("datagram-route-group: closed")

// DatagramRouteGroup carries datagrams to a single peer. The router feeds it through Handle,
// and ReadFrom and WriteTo serve the application.
type DatagramRouteGroup struct {
	lastSent                 atomic.Int64
	closeFlag                atomic.Int32 // atomic; 1 once Close has run
	consecutiveWriteFailures atomic.Int32

	mu sync.Mutex

	cfg    *RouteGroupConfig
	logger *logging.Logger
	desc   routing.RouteDescriptor
	rt     routing.Table

	// tps[i] is the transport for fwd[i], the same indexing as RouteGroup.tps.
	tps []*transport.ManagedTransport
	fwd []routing.Rule // forward rules (for writing)
	rvs []routing.Rule // reverse rules (for reading)

	// readCh queues payloads for ReadFrom. It is bounded, and datagrams are dropped and counted
	// when full, as UDP does.
	readCh chan []byte

	readDeadline  deadline.PipeDeadline
	writeDeadline deadline.PipeDeadline

	networkStats *networkStats

	closed chan struct{}
	once   sync.Once

	// inboundDropped counts datagrams dropped because readCh was full.
	inboundDropped atomic.Uint64

	// outCipher seals in WriteTo and inCipher opens in Handle. Nil bypasses the AEAD, which is
	// only for tests.
	outCipher *DatagramCipher
	inCipher  *DatagramCipher

	// aeadAuthFailures counts inbound datagrams that failed authentication, so operators can see
	// an attack.
	aeadAuthFailures atomic.Uint64
}

// NewDatagramRouteGroup builds a group with no rules or transports, which the caller adds
// before registering it. A nil cfg means defaults.
func NewDatagramRouteGroup(cfg *RouteGroupConfig, rt routing.Table, desc routing.RouteDescriptor, mLogger *logging.MasterLogger) *DatagramRouteGroup {
	if cfg == nil {
		cfg = DefaultRouteGroupConfig()
	}
	logger := logging.MustGetLogger(fmt.Sprintf("DatagramRouteGroup %s", desc.String()))
	if mLogger != nil {
		logger = mLogger.PackageLogger(fmt.Sprintf("DatagramRouteGroup %s", desc.String()))
	}
	return &DatagramRouteGroup{
		cfg:           cfg,
		logger:        logger,
		desc:          desc,
		rt:            rt,
		tps:           make([]*transport.ManagedTransport, 0),
		fwd:           make([]routing.Rule, 0),
		rvs:           make([]routing.Rule, 0),
		readCh:        make(chan []byte, cfg.ReadChBufSize),
		readDeadline:  deadline.MakePipeDeadline(),
		writeDeadline: deadline.MakePipeDeadline(),
		networkStats:  newNetworkStats(),
		closed:        make(chan struct{}),
	}
}

// SetCiphers installs the AEAD ciphers. Nil leaves plaintext on the wire, so production must
// set them before any traffic.
func (dg *DatagramRouteGroup) SetCiphers(out, in *DatagramCipher) {
	dg.mu.Lock()
	defer dg.mu.Unlock()
	dg.outCipher = out
	dg.inCipher = in
}

// AddRule adds a forward rule, transport and reverse rule. tps[i] serves fwd[i] and rvs[i]
// is the matching consume rule.
func (dg *DatagramRouteGroup) AddRule(fwd routing.Rule, tp *transport.ManagedTransport, rv routing.Rule) {
	dg.mu.Lock()
	defer dg.mu.Unlock()
	dg.fwd = append(dg.fwd, fwd)
	dg.tps = append(dg.tps, tp)
	dg.rvs = append(dg.rvs, rv)
}

// MaxPayload returns the largest plaintext WriteTo accepts. With AEAD on that is
// MaxDatagramPayload minus 24 bytes, else the raw cap.
func (dg *DatagramRouteGroup) MaxPayload() int {
	dg.mu.Lock()
	defer dg.mu.Unlock()
	if dg.outCipher != nil {
		return dg.outCipher.MaxPlaintext()
	}
	return MaxDatagramPayload
}

// WriteTo sends data as one DatagramPacket on the first available transport. An addr other
// than the group's remote is an error.
func (dg *DatagramRouteGroup) WriteTo(data []byte, addr net.Addr) (int, error) {
	if dg.isClosed() {
		return 0, ErrClosed
	}
	if len(data) > dg.MaxPayload() {
		return 0, ErrPayloadTooBig
	}
	if addr != nil {
		if want := dg.RemoteAddr(); addr.String() != want.String() {
			return 0, fmt.Errorf("datagram-route-group: WriteTo addr %s does not match group remote %s", addr, want)
		}
	}

	dg.mu.Lock()
	if len(dg.fwd) == 0 || len(dg.tps) == 0 {
		dg.mu.Unlock()
		return 0, errors.New("datagram-route-group: no rules / transports configured")
	}
	rule := dg.fwd[0]
	tp := dg.tps[0]
	cipher := dg.outCipher
	dg.mu.Unlock()

	// Wrap in AEAD if configured. Stage 4 will require this; Stage 2
	// unit tests use the bypass path.
	body := data
	if cipher != nil {
		sealed, err := cipher.Seal(uint32(rule.NextRouteID()), data)
		if err != nil {
			return 0, fmt.Errorf("datagram-route-group: seal: %w", err)
		}
		body = sealed
	}

	packet, err := routing.MakeDatagramPacket(rule.NextRouteID(), body)
	if err != nil {
		return 0, err
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	select {
	case <-dg.writeDeadline.Wait():
		return 0, timeoutError{}
	case <-dg.closed:
		return 0, ErrClosed
	default:
	}

	// WriteDatagram uses QUIC datagrams (RFC 9221) and falls back to the reliable stream when
	// there is no datagram channel or the datagram is too large.
	if err := tp.WriteDatagram(ctx, packet); err != nil {
		dg.consecutiveWriteFailures.Add(1)
		return 0, err
	}
	dg.consecutiveWriteFailures.Store(0)
	dg.lastSent.Store(time.Now().UnixNano())
	dg.networkStats.AddBandwidthSent(uint64(packet.Size()))
	return len(data), nil
}

// ReadFrom blocks for the next datagram, the read deadline or Close. A short buffer
// truncates with no error, like net.UDPConn.
func (dg *DatagramRouteGroup) ReadFrom(p []byte) (int, net.Addr, error) {
	select {
	case data := <-dg.readCh:
		n := copy(p, data)
		return n, dg.RemoteAddr(), nil
	case <-dg.readDeadline.Wait():
		return 0, dg.RemoteAddr(), timeoutError{}
	case <-dg.closed:
		return 0, dg.RemoteAddr(), ErrClosed
	}
}

// Handle queues an inbound DatagramPacket, dropping it if readCh is full. It returns
// io.ErrClosedPipe when closed, so the router should de-register the route.
func (dg *DatagramRouteGroup) Handle(packet routing.Packet) error {
	if dg.isClosed() {
		return io.ErrClosedPipe
	}
	if packet.Type() != routing.DatagramPacket {
		return fmt.Errorf("datagram-route-group: Handle received non-datagram %s", packet.Type())
	}
	dg.networkStats.AddBandwidthReceived(uint64(packet.Size()))

	// Resolve the inbound cipher under the mutex — Stage 4 may swap
	// it on rekey concurrent with Handle.
	dg.mu.Lock()
	cipher := dg.inCipher
	dg.mu.Unlock()

	// Auth failures are counted and dropped silently, to give a forger no timing signal.
	var cp []byte
	if cipher != nil {
		pt, err := cipher.Open(uint32(packet.RouteID()), packet.Payload())
		if err != nil {
			dg.aeadAuthFailures.Add(1)
			// Also tally it router-wide, so MuxCounters.aead_failures covers every
			// kind of route group rather than only this one's local counter.
			noteAEADFailure()
			return nil // drop silently
		}
		cp = pt
	} else {
		// Copy the payload, since the read loop may reuse the packet buffer.
		payload := packet.Payload()
		cp = make([]byte, len(payload))
		copy(cp, payload)
	}

	select {
	case dg.readCh <- cp:
		return nil
	case <-dg.closed:
		return io.ErrClosedPipe
	default:
		dg.inboundDropped.Add(1)
		return nil
	}
}

// Close marks the group dead and ends reads and writes with ErrClosed.
// readCh stays open, because a Handle on the packet loop may be sending on it.
func (dg *DatagramRouteGroup) Close() error {
	dg.once.Do(func() {
		dg.closeFlag.Store(1)
		close(dg.closed)
	})
	return nil
}

func (dg *DatagramRouteGroup) isClosed() bool {
	return dg.closeFlag.Load() == 1
}

// LocalAddr returns the RouteDescriptor's destination address, which is this side.
func (dg *DatagramRouteGroup) LocalAddr() net.Addr {
	return dg.desc.Dst()
}

// RemoteAddr returns source address of underlying RouteDescriptor.
func (dg *DatagramRouteGroup) RemoteAddr() net.Addr {
	return dg.desc.Src()
}

// SetDeadline sets both read and write deadlines.
func (dg *DatagramRouteGroup) SetDeadline(t time.Time) error {
	if err := dg.SetReadDeadline(t); err != nil {
		return err
	}
	return dg.SetWriteDeadline(t)
}

// SetReadDeadline sets the read deadline.
func (dg *DatagramRouteGroup) SetReadDeadline(t time.Time) error {
	dg.readDeadline.Set(t)
	return nil
}

// SetWriteDeadline sets the write deadline.
func (dg *DatagramRouteGroup) SetWriteDeadline(t time.Time) error {
	dg.writeDeadline.Set(t)
	return nil
}

// Alive reports whether the group is open and recent writes succeeded.
func (dg *DatagramRouteGroup) Alive() bool {
	if dg.isClosed() {
		return false
	}
	return dg.consecutiveWriteFailures.Load() < maxConsecutiveWriteFailures
}

// InboundDropped returns the number of datagrams dropped due to a full readCh.
func (dg *DatagramRouteGroup) InboundDropped() uint64 {
	return dg.inboundDropped.Load()
}

// AEADAuthFailures returns the count of failed authentications, forged or replayed. A rising
// count suggests forgery or a cipher desync such as a missed rekey.
func (dg *DatagramRouteGroup) AEADAuthFailures() uint64 {
	return dg.aeadAuthFailures.Load()
}

// Compile-time assertion that DatagramRouteGroup satisfies the
// narrow Group interface AND net.PacketConn.
var (
	_ Group          = (*DatagramRouteGroup)(nil)
	_ net.PacketConn = (*DatagramRouteGroup)(nil)
)
