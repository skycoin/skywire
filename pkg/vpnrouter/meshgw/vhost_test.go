// Package meshgw pkg/vpnrouter/meshgw/vhost_test.go c3-app-vpn
package meshgw

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"io"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/skynetca"
	"github.com/skycoin/skywire/pkg/skynetweb"
)

// A site named in front of a contact reaches the peer under the site's own
// name, since the peer does not know the contact.
func TestContactSiteHost(t *testing.T) {
	pk, _ := cipher.GenerateKeyPair()
	dial := func(context.Context, string, cipher.PubKey, uint16, []skynetweb.RouteLabel) (net.Conn, error) {
		client, server := net.Pipe()
		go func() {
			defer server.Close() //nolint:errcheck
			req, err := http.ReadRequest(bufio.NewReader(server))
			if err != nil {
				return
			}
			resp := http.Response{StatusCode: http.StatusOK, ProtoMajor: 1, ProtoMinor: 1, Header: http.Header{"Seen-Host": {req.Host}}}
			_ = resp.Write(server) //nolint:errcheck
		}()
		return client, nil
	}
	g, err := New(dial, "100.64.0.0/16", nil, nil)
	require.NoError(t, err)
	g.SetNames(func(label string) (cipher.PubKey, map[string]uint16, bool) {
		return pk, nil, label == "friend"
	})
	ca, caKey, err := skynetca.GenerateCA(skynetca.CAOptions{})
	require.NoError(t, err)
	g.EnableTLSMITM(skynetca.NewMinter(ca, caKey, skynetca.LeafOptions{}), 443)
	roots := x509.NewCertPool()
	roots.AddCert(ca)

	seenHost := func(host string, port uint16) string {
		ip, err := g.Resolve("skynet", host)
		require.NoError(t, err)
		client, gw := net.Pipe()
		defer client.Close() //nolint:errcheck
		require.NoError(t, client.SetDeadline(time.Now().Add(10*time.Second)))
		go g.Bridge(context.Background(), gw, ip, port)
		var conn io.ReadWriter = client
		if port == 443 {
			conn = tls.Client(client, &tls.Config{ServerName: host, RootCAs: roots, MinVersion: tls.VersionTLS12})
		}
		req, err := http.NewRequest(http.MethodGet, "http://"+host+"/", nil)
		require.NoError(t, err)
		require.NoError(t, req.Write(conn))
		resp, err := http.ReadResponse(bufio.NewReader(conn), req)
		require.NoError(t, err)
		return resp.Header.Get("Seen-Host")
	}

	label := pk.DNSLabel()
	require.Equal(t, "blog", seenHost("blog.friend.skynet", 80))
	require.Equal(t, "blog.example.com", seenHost("blog.example.com.friend.skynet", 80))
	require.Equal(t, "blog", seenHost("blog.friend.skynet", 443))
	// The bare name, a name with the key in it and other ports are not touched.
	require.Equal(t, "friend.skynet", seenHost("friend.skynet", 80))
	require.Equal(t, "blog."+label+".skynet", seenHost("blog."+label+".skynet", 80))
	require.Equal(t, "blog.friend.skynet", seenHost("blog.friend.skynet", 8080))
}
