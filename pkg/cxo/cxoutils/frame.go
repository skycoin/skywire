// Package cxoutils pkg/cxo/cxoutils/frame.go c2-net-cxo
//
// Version byte plus gzip framing for batched CXO leaves, so old readers reject a new
// format. Compact fixed-layout records should use pkg/telemetrywire instead.
package cxoutils

// FrameGzip returns [version][gzip(payload)]. It uses append, not a presized make, which
// CodeQL flags as go/allocation-size-overflow on untrusted lengths.
func FrameGzip(version byte, payload []byte) []byte {
	return append([]byte{version}, Gzip(payload)...)
}

// UnframeGzip splits version and payload, with ok=false only for an empty blob. The
// caller must check the version. Non-gzipped payloads pass through.
func UnframeGzip(body []byte) (version byte, payload []byte, ok bool) {
	if len(body) < 1 {
		return 0, nil, false
	}
	return body[0], Gunzip(body[1:]), true
}
