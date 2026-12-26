package call

import (
	"net"
	"testing"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
)

// namedConn is a connection whose carrier authenticated the peer.
type namedConn struct {
	net.Conn
	pk cipher.PubKey
}

func (c namedConn) RemotePK() cipher.PubKey { return c.pk }

func TestInviteUnderAnotherKeyRefused(t *testing.T) {
	local, _ := cipher.GenerateKeyPair()
	caller, _ := cipher.GenerateKeyPair()
	contact, _ := cipher.GenerateKeyPair()
	for name, viaConfig := range map[string]bool{"conn names the peer": false, "visor names the peer": true} {
		for _, claimed := range []cipher.PubKey{contact, caller} {
			rang := make(chan Sig, 1)
			cfg := Config{LocalPK: local, ManualAnswer: true, Ring: func(inv Sig) { rang <- inv }}
			here, there := net.Pipe()
			var conn net.Conn = namedConn{Conn: here, pk: caller}
			if viaConfig {
				conn = here
				cfg.ConnPeer = func(net.Conn) (cipher.PubKey, bool) { return caller, true }
			}
			m := NewManager(cfg)
			go m.handleInvite(Sig{Type: SigInvite, CallID: "c", FromPK: claimed}, conn)
			if claimed == caller {
				select {
				case <-rang:
				case <-time.After(5 * time.Second):
					t.Errorf("%s: an honest call did not ring", name)
				}
			} else {
				_ = there.SetReadDeadline(time.Now().Add(5 * time.Second)) //nolint:errcheck
				if sig, err := readSig(there); err != nil || sig.Type != SigDecline {
					t.Errorf("%s: got %q, %v, want a decline", name, sig.Type, err)
				}
				if len(rang) != 0 {
					t.Errorf("%s: a call under another key rang", name)
				}
			}
			_ = there.Close() //nolint:errcheck
		}
	}
}
