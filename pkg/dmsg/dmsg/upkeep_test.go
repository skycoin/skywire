package dmsg

import (
	"context"
	"net"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/disc"
	"github.com/skycoin/skywire/pkg/logging"
)

// failingListener refuses the first accepts as a process without free file
// descriptors does.
type failingListener struct {
	net.Listener
	mu    sync.Mutex
	fails int
}

func (l *failingListener) Accept() (net.Conn, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.fails > 0 {
		l.fails--
		return nil, &net.OpError{Op: "accept", Err: syscall.EMFILE}
	}
	return l.Listener.Accept()
}

func TestServerOutlivesAPassingAcceptError(t *testing.T) {
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	pk, sk := cipher.GenerateKeyPair()
	dc := disc.NewMock(0)
	srv := NewServer(pk, sk, dc, &ServerConfig{MaxSessions: 10, UpdateInterval: DefaultUpdateInterval}, nil)
	srv.SetLogger(logging.MustGetLogger("upkeep-test"))
	served := make(chan error, 1)
	go func() { served <- srv.Serve(&failingListener{Listener: lis, fails: 2}, "") }()
	<-srv.Ready()

	c, err := net.Dial("tcp", lis.Addr().String())
	require.NoError(t, err)
	defer c.Close() //nolint:errcheck
	select {
	case err := <-served:
		t.Fatalf("the server stopped: %v", err)
	case <-time.After(3 * acceptErrorPause):
	}
	require.NoError(t, lis.Close())
	require.Error(t, <-served, "a closed listener still ends Serve")
	require.NoError(t, srv.Close())
}

// TestSharedDialSurvivesTheOtherCaller joins a dial whose caller gives up.
func TestSharedDialSurvivesTheOtherCaller(t *testing.T) {
	ownPK, ownSK := cipher.GenerateKeyPair()
	ce := NewClient(ownPK, ownSK, disc.NewMock(0), &Config{MinSessions: 1})
	defer ce.Close() //nolint:errcheck
	pk, _ := cipher.GenerateKeyPair()
	fl := &sessionDialFlight{done: make(chan struct{}), err: context.Canceled}
	ce.dialFlight = map[cipher.PubKey]*sessionDialFlight{pk: fl}
	entry := &disc.Entry{Static: pk, Server: &disc.Server{Address: "127.0.0.1:1"}}

	result := make(chan error, 1)
	go func() {
		_, err := ce.dialSessionOnce(context.Background(), entry)
		result <- err
	}()
	time.Sleep(20 * time.Millisecond)
	ce.dialFlightMx.Lock()
	delete(ce.dialFlight, pk)
	ce.dialFlightMx.Unlock()
	close(fl.done)
	err := <-result
	require.Error(t, err, "nothing listens there")
	require.NotErrorIs(t, err, context.Canceled, "it has to dial by itself")
}
