// Package router pkg/router/datagram_keys.go c2-net-routing
//
// Datagram AEAD master key (#2607). A datagram route has no handshake, so both peers export
// it from the reliable route's Noise session (ExportKey).
package router

import "github.com/skycoin/skywire/pkg/dmsg/noise"

// datagramMasterKeyLabel names the datagram master key export. v1 keyed
// off the public handshake hash, so v2 does not interoperate with it.
const datagramMasterKeyLabel = "skywire-datagram-master-v2"

// sessionKeyExporter is satisfied by the Noise-encrypted conn returned
// by network.EncryptConn (concrete *noise.Conn).
type sessionKeyExporter interface {
	ExportKey(label string) ([32]byte, error)
}

// deriveDatagramMasterKey returns the 32-byte master key consumed by
// NewDatagramCipher. Both peers of a route derive the same key.
func deriveDatagramMasterKey(session sessionKeyExporter) ([32]byte, error) {
	return session.ExportKey(datagramMasterKeyLabel)
}

var _ sessionKeyExporter = (*noise.Conn)(nil)
