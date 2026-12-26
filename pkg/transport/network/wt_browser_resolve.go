//go:build js && wasm && !tinygo

// Package network pkg/transport/network/wt_browser_resolve.go c2-net-transport
//
// AR-resolved WT dial for the std-Go browser build, so a tab needs no table entry, which
// still wins. TinyGo stays table only.
package network

import (
	"context"
	"fmt"
	"net"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/transport/network/addrresolver"
	types "github.com/skycoin/skywire/pkg/transport/types"
)

// dialResolvedWT dials rPK's AR record from the browser, public endpoints only, v6 first.
// There is no same-NAT handling without STUN.
func (c *wtClient) dialResolvedWT(ctx context.Context, rPK cipher.PubKey) (net.Conn, error) {
	ar, _ := c.ar.(addrresolver.APIClient)
	if ar == nil {
		return nil, ErrWTEntryNotFound
	}
	vd, err := ar.Resolve(ctx, string(types.WT), rPK)
	if err != nil {
		return nil, fmt.Errorf("wt: resolve PK %s: %w", rPK, err)
	}
	if vd.CertHash == "" {
		return nil, ErrWTEntryNotFound
	}
	dialAt := func(hostport string) (net.Conn, error) {
		url := "https://" + hostport + wtPath
		c.log.Debugf("Dialing WT %v @ %s (AR-resolved, browser)", rPK, url)
		c.announceDial(types.WT, hostport)
		return wtDial(ctx, url, vd.CertHash, vd.CertHashNext)
	}
	addrV6 := canonicalAddr(vd.RemoteAddrV6, vd.Port)
	addrV4 := canonicalAddr(vd.RemoteAddr, vd.Port)
	if addrV6 != "" {
		if conn, derr := dialAt(addrV6); derr == nil {
			return conn, nil
		}
		if addrV4 == "" {
			return nil, fmt.Errorf("wt: v6 endpoint %s unreachable", addrV6)
		}
	}
	if addrV4 != "" {
		return dialAt(addrV4)
	}
	return nil, fmt.Errorf("wt: no dialable endpoint for %s", rPK)
}
