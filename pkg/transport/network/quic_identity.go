// Package network pkg/transport/network/quic_identity.go c2-net-transport
//
// The QUIC TLS identity lives in pkg/skyquic so dmsg-over-QUIC can use it without an import
// cycle (#2607).
package network

import (
	"crypto/tls"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/skyquic"
)

func newQUICCertificate(lPK cipher.PubKey, lSK cipher.SecKey) (tls.Certificate, error) {
	return skyquic.NewCertificate(lPK, lSK)
}

func quicTLSConfig(cert tls.Certificate, expectedRemotePK *cipher.PubKey, onPeerPK func(cipher.PubKey)) *tls.Config {
	return skyquic.TLSConfig(cert, expectedRemotePK, onPeerPK)
}
