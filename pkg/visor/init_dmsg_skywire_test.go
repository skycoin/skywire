// Package visor pkg/visor/init_dmsg_skywire_test.go c3-vis-core — pins the
// Tests that the PK extractor refuses foreign conns and that the dialer chain is
// skywire-first.
package visor

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/skycoin/skywire/pkg/app/appnet"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/pty"
	"github.com/skycoin/skywire/pkg/routing"
	"github.com/skycoin/skywire/pkg/skynet"
)

// blockingStreamDialer dials nothing until its ctx ends.
type blockingStreamDialer struct{}

func (blockingStreamDialer) DialStream(ctx context.Context, _ cipher.PubKey, _ uint16) (net.Conn, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

func TestSkynetWaitDialer_GivesUpAfterWait(t *testing.T) {
	d := skynetWaitDialer{dialer: blockingStreamDialer{}, wait: 50 * time.Millisecond}
	start := time.Now()
	conn, err := d.DialStream(context.Background(), cipher.PubKey{}, 22)
	if err == nil {
		_ = conn.Close() //nolint:errcheck
		t.Fatal("DialStream succeeded on a dialer that never connects")
	}
	if took := time.Since(start); took > 2*time.Second {
		t.Errorf("DialStream took %s, want about the 50ms wait", took)
	}
}

// fakeAppnetConn returns an appnet.Addr from RemoteAddr, as SkywireConn does.
type fakeAppnetConn struct {
	net.Conn
	addr appnet.Addr
}

func (f *fakeAppnetConn) RemoteAddr() net.Addr { return f.addr }

// fakeOtherConn returns a non-appnet.Addr, which the extractor must reject.
type fakeOtherConn struct {
	net.Conn
}

func (fakeOtherConn) RemoteAddr() net.Addr {
	return &net.TCPAddr{IP: net.ParseIP("127.0.0.1"), Port: 22}
}

func TestSkywireConnPK_ExtractsFromAppnetAddr(t *testing.T) {
	pk, _ := cipher.GenerateKeyPair()
	conn := &fakeAppnetConn{addr: appnet.Addr{
		Net:    appnet.TypeSkynet,
		PubKey: pk,
		Port:   routing.Port(22),
	}}
	got, ok := skywireConnPK(conn)
	if !ok {
		t.Fatal("extractor returned ok=false on a valid appnet.Addr conn")
	}
	if got != pk {
		t.Errorf("extractor pk = %s, want %s", got, pk)
	}
}

func TestSkywireConnPK_RejectsNonAppnetConn(t *testing.T) {
	// A foreign conn must fail extraction and never reach the whitelist with a zero PK.
	got, ok := skywireConnPK(fakeOtherConn{})
	if ok {
		t.Errorf("extractor accepted non-appnet.Addr conn: got pk=%s", got)
	}
}

func TestBuildDmsgptyDialer_SkywireFirstDmsgFallback(t *testing.T) {
	// skywire must be tried before dmsg, or calls silently regress to dmsg only.
	chain, ok := buildDmsgptyDialer(nil, nil).(pty.MultiDialer)
	if !ok {
		t.Fatalf("buildDmsgptyDialer: got %T, want pty.MultiDialer", chain)
	}
	if len(chain) != 2 {
		t.Fatalf("chain length = %d, want 2 (skywire + dmsg)", len(chain))
	}
	first, ok := chain[0].(skynetWaitDialer)
	if !ok {
		t.Fatalf("chain[0] = %T, want skynetWaitDialer", chain[0])
	}
	if _, ok := first.dialer.(skywireDialer); !ok {
		t.Errorf("chain[0].dialer = %T, want skywireDialer (transport-aware must come first)", first.dialer)
	}
	if first.wait != skynet.DefaultSkynetWait {
		t.Errorf("chain[0].wait = %s, want %s", first.wait, skynet.DefaultSkynetWait)
	}
	// The dmsg adapter's type is unexported, so only check it is there.
	if chain[1] == nil {
		t.Error("chain[1] is nil; dmsg fallback missing")
	}
}

// Compile-time confirmation the extractor matches pty.PKExtractor.
// Catches signature drift if either side changes shape.
var _ pty.PKExtractor = skywireConnPK

// A direct transport attempt that never ends must leave the skynet route dial
// most of the dial's time.
func TestSkywireDialer_DirectAttemptLeavesRouteTime(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	var routeLeft time.Duration
	d := skywireDialer{ensureTransport: func(ctx context.Context, _ cipher.PubKey) error {
		<-ctx.Done()
		return ctx.Err()
	}}
	tpCtx, tpCancel := ensureTransportContext(ctx)
	_ = d.ensureTransport(tpCtx, cipher.PubKey{}) //nolint:errcheck
	tpCancel()
	if deadline, ok := ctx.Deadline(); ok {
		routeLeft = time.Until(deadline)
	}
	if ctx.Err() != nil || routeLeft < 150*time.Millisecond {
		t.Fatalf("route dial left %v of 300ms, want at least 150ms", routeLeft)
	}
}

func TestEnsureTransportContext_NoDeadlineKeepsCallerBound(t *testing.T) {
	ctx, cancel := ensureTransportContext(context.Background())
	defer cancel()
	if _, ok := ctx.Deadline(); ok {
		t.Fatal("a dial without a deadline got one for its direct attempt")
	}
}
