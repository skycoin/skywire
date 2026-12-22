package vpn

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/app/appnet"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/routing"
	"github.com/skycoin/skywire/pkg/skyenv"
	"github.com/skycoin/skywire/pkg/skynet"
)

// Without a resolving proxy, <name>.skynet:<port> was dialed as a router port,
// which only answers for a port that is forwarded over dmsg too.
func TestMeshDialDirectAsksTheForwardingServer(t *testing.T) {
	pk, _ := cipher.GenerateKeyPair()
	var dialed appnet.Addr
	asked := make(chan int, 1)
	dial := func(a appnet.Addr) (net.Conn, error) {
		dialed = a
		client, server := net.Pipe()
		go func() {
			defer server.Close()           //nolint:errcheck
			_, _ = server.Write([]byte{0}) //nolint:errcheck
			var msg skynet.ClientMsg
			if json.NewDecoder(server).Decode(&msg) != nil {
				return
			}
			asked <- msg.Port
			b, _ := json.Marshal(skynet.ServerReply{}) //nolint:errcheck
			_, _ = server.Write(append(b, "hello"...)) //nolint:errcheck
		}()
		return client, nil
	}

	c, err := meshDialDirect(t.Context(), dial, "skynet", pk, 8080)
	require.NoError(t, err)
	defer c.Close() //nolint:errcheck
	require.Equal(t, appnet.Addr{Net: appnet.TypeSkynet, PubKey: pk, Port: routing.Port(skyenv.SkyForwardingServerPort)}, dialed)
	require.Equal(t, 8080, <-asked)
	got, err := io.ReadAll(c)
	require.NoError(t, err)
	require.Equal(t, "hello", string(got), "nothing after the reply is lost")
}

func TestMeshDialDirectDmsgAndTimeout(t *testing.T) {
	pk, _ := cipher.GenerateKeyPair()
	var dialed appnet.Addr
	client, server := net.Pipe()
	defer server.Close() //nolint:errcheck
	dial := func(a appnet.Addr) (net.Conn, error) { dialed = a; return client, nil }

	_, err := meshDialDirect(t.Context(), dial, "dmsg", pk, 8080)
	require.NoError(t, err)
	require.Equal(t, appnet.Addr{Net: appnet.TypeDmsg, PubKey: pk, Port: 8080}, dialed)

	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	_, err = meshDialDirect(ctx, dial, "skynet", pk, 8080)
	require.ErrorIs(t, err, context.DeadlineExceeded, "a silent server does not hang the caller")
}
