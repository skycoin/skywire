// Package addrresolver tests of the optional v6 auth client and its no-op fallback. The
// two-POST bind is tested live against AR (#2715).
package addrresolver

import (
	"context"
	"testing"

	"github.com/skycoin/skywire/pkg/logging"
)

// TestPostV6BindSTCPR_NilClientIsNoOp checks that the v6 POST is skipped without panic when
// httpClientV6 is nil.
func TestPostV6BindSTCPR_NilClientIsNoOp(t *testing.T) {
	c := &httpClient{
		log: logging.MustGetLogger("test-ipv6-noop"),
	}
	logEntry := c.log.WithField("test", "nil-v6")
	c.postV6BindSTCPR(context.Background(), LocalAddresses{}, logEntry)
	// It returns early with no side effect.
}
