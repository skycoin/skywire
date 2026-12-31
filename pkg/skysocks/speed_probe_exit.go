// Package skysocks pkg/skysocks/speed_probe_exit.go c4-app-proxy
//
// A speed probe times a tunnel before the tunnel carries a download.
package skysocks

import (
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"sync/atomic"
	"time"
)

const (
	speedProbeVersion = 0x01
	speedProbeOK      = 0x00
	speedProbeRefused = 0x01
	// speedProbeBytesMax bounds what one request makes the exit send.
	speedProbeBytesMax    = 4 << 20
	speedProbeExitTimeout = 30 * time.Second
)

// speedProbeMagic starts with a byte that neither SOCKS5 nor udpMagic starts with. An exit
// without speed probes takes it for a bad SOCKS5 version and closes the stream.
var speedProbeMagic = [4]byte{'P', 'S', 'P', 'D'}

// serveSpeedProbe reads the magic without its first byte, the version and a big endian uint32
// size, and answers a status byte and size zeros. running allows one probe for each session.
func serveSpeedProbe(stream net.Conn, running *atomic.Bool) error {
	if err := stream.SetDeadline(time.Now().Add(speedProbeExitTimeout)); err != nil {
		return err
	}
	var rest [len(speedProbeMagic) - 1 + 1 + 4]byte // the magic's tail, the version, the size
	if _, err := io.ReadFull(stream, rest[:]); err != nil {
		return err
	}
	tail := len(speedProbeMagic) - 1
	version, size := rest[tail], binary.BigEndian.Uint32(rest[tail+1:])
	if string(rest[:tail]) != string(speedProbeMagic[1:]) || version != speedProbeVersion || size > speedProbeBytesMax {
		stream.Write([]byte{speedProbeRefused}) //nolint:errcheck,gosec // refusing, the stream is closing
		return fmt.Errorf("refused a speed probe, version %d, %d bytes", version, size)
	}
	if !running.CompareAndSwap(false, true) {
		_, err := stream.Write([]byte{speedProbeRefused})
		return err
	}
	defer running.Store(false)
	if _, err := stream.Write([]byte{speedProbeOK}); err != nil {
		return err
	}
	zeros := make([]byte, 32<<10)
	for left := int(size); left > 0; {
		n, err := stream.Write(zeros[:min(left, len(zeros))])
		if err != nil {
			return err
		}
		left -= n
	}
	return nil
}
