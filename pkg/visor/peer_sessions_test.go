package visor

import (
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

// oneConnListener accepts one connection that comes from pk.
type oneConnListener struct {
	conns chan net.Conn
}

func (l oneConnListener) Accept() (net.Conn, error) {
	conn, ok := <-l.conns
	if !ok {
		return nil, net.ErrClosed
	}
	return conn, nil
}
func (oneConnListener) Close() error   { return nil }
func (oneConnListener) Addr() net.Addr { return nil }

type dmsgAddrConn struct {
	net.Conn
	pk cipher.PubKey
}

func (c dmsgAddrConn) RemoteAddr() net.Addr { return dmsg.Addr{PK: c.pk} }

func TestRemoteControlEndsWithKey(t *testing.T) {
	for name, remove := range map[string]func(*Visor, cipher.PubKey){
		"hypervisor removed": func(v *Visor, pk cipher.PubKey) { v.dropPeerTrust(pk) },
		"vouching hypervisor removed": func(v *Visor, pk cipher.PubKey) {
			hvPK, _ := cipher.GenerateKeyPair()
			v.vouchedKeysAdd(hvPK, []cipher.PubKey{pk})
			v.dropPeerTrust(hvPK)
		},
	} {
		t.Run(name, func(t *testing.T) {
			pk, _ := cipher.GenerateKeyPair()
			v := keyLimitsVisor(t, nil, nil)
			require.NoError(t, v.peerWhitelist.Add(pk))
			lis := oneConnListener{conns: make(chan net.Conn, 1)}
			auth := &authorizedDmsgListener{Listener: lis, whitelist: v.managerWhitelist(), sessions: &v.peerSessions, log: logging.MustGetLogger("test")}
			here, peer := net.Pipe()
			lis.conns <- dmsgAddrConn{Conn: here, pk: pk}
			conn, err := auth.Accept()
			require.NoError(t, err)
			require.NoError(t, peer.SetReadDeadline(time.Now().Add(5*time.Second)))
			remove(v, pk)
			_, err = peer.Read(make([]byte, 1))
			require.ErrorIs(t, err, io.EOF)
			require.NoError(t, conn.Close())
			require.Zero(t, v.peerSessions.End(pk), "a closed connection is forgotten")
		})
	}
}

func TestWebTerminalEndsWhenKeyIsLimited(t *testing.T) {
	pk, _ := cipher.GenerateKeyPair()
	v := keyLimitsVisor(t, nil, []cipher.PubKey{pk})
	v.ptyWhitelist = v.peerWhitelist
	started, ended := make(chan struct{}), make(chan struct{})
	handler := v.peerSessionHandler(http.HandlerFunc(func(_ http.ResponseWriter, req *http.Request) {
		close(started)
		<-req.Context().Done()
		close(ended)
	}))
	req := httptest.NewRequest(http.MethodGet, "/pty", nil)
	req.RemoteAddr = pk.Hex() + ":80"
	go handler.ServeHTTP(httptest.NewRecorder(), req)
	<-started
	v.conf.Pty.KeyAccess = []visorconfig.PtyKeyAccess{{PK: pk, Root: "/srv"}}
	v.peerSessionsEnd(pk)
	select {
	case <-ended:
	case <-time.After(5 * time.Second):
		t.Fatal("the web terminal stayed open")
	}
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)
	require.Equal(t, http.StatusForbidden, w.Code)
}
