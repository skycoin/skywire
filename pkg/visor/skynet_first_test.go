// Package visor pkg/visor/skynet_first_test.go c3-vis-core
package visor

import (
	"context"
	"errors"
	"net"
	"testing"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/skynet"
)

func pipeDial(context.Context, cipher.PubKey, uint16) (net.Conn, error) {
	a, b := net.Pipe()
	_ = b.Close() //nolint:errcheck
	return a, nil
}

func failDial(context.Context, cipher.PubKey, uint16) (net.Conn, error) {
	return nil, errors.New("no route")
}

func TestDialSkynetFirst(t *testing.T) {
	cases := []struct {
		name         string
		skynet, dmsg streamDialerFunc
		want         string
		wantErr      bool
	}{
		{"skynet up", pipeDial, failDial, skynet.TransportSkynet, false},
		{"skynet down", failDial, pipeDial, skynet.TransportDmsg, false},
		{"both down", failDial, failDial, "", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			conn, used, err := dialSkynetFirst(context.Background(), "test", cipher.PubKey{}, 1, tc.skynet, tc.dmsg)
			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v, want error %v", err, tc.wantErr)
			}
			if conn != nil {
				_ = conn.Close() //nolint:errcheck
			}
			if used != tc.want {
				t.Errorf("network = %q, want %q", used, tc.want)
			}
		})
	}
}
