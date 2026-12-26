package visor

import (
	"net"
	"testing"

	"github.com/skycoin/skywire/pkg/cipher"
)

// TestSelfDialAsStampsPK verifies SelfDialAs makes RemoteAddr "<pk>:<port>", as the
// landing-page whitelist expects.
func TestSelfDialAsStampsPK(t *testing.T) {
	pk, _ := cipher.GenerateKeyPair()
	reg := NewServiceRegistry()

	gotAddr := make(chan net.Addr, 1)
	reg.Register(80, "test", func(conn net.Conn) {
		gotAddr <- conn.RemoteAddr()
		_ = conn.Close() //nolint:errcheck
	})

	cli, err := reg.SelfDialAs(80, pk)
	if err != nil {
		t.Fatalf("SelfDialAs: %v", err)
	}
	defer cli.Close() //nolint:errcheck

	addr := <-gotAddr
	host, _, err := net.SplitHostPort(addr.String())
	if err != nil {
		t.Fatalf("server-end RemoteAddr %q not host:port: %v", addr.String(), err)
	}
	if host != pk.Hex() {
		t.Errorf("stamped host = %q, want visor PK %q", host, pk.Hex())
	}
}

// TestSelfDialAnonymous confirms plain SelfDial reports no PK host.
func TestSelfDialAnonymous(t *testing.T) {
	reg := NewServiceRegistry()
	gotAddr := make(chan net.Addr, 1)
	reg.Register(80, "test", func(conn net.Conn) {
		gotAddr <- conn.RemoteAddr()
		_ = conn.Close() //nolint:errcheck
	})

	cli, err := reg.SelfDial(80)
	if err != nil {
		t.Fatalf("SelfDial: %v", err)
	}
	defer cli.Close() //nolint:errcheck

	addr := <-gotAddr
	var pk cipher.PubKey
	if host, _, err := net.SplitHostPort(addr.String()); err == nil {
		if perr := pk.Set(host); perr == nil {
			t.Errorf("plain SelfDial RemoteAddr %q parsed as a PK; expected address-less pipe", addr.String())
		}
	}
}
