package visor

import (
	"bytes"
	"context"
	"encoding/gob"
	"io"
	"net"
	"os"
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
	"github.com/skycoin/skywire/pkg/visor/visorapi"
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
	_, err = v.ConnectRawTCP("", remotePK, 5009, localPort, false)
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

// TestRawTCPForwardsSavedBeforeSharing checks that a forward an older version saved stays
// shared, and that a new one stays as it was asked for.
func TestRawTCPForwardsSavedBeforeSharing(t *testing.T) {
	remotePK, _ := cipher.GenerateKeyPair()
	path := filepath.Join(t.TempDir(), "raw_tcp_forwards.json")
	old := `[{"network":"skynet","remote_pk":"` + remotePK.Hex() + `","remote_port":80,"local_port":0}]`
	require.NoError(t, os.WriteFile(path, []byte(old), 0o600))
	log := logging.MustGetLogger("raw_tcp_saved_test")
	openedLocalOnly := func() bool {
		saved, err := rawTCPForwardsLoad(path)
		require.NoError(t, err)
		v := &Visor{log: log, rawTCPForwards: saved, initLock: new(sync.RWMutex)}
		require.NoError(t, initRawTCPForwards(context.Background(), v, log))
		defer func() { require.NoError(t, rawTCPForwardsClose()) }()
		forwards, err := v.ListRawTCP()
		require.NoError(t, err)
		require.Len(t, forwards, 1)
		for _, f := range forwards {
			return f.LocalOnly
		}
		return false
	}
	require.False(t, openedLocalOnly())

	for _, localOnly := range []bool{true, false} {
		saved, err := rawTCPForwardsLoad(path)
		require.NoError(t, err)
		require.NoError(t, saved.add(rawTCPForward{Network: "skynet", RemotePK: remotePK, RemotePort: 80, LocalOnly: localOnly}))
		require.Equal(t, localOnly, openedLocalOnly())
	}
}

// TestRawTCPForwardOldVisorRPC checks the answers of and the requests to a visor that does
// not know the sharing fields.
func TestRawTCPForwardOldVisorRPC(t *testing.T) {
	over := func(in, out any) {
		var b bytes.Buffer
		require.NoError(t, gob.NewEncoder(&b).Encode(in))
		require.NoError(t, gob.NewDecoder(&b).Decode(out))
	}
	type oldForward struct {
		Network               string
		LocalPort, RemotePort int
	}
	type oldConnectIn struct {
		Network               string
		RemotePort, LocalPort int
	}
	f := appnet.RawTCPForwardConn{LocalOnly: false}
	over(oldForward{LocalPort: 8080}, &f)
	require.False(t, f.LocalOnly, "a forward of an old visor is shown as shared")
	over(visorapi.ConnectIn{LocalPort: 8080, Shared: true}, &oldConnectIn{})
	var in visorapi.ConnectIn
	over(oldConnectIn{LocalPort: 8080}, &in)
	require.False(t, in.Shared, "an old hypervisor opens a private port")
}
