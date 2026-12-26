// Package transport pkg/transport/disc_notfound_native.go c2-net-transport
package transport

import (
	"net/http"

	"github.com/skycoin/skywire/pkg/httputil"
)

// isDiscNotFound reports a TPD 404, so a status update on a gone entry counts as success. It
// is native only, as TinyGo excludes net/http.
func isDiscNotFound(err error) bool {
	httpErr, ok := err.(*httputil.HTTPError)
	return ok && httpErr.Status == http.StatusNotFound
}
