package visor

import (
	"context"
	"encoding/gob"
	"errors"
	"fmt"
	"net"
	"sync/atomic"
	"testing"
	"time"

	rpc "github.com/0magnet/gobrpc"
	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	dmsgdisc "github.com/skycoin/skywire/pkg/dmsg/disc"
	"github.com/skycoin/skywire/pkg/logging"
)

func TestShouldUpgradeToSkynet(t *testing.T) {
	var never atomic.Int64
	if shouldUpgradeToSkynet(false, &never) {
		t.Fatal("no direct transport must not trigger an upgrade")
	}
	if !shouldUpgradeToSkynet(true, &never) {
		t.Fatal("a direct transport with no recorded failure must trigger an upgrade")
	}

	var recent atomic.Int64
	recent.Store(time.Now().UnixNano())
	if shouldUpgradeToSkynet(true, &recent) {
		t.Fatal("a skynet failure inside the cooldown must hold the dmsg conn")
	}

	var stale atomic.Int64
	stale.Store(time.Now().Add(-rpcSkynetCooldown - time.Second).UnixNano())
	if !shouldUpgradeToSkynet(true, &stale) {
		t.Fatal("a failure older than the cooldown must allow the upgrade")
	}
}

func TestIsPeerAbsent(t *testing.T) {
	if !isPeerAbsent(dmsgdisc.ErrKeyNotFound) {
		t.Fatal("sentinel not matched")
	}
	if !isPeerAbsent(fmt.Errorf("dial: %w", dmsgdisc.ErrKeyNotFound)) {
		t.Fatal("wrapped sentinel not matched")
	}
	if !isPeerAbsent(errors.New("dmsg: lookup: " + dmsgdisc.ErrKeyNotFound.Error())) {
		t.Fatal("string-wrapped sentinel not matched")
	}
	if isPeerAbsent(errors.New("connection refused")) || isPeerAbsent(nil) {
		t.Fatal("unrelated error or nil treated as absent")
	}
}

func TestDialBackoffs(t *testing.T) {
	if nextDialBackoff(0) != rpcDialInitBackoff {
		t.Fatalf("fresh transient backoff = %v", nextDialBackoff(0))
	}
	d := time.Duration(0)
	for range 20 {
		d = nextDialBackoff(d)
	}
	if d != rpcDialMaxBackoff {
		t.Fatalf("transient backoff did not cap: %v", d)
	}
	want := []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second, 16 * time.Second, 32 * time.Second, time.Minute, time.Minute}
	for i, w := range want {
		if got := absentDialBackoff(i + 1); got != w {
			t.Fatalf("absentDialBackoff(%d) = %v, want %v", i+1, got, w)
		}
	}
}

// waitForRedial honors the deadline with no transport manager and returns
// false as soon as the context ends.
func TestWaitForRedial(t *testing.T) {
	var pk cipher.PubKey
	start := time.Now()
	if !waitForRedial(context.Background(), 20*time.Millisecond, nil, pk) {
		t.Fatal("deadline should report true")
	}
	if time.Since(start) < 20*time.Millisecond {
		t.Fatal("returned before the deadline")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if waitForRedial(ctx, time.Hour, nil, pk) {
		t.Fatal("canceled context should report false")
	}
}

// TestServeRPCClientRedialsPastHungCall is the hypervisor link that stayed
// down for 41 hours. gobrpc's ServeConn waits for every call in flight before
// it returns, so a call that never returned kept the visor from redialing
// after the hypervisor had dropped the conn.
func TestServeRPCClientRedialsPastHungCall(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	callStarted := make(chan struct{}, 1)
	rpcS := rpc.NewServer()
	rpcS.HandleCall("Test.Hang", func(dec *gob.Decoder) (rpc.CallFunc, error) {
		var arg int
		if err := dec.Decode(&arg); err != nil {
			return nil, err
		}
		return func() (any, error) {
			callStarted <- struct{}{}
			<-release
			return 0, nil
		}, nil
	})

	hypervisorEnds := make(chan net.Conn, 4)
	dial := func(context.Context) (net.Conn, rpcTransport, error) {
		visorEnd, hypervisorEnd := net.Pipe()
		hypervisorEnds <- hypervisorEnd
		return visorEnd, transportDmsg, nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var lastSkyFail atomic.Int64
	go serveRPCClientLoop(ctx, logging.MustGetLogger("rpc-client-serve-test"), nil, dial, &lastSkyFail, rpcS, nil, cipher.PubKey{}, nil)

	client := rpc.NewClient(<-hypervisorEnds)
	client.Go("Test.Hang", 1, new(int), nil)
	<-callStarted
	require.NoError(t, client.Close())

	select {
	case <-hypervisorEnds:
	case <-time.After(5 * time.Second):
		t.Fatal("the visor did not redial after the hypervisor closed the conn while a call was in flight")
	}
}

// A hypervisor that restarts leaves discovery for a moment. One the visor was
// serving minutes ago keeps the short pause, so it is back within seconds of
// the hypervisor publishing again. One never served still backs off to a minute.
func TestHypervisorRedialWaitAfterRestart(t *testing.T) {
	absentErr := fmt.Errorf("dial: %w", dmsgdisc.ErrKeyNotFound)

	var wait time.Duration
	var absent int
	for range 20 {
		wait, absent = hypervisorRedialWait(absentErr, true, wait, absent)
		if wait > rpcDialMaxBackoff || absent != 0 {
			t.Fatalf("restarting hypervisor: wait %v absent %d, want at most %v and 0", wait, absent, rpcDialMaxBackoff)
		}
	}

	wait, absent = 0, 0
	for range 20 {
		wait, absent = hypervisorRedialWait(absentErr, false, wait, absent)
	}
	if wait != rpcAbsentMaxBackoff || absent != 20 {
		t.Fatalf("absent hypervisor: wait %v absent %d, want %v and 20", wait, absent, rpcAbsentMaxBackoff)
	}

	now := time.Now()
	if servedRecently(time.Time{}, now) {
		t.Fatal("a hypervisor never served is not restarting")
	}
	if !servedRecently(now.Add(-time.Minute), now) {
		t.Fatal("a conn that ended a minute ago means the hypervisor is restarting")
	}
	if servedRecently(now.Add(-rpcRestartWindow), now) {
		t.Fatal("past the window the hypervisor counts as gone")
	}
}
