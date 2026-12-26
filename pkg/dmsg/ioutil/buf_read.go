// Package ioutil pkg/dmsg/ioutil/buf_read.go c1-net-dmsg
package ioutil

import (
	"bytes"
)

// BufRead copies data into p and puts any excess in buf, to help write io.Readers. Read what
// is already in buf before calling it.
func BufRead(buf *bytes.Buffer, data, p []byte) (int, error) {
	n := copy(p, data)
	if n < len(data) {
		if _, err := buf.Write(data[n:]); err != nil {
			log.WithError(err).Warn("Failed to write to buffer")
		}
	}
	return n, nil
}
