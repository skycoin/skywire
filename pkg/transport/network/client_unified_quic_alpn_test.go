package network

import (
	"crypto/tls"
	"testing"

	"github.com/quic-go/quic-go"
	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/skyquic"
)

// TestSharedQUICMuxRefusesDmsgALPN checks that a squicr-only socket refuses dmsg at the
// handshake, so the client falls back to TCP.
func TestSharedQUICMuxRefusesDmsgALPN(t *testing.T) {
	m := &sharedQUICMux{tlsByAL: map[string]*tls.Config{quicALPN: {}}, handler: map[string]func(*quic.Conn){}}
	_, err := m.getConfigForClient(&tls.ClientHelloInfo{SupportedProtos: []string{skyquic.DmsgNextProto}})
	require.Error(t, err, "a dmsg-only hello has no handler here")
	cfg, err := m.getConfigForClient(&tls.ClientHelloInfo{SupportedProtos: []string{quicALPN}})
	require.NoError(t, err)
	require.Equal(t, []string{quicALPN}, cfg.NextProtos)
}
