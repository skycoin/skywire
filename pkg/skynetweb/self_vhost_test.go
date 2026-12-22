// Package skynetweb pkg/skynetweb/self_vhost_test.go c3-app-skynet
package skynetweb

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"golang.org/x/net/proxy"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/skynetca"
)

// A site of this visor opened through a contact for its own key is asked for
// by the site's name, as it is on another visor.
func TestSOCKS5_SelfLoopbackContactSite(t *testing.T) {
	var local cipher.PubKey
	require.NoError(t, local.Set(testPK))
	ca, caKey, err := skynetca.GenerateCA(skynetca.CAOptions{})
	require.NoError(t, err)
	proxyPort := pickFreePort(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		_ = Run(ctx, logging.MustGetLogger("skynetweb-test"), fakeDialer{}, Config{ //nolint:errcheck,gosec
			ProxyPort:    proxyPort,
			TLSMITM:      true,
			LeafMinter:   skynetca.NewMinter(ca, caKey, skynetca.LeafOptions{}),
			LocalPK:      local,
			SelfLoopback: true,
			SelfDial: func(uint16) (net.Conn, error) {
				client, server := net.Pipe()
				go func() {
					defer server.Close() //nolint:errcheck
					req, rerr := http.ReadRequest(bufio.NewReader(server))
					if rerr != nil {
						return
					}
					resp := http.Response{StatusCode: http.StatusOK, ProtoMajor: 1, ProtoMinor: 1, Header: http.Header{"Seen-Host": {req.Host}}}
					_ = resp.Write(server) //nolint:errcheck
				}()
				return client, nil
			},
			Names: func(label string) (cipher.PubKey, map[string]uint16, bool) {
				return local, nil, label == "myself"
			},
		})
	}()
	require.NoError(t, waitForListener(proxyPort))
	dialer, err := proxy.SOCKS5("tcp", fmt.Sprintf("127.0.0.1:%d", proxyPort), nil, proxy.Direct)
	require.NoError(t, err)
	roots := x509.NewCertPool()
	roots.AddCert(ca)
	client := http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{
		Dial:            dialer.Dial, //nolint:staticcheck
		TLSClientConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12},
	}}
	for url, want := range map[string]string{
		"http://blog.myself.skynet/":          "blog",
		"https://blog.myself.skynet/":         "blog",
		"http://blog." + testPK + ".skynet/":  "blog",
		"http://myself.skynet/":               "myself.skynet",
		"https://myself.skynet/":              "myself.skynet",
		"http://" + testPK + ".skynet/health": testPK + ".skynet",
	} {
		resp, err := client.Get(url)
		require.NoError(t, err, url)
		require.NoError(t, resp.Body.Close())
		require.Equal(t, want, resp.Header.Get("Seen-Host"), url)
	}
}
