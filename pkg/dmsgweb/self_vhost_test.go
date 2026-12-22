// Package dmsgweb pkg/dmsgweb/self_vhost_test.go c3-app-web
package dmsgweb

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
	dmsg "github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/skynetca"
)

// A site of this visor opened through a contact for its own key is asked for
// by the site's name, as it is on another visor.
func TestSOCKS5SelfLoopbackContactSite(t *testing.T) {
	local, _ := cipher.GenerateKeyPair()
	ca, caKey, err := skynetca.GenerateCA(skynetca.CAOptions{})
	require.NoError(t, err)
	port := freePort(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		_ = serveSOCKS5Direct(ctx, logging.MustGetLogger("test"), &dmsg.Client{}, Config{ //nolint:errcheck
			DomainSuffix:    ".dmsg",
			ProxyPort:       uint(port), //nolint:gosec
			TLSMITM:         true,
			TLSPort:         443,
			TLSUpstreamPort: 80,
			LeafMinter:      skynetca.NewMinter(ca, caKey, skynetca.LeafOptions{}),
			LocalPK:         local,
			SelfLoopback:    true,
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
	proxyAddr := fmt.Sprintf("127.0.0.1:%d", port)
	waitForListen(t, proxyAddr)
	dialer, err := proxy.SOCKS5("tcp", proxyAddr, nil, proxy.Direct)
	require.NoError(t, err)
	roots := x509.NewCertPool()
	roots.AddCert(ca)
	client := http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{
		Dial:            dialer.Dial, //nolint:staticcheck
		TLSClientConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12},
	}}
	for url, want := range map[string]string{
		"http://blog.myself.dmsg/":         "blog",
		"https://blog.myself.dmsg/":        "blog",
		"http://myself.dmsg/":              "myself.dmsg",
		"https://myself.dmsg/":             "myself.dmsg",
		"http://" + local.Hex() + ".dmsg/": local.Hex() + ".dmsg",
	} {
		resp, err := client.Get(url)
		require.NoError(t, err, url)
		require.NoError(t, resp.Body.Close())
		require.Equal(t, want, resp.Header.Get("Seen-Host"), url)
	}
}
