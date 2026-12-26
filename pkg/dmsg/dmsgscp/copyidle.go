// Package dmsgscp pkg/dmsg/dmsgscp/copyidle.go c3-net-dmsg
package dmsgscp

import (
	"io"
	"net"
	"time"
)

// DefaultIdleTimeout aborts a transfer after this long with no bytes moving. It does not cap
// the total duration.
const DefaultIdleTimeout = 60 * time.Second

// copyNIdle copies n bytes, pushing conn's deadline forward before each chunk so only a stall
// aborts. idle <= 0 disables it, and the deadline is cleared on return.
func copyNIdle(dst io.Writer, src io.Reader, n int64, conn net.Conn, idle time.Duration) (int64, error) {
	const chunk = 64 * 1024
	buf := make([]byte, chunk)
	var done int64
	for done < n {
		if idle > 0 {
			_ = conn.SetDeadline(time.Now().Add(idle)) //nolint:errcheck // advisory idle deadline; a set failure surfaces on the next Read/Write
		}
		want := n - done
		if want > int64(len(buf)) {
			want = int64(len(buf))
		}
		nr, rerr := src.Read(buf[:want])
		if nr > 0 {
			nw, werr := dst.Write(buf[:nr])
			done += int64(nw)
			if werr != nil {
				return done, werr
			}
			if nw < nr {
				return done, io.ErrShortWrite
			}
		}
		if rerr != nil {
			if rerr == io.EOF {
				break
			}
			return done, rerr
		}
	}
	if idle > 0 {
		_ = conn.SetDeadline(time.Time{}) //nolint:errcheck // clearing the deadline is best-effort
	}
	if done < n {
		return done, io.ErrUnexpectedEOF
	}
	return done, nil
}
