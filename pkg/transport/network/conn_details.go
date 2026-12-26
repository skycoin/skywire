// Package network pkg/transport/network/conn_details.go c2-net-transport
package network

import (
	types "github.com/skycoin/skywire/pkg/transport/types"
)

// ConnDetails is a secret-free snapshot of low-level connection data, shown by `cli visor
// state` and `cli tp`. Fields that do not apply to a type are empty.
type ConnDetails struct {
	// RemoteAddr is the raw remote host:port. Empty for dmsg, which signals relayed, not direct.
	RemoteAddr string `json:"remote_addr,omitempty"`
	// LocalAddr is the underlying raw local network address, when the
	// carrier exposes one.
	LocalAddr string `json:"local_addr,omitempty"`
	// ARBackedType is true for stcpr, sudph and squicr, whose endpoint comes from AR.
	ARBackedType bool `json:"ar_backed_type,omitempty"`
	// DmsgServerPK is the hex public key of the relaying dmsg server. dmsg only.
	DmsgServerPK string `json:"dmsg_server_pk,omitempty"`
	// TLSCertSHA256 is the hex fingerprint of the peer's TLS cert. squicr only.
	TLSCertSHA256 string `json:"tls_cert_sha256,omitempty"`
	// ALPN is the negotiated TLS application protocol (e.g.
	// "skywire-quic-1"). squicr-only.
	ALPN string `json:"alpn,omitempty"`
	// Link holds live RTT, congestion and loss counters from the carrier's
	// own stack (TCP_INFO, quic-go, KCP, SCTP).
	Link *LinkStats `json:"link,omitempty"`
}

// ConnDetailer is optionally implemented by a network.Transport to expose ConnDetails.
// Others report no details.
type ConnDetailer interface {
	ConnDetails() ConnDetails
}

// rawConnDetailer lets a pre-noise raw conn add type-specific fields, without pulling quic-go
// or pion into connection.go.
type rawConnDetailer interface {
	rawConnDetails(d *ConnDetails)
}

// arBackedType reports whether a transport type discovers its remote
// endpoint through the address resolver.
func arBackedType(t types.Type) bool {
	switch t {
	case types.STCPR, types.SUDPH, types.QUIC:
		return true
	default:
		return false
	}
}
