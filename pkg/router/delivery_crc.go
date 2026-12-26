// Package router pkg/router/delivery_crc.go c2-net-routing
//
// Package router delivery_crc.go stamps crc32c(seq, payload) on data frames (CapDeliveryCRC)
// and checks it after reordering, to catch wrong-order delivery that per-frame AEAD misses.
package router

import (
	"encoding/binary"
	"hash/crc32"

	"github.com/skycoin/skywire/pkg/routing"
)

// deliveryCRCTable is the Castagnoli (CRC32C) table — hardware-accelerated on
// amd64/arm64, so the per-frame cost is negligible next to the AEAD seal.
var deliveryCRCTable = crc32.MakeTable(crc32.Castagnoli)

// deliveryCRC computes the CRC32C over the sequence number (big-endian) followed
// by the payload.
func deliveryCRC(seq uint32, payload []byte) uint32 {
	var seqBuf [routing.SeqSize]byte
	binary.BigEndian.PutUint32(seqBuf[:], seq)
	return crc32.Update(crc32.Update(0, deliveryCRCTable, seqBuf[:]), deliveryCRCTable, payload)
}

// stampDeliveryCRC returns payload plus CRC32C trailer. It always allocates, since the app
// may reuse its write buffer once Write returns.
func stampDeliveryCRC(seq uint32, payload []byte) []byte {
	out := make([]byte, len(payload)+routing.DeliveryCRCSize)
	copy(out, payload)
	binary.BigEndian.PutUint32(out[len(payload):], deliveryCRC(seq, payload))
	return out
}

// checkDeliveryCRC strips the trailer and reports a match. A frame too short for a trailer
// is a mismatch.
func checkDeliveryCRC(seq uint32, frame []byte) ([]byte, bool) {
	if len(frame) < routing.DeliveryCRCSize {
		return nil, false
	}
	payload := frame[:len(frame)-routing.DeliveryCRCSize]
	want := binary.BigEndian.Uint32(frame[len(frame)-routing.DeliveryCRCSize:])
	return payload, deliveryCRC(seq, payload) == want
}
