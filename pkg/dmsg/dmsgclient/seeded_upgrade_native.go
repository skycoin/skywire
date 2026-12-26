// Package dmsgclient pkg/dmsg/dmsgclient/seeded_upgrade_native.go c1-net-dmsg
package dmsgclient

import (
	"context"
	"net/http"

	"github.com/skycoin/skywire/pkg/dmsg/disc"
	dmsg "github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/dmsg/dmsghttp"
	"github.com/skycoin/skywire/pkg/logging"
)

// upgradeDiscovery backs the fallback discovery with net/http over dmsghttp on the client's
// own sessions. seedServers is unused.
func upgradeDiscovery(ctx context.Context, log *logging.Logger, dmsgC *dmsg.Client, dClient disc.APIClient, seedServers []*disc.Entry, discDmsgAddr string) error { //nolint:unparam
	_ = seedServers
	dmsgHTTP := &http.Client{Transport: dmsghttp.MakeHTTPTransport(ctx, dmsgC)}
	httpDisc := disc.NewHTTP(discDmsgAddr, dmsgHTTP, log)
	dmsgC.SetDiscoveryClients([]disc.APIClient{NewRegisteringFallbackDiscClient(dClient, httpDisc, log)})
	// Carrier convergence needs a LIVE lookup (fresh AddressWT/CertHashWT) that
	// bypasses the static-seed-first fallback above, which shadows those.
	dmsgC.SetLiveDiscovery(httpDisc)
	return nil
}
