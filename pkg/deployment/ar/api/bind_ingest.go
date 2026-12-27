// Package api pkg/deployment/ar/api/bind_ingest.go c3-net-discovery
//
// AR bind over CXO ingest, additive to HTTP and SUDPH, so it never overwrites their data.
// It refreshes TTLs and inserts new STCPR/QUIC/WT records, never new SUDPH ones.
package api

import (
	"context"
	"net"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/deployment/ar/store"
	"github.com/skycoin/skywire/pkg/netutil"
	"github.com/skycoin/skywire/pkg/transport/network/addrresolver"
	types "github.com/skycoin/skywire/pkg/transport/types"
)

// supportedCXOBindType reports whether the CXO bind feed carries tpType. The aggregator
// already filters, but this keeps ingest safe to call directly.
func supportedCXOBindType(tpType types.Type) bool {
	switch tpType {
	case types.STCPR, types.SUDPH, types.QUIC, types.WT:
		return true
	default:
		return false
	}
}

// IngestBindFromCXO applies a CXO bind, always stored under reporter, the feed's PK,
// so a visor can only register its own address.
func (a *API) IngestBindFromCXO(ctx context.Context, reporter cipher.PubKey, tpType types.Type, la addrresolver.LocalAddresses) {
	a.counters.add(chartBindCXO + typeName(string(tpType)))
	if reporter == (cipher.PubKey{}) {
		return
	}
	if !supportedCXOBindType(tpType) {
		a.log.WithField("reporter", reporter).WithField("type", tpType).
			Debug("ar-bind-cxo: unsupported transport type; dropping")
		return
	}

	// Refresh the TTL from the stored data, which avoids a Noise handshake and can never
	// overwrite a newer HTTP/UDP bind.
	stored, err := a.store.Resolve(ctx, tpType, reporter)
	if err == nil {
		if bErr := a.store.Bind(ctx, tpType, reporter, stored); bErr != nil {
			a.log.WithError(bErr).WithField("reporter", reporter).WithField("type", tpType).
				Debug("ar-bind-cxo: TTL keepalive refresh failed")
			return
		}
		a.mirrorForType(tpType, reporter, &stored)
		return
	}
	if err != store.ErrNoEntry && err != store.ErrUnknownTransportType {
		a.log.WithError(err).WithField("reporter", reporter).WithField("type", tpType).
			Debug("ar-bind-cxo: store lookup failed")
		return
	}

	// The declared payload cannot reproduce the UDP-observed NAT address, so leave new
	// SUDPH records to the UDP path.
	if tpType == types.SUDPH {
		return
	}

	// Insert with the declared PublicIP, as HTTP bind does over dmsg. If it is not a usable
	// public address, leave it to the HTTP path.
	remoteAddr := la.PublicIP
	if !netutil.IsPublicIP(net.ParseIP(remoteAddr)) {
		a.log.WithField("reporter", reporter).WithField("type", tpType).
			Debug("ar-bind-cxo: no usable declared public IP; deferring fresh bind to HTTP")
		return
	}
	if !a.hasAddress(remoteAddr, la) {
		a.log.WithField("reporter", reporter).WithField("type", tpType).
			Debug("ar-bind-cxo: declared public IP not in addresses list; dropping")
		return
	}
	v4Addr, v6Addr := splitFamilyAddr(remoteAddr)
	if la.PublicIPv6 != "" && isPublicIPv6(net.ParseIP(la.PublicIPv6)) {
		v6Addr = la.PublicIPv6
	}
	visorData := addrresolver.VisorData{
		RemoteAddr:     v4Addr,
		RemoteAddrV6:   v6Addr,
		LocalAddresses: la,
	}
	if bErr := a.store.Bind(ctx, tpType, reporter, visorData); bErr != nil {
		a.log.WithError(bErr).WithField("reporter", reporter).WithField("type", tpType).
			Debug("ar-bind-cxo: fresh Bind failed")
		return
	}
	a.mirrorForType(tpType, reporter, &visorData)
	a.log.WithField("reporter", reporter).WithField("type", tpType).
		Debug("ar-bind-cxo: fresh binding ingested")
}

// mirrorForType mirrors to the DHT for STCPR and SUDPH only, as QUIC and WT have no salt.
// It is best-effort and nil-safe.
func (a *API) mirrorForType(tpType types.Type, pk cipher.PubKey, data *addrresolver.VisorData) {
	switch tpType {
	case types.STCPR:
		a.mirrorSTCPR(pk, data)
	case types.SUDPH:
		a.mirrorSUDPH(pk, data)
	}
}
