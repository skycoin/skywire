// Package execwasm pkg/wasmhv/execwasm/serve.go c3-vis-wasm
package execwasm

import (
	"compress/gzip"
	"encoding/binary"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
)

// Serve answers a GET for the module at path. A gzipped module goes out as is
// with Content-Encoding: gzip when the client accepts it and is inflated on
// the fly otherwise, so it is never held in memory; any other file is served
// as it is. Its Stamp is the ETag. Content-Type and Cache-Control are the
// caller's to set.
func Serve(w http.ResponseWriter, r *http.Request, path string) {
	if !strings.HasSuffix(path, ".gz") {
		http.ServeFile(w, r, path)
		return
	}
	f, err := os.Open(path) //nolint:gosec // the module the operator installed
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close() //nolint:errcheck
	fi, err := f.Stat()
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if s := Stamp(path); s != "" {
		etag := `"` + s + `"`
		w.Header().Set("ETag", etag)
		if r.Header.Get("If-None-Match") == etag {
			w.WriteHeader(http.StatusNotModified)
			return
		}
	}
	w.Header().Set("Vary", "Accept-Encoding")
	if strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
		w.Header().Set("Content-Encoding", "gzip")
		w.Header().Set("Content-Length", strconv.FormatInt(fi.Size(), 10))
		// The browser counts the body decoded, so a loading screen needs the
		// decoded size to show a percentage.
		if n := gzipDecodedSize(f, fi.Size()); n > 0 {
			w.Header().Set("X-Decoded-Content-Length", strconv.FormatInt(n, 10))
		}
		_, _ = io.Copy(w, f) //nolint:errcheck
		return
	}
	zr, err := gzip.NewReader(f)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	defer zr.Close()      //nolint:errcheck
	_, _ = io.Copy(w, zr) //nolint:errcheck,gosec // G110: the module is our own build artifact
}

// gzipDecodedSize reads the decoded size from the gzip trailer's ISIZE field
// (RFC 1952 section 2.3.1), or returns 0 when it cannot be trusted. ISIZE is
// the size modulo 2^32 of the last member only, so a value below the encoded
// size is taken as wrong.
func gzipDecodedSize(f *os.File, size int64) int64 {
	if size < 18 {
		return 0
	}
	var b [4]byte
	if _, err := f.ReadAt(b[:], size-4); err != nil {
		return 0
	}
	n := int64(binary.LittleEndian.Uint32(b[:]))
	if n < size {
		return 0
	}
	return n
}
