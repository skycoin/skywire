package visor

import (
	"context"
	"io"
	"net"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/app/appnet"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/routing"
)

// TestRawTCPForwardAfterRestart connects a remote port, restarts the visor and
// uses the local port again, then checks that a disconnect is not undone.
func TestRawTCPForwardAfterRestart(t *testing.T) {
	localPK, _ := cipher.GenerateKeyPair()
	remotePK, _ := cipher.GenerateKeyPair()
	served := make(chan clientMsg, 4)
	networker := skynetPipeNetworker{t: t, local: appnet.Addr{Net: appnet.TypeSkynet, PubKey: localPK, Port: routing.Port(1)}, served: served}
	previous, previousErr := appnet.ResolveNetworker(appnet.TypeSkynet)
	require.NoError(t, appnet.AddNetworker(appnet.TypeSkynet, networker))
	t.Cleanup(func() {
		if previousErr != nil {
			appnet.RemoveNetworker(appnet.TypeSkynet)
			return
		}
		_ = appnet.AddNetworker(appnet.TypeSkynet, previous) //nolint:errcheck
	})
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	localPort := listener.Addr().(*net.TCPAddr).Port
	require.NoError(t, listener.Close())

	path := filepath.Join(t.TempDir(), "raw_tcp_forwards.json")
	log := logging.MustGetLogger("raw_tcp_saved_test")
	start := func() *Visor {
		saved, err := rawTCPForwardsLoad(path)
		require.NoError(t, err)
		v := &Visor{log: log, rawTCPForwards: saved, initLock: new(sync.RWMutex)}
		require.NoError(t, initRawTCPForwards(context.Background(), v, log))
		return v
	}
	asked := func() clientMsg {
		select {
		case msg := <-served:
			return msg
		case <-time.After(5 * time.Second):
			t.Fatal("the remote was not dialed")
			return clientMsg{}
		}
	}

	v := start()
	_, err = v.ConnectRawTCP("", remotePK, 5009, localPort)
	require.NoError(t, err)
	require.Equal(t, 5009, asked().Port)
	require.NoError(t, rawTCPForwardsClose())
	require.Empty(t, appnet.GetAllRawTCPForwardConns())

	v = start()
	t.Cleanup(func() { _ = rawTCPForwardsClose() }) //nolint:errcheck
	forwards, err := v.ListRawTCP()
	require.NoError(t, err)
	require.Len(t, forwards, 1)
	conn, err := net.Dial("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(localPort)))
	require.NoError(t, err)
	require.Equal(t, 5009, asked().Port)
	require.NoError(t, conn.Close())
	_, _ = io.Copy(io.Discard, conn) //nolint:errcheck

	for id, f := range forwards {
		require.Equal(t, localPort, f.LocalPort)
		require.Equal(t, "skynet", f.Network)
		require.NoError(t, v.DisconnectRawTCP(id))
	}
	start()
	require.Empty(t, appnet.GetAllRawTCPForwardConns())
}
