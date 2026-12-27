// Package cxoutils pkg/cxo/cxoutils/compress.go c2-net-cxo
//
// gzip helpers for CXO payloads, since CXO stores and propagates bytes uncompressed.
package cxoutils

import (
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"io"
	"sync"
)

// gzipMagic is the gzip header (RFC 1952). Gunzip uses it to accept both compressed and
// raw bodies.
var gzipMagic = []byte{0x1f, 0x8b}

var gzipWriterPool = sync.Pool{
	New: func() any { return gzip.NewWriter(io.Discard) },
}

// Gzip returns the gzip-compressed form of b. Empty input returns nil so the
// round-trip Gunzip(Gzip(nil)) is nil, not a valid-but-empty gzip stream.
func Gzip(b []byte) []byte {
	if len(b) == 0 {
		return nil
	}
	var buf bytes.Buffer
	zw := gzipWriterPool.Get().(*gzip.Writer)
	zw.Reset(&buf)
	_, _ = zw.Write(b) //nolint:errcheck // writing to a bytes.Buffer cannot fail
	_ = zw.Close()     //nolint:errcheck // flush; the Buffer never errors
	gzipWriterPool.Put(zw)
	return fitBytes(buf.Bytes())
}

// fitBytes copies b when more than an eighth of its capacity is unused. A
// grown bytes.Buffer is up to half empty, and callers keep the published body.
func fitBytes(b []byte) []byte {
	if cap(b)-len(b) > len(b)/8 {
		return bytes.Clone(b)
	}
	return b
}

// Gunzip decompresses b if it has the gzip header, else returns b. On error it returns
// the original bytes rather than dropping the payload.
func Gunzip(b []byte) []byte {
	if len(b) < 2 || b[0] != gzipMagic[0] || b[1] != gzipMagic[1] {
		return b
	}
	zr, _ := gzipReaderPool.Get().(*gzip.Reader)
	var err error
	if zr == nil {
		zr, err = gzip.NewReader(bytes.NewReader(b))
	} else {
		err = zr.Reset(bytes.NewReader(b))
	}
	if err != nil {
		return b
	}
	defer gzipReaderPool.Put(zr)
	out := make([]byte, 0, gunzipSizeHint(b))
	for {
		if len(out) > gunzipMax {
			return b
		}
		if len(out) == cap(out) {
			out = append(out, 0)[:len(out)] // let append pick the growth
		}
		n, err := zr.Read(out[len(out):cap(out)])
		out = out[:len(out)+n]
		if err == io.EOF {
			return out
		}
		if err != nil {
			return b
		}
	}
}

// gunzipMax is the most a body may unpack to. A small body can hold gigabytes.
const gunzipMax = 512 << 20

// gzipReaderPool reuses readers, each of which allocates a 32 kB window.
var gzipReaderPool sync.Pool

// gunzipSizeHint is the size to preallocate, from the ISIZE trailer (RFC 1952 section
// 2.3.1), capped because a bad stream can lie.
func gunzipSizeHint(b []byte) int {
	const maxRatio = 64
	if len(b) < 18 {
		return 512
	}
	n := int(binary.LittleEndian.Uint32(b[len(b)-4:]))
	return min(n+1, len(b)*maxRatio)
}
