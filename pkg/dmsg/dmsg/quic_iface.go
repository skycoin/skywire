// Package dmsg pkg/dmsg/dmsg/quic_iface.go c1-net-dmsg
package dmsg

import (
	"context"
)

// quicConn and quicStream hide quic-go, which TinyGo cannot compile. Under TinyGo these
// fields are nil and dials fall back to TCP or WS.

// quicConn is the subset of *quic.Conn the dmsg session core depends on.
type quicConn interface {
	OpenStreamSync(ctx context.Context) (quicStream, error)
	AcceptStream(ctx context.Context) (quicStream, error)
	SendDatagram(b []byte) error
	ReceiveDatagram(ctx context.Context) ([]byte, error)
	// CloseWithError mirrors *quic.Conn.CloseWithError with a plain uint64 code
	// (always 0 in dmsg) so the interface carries no quic-go types.
	CloseWithError(code uint64, msg string) error
}

// quicStream is the subset of *quic.Stream the dmsg session core depends on: a
// mux stream (Read/Write/Close/deadlines) plus its numeric id for logging.
type quicStream interface {
	muxStreamConn
	quicStreamID() uint32
}
