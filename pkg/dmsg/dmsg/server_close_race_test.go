package dmsg

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"golang.org/x/net/nettest"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/disc"
)

// TestServer_CloseDuringSessionSetup is a regression test for Close hanging in wg.Wait when
// it lands while an inbound session is still being set up.
func TestServer_CloseDuringSessionSetup(t *testing.T) {
	dc := disc.NewMock(0)

	pk, sk := cipher.GenerateKeyPair()
	lis, err := nettest.NewLocalListener("tcp")
	require.NoError(t, err)

	srv := NewServer(pk, sk, dc, &ServerConfig{MaxSessions: 10, UpdateInterval: DefaultUpdateInterval}, nil)

	// closeReturned fires once the concurrent Close() (kicked off from inside the
	// setup window) has fully drained s.wg — the thing that used to deadlock.
	closeReturned := make(chan struct{})
	var once sync.Once
	testHookHandleSessionPreMux = func(s *Server) {
		once.Do(func() {
			// Reproduce the race by closing and letting the guard run its no-op Close before the mux is
			// installed.
			go func() {
				_ = srv.Close() //nolint
				close(closeReturned)
			}()
			<-s.done
			time.Sleep(100 * time.Millisecond)
		})
	}
	defer func() { testHookHandleSessionPreMux = nil }()

	go srv.Serve(lis, "") //nolint:errcheck
	<-srv.Ready()

	// A client dials the server, driving one handleSession through the hook.
	cpk, csk := cipher.GenerateKeyPair()
	cli := NewClient(cpk, csk, dc, &Config{MinSessions: 1})
	go cli.Serve(context.Background()) //nolint:errcheck
	defer cli.Close()                  //nolint:errcheck

	select {
	case <-closeReturned:
	case <-time.After(20 * time.Second):
		t.Fatal("Server.Close() deadlocked: a session mid-setup at shutdown was not guarded")
	}
}
