// Package dmsgboot pkg/dmsg/dmsgboot/bootstrap.go c1-net-dmsg
package dmsgboot

import (
	"context"
	"net/http"
	"sync"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/direct"
	"github.com/skycoin/skywire/pkg/dmsg/disc"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/dmsg/dmsgclient"
	"github.com/skycoin/skywire/pkg/dmsg/dmsghttp"
	"github.com/skycoin/skywire/pkg/logging"
)

// DmsgBootstrap holds the result of bootstrapping a service's DMSG connection.
type DmsgBootstrap struct {
	Client  *dmsg.Client
	DClient disc.APIClient
	Close   func()
}

// dmsgBootstrapOpts collects the optional knobs a caller can set via the
// variadic DmsgBootstrapOption arguments to BootstrapDmsg.
type dmsgBootstrapOpts struct {
	carriers []string
	strict   bool
}

// DmsgBootstrapOption customizes BootstrapDmsg. Options are additive and off by default.
type DmsgBootstrapOption func(*dmsgBootstrapOpts)

// WithCarriers sets the carrier preference order, and the first a server advertises wins.
// Empty means QUIC if advertised, else TCP.
func WithCarriers(carriers ...string) DmsgBootstrapOption {
	return func(o *dmsgBootstrapOpts) { o.carriers = carriers }
}

// WithStrictCarrier strips the TCP and QUIC addresses from bootstrap entries, so a dial
// cannot silently fall back. AddressWT and AddressWS stay.
func WithStrictCarrier() DmsgBootstrapOption {
	return func(o *dmsgBootstrapOpts) { o.strict = true }
}

// stripFallbackAddrs returns copies of the entries without TCP/QUIC endpoints, since the
// originals may be shared with the caller.
func stripFallbackAddrs(servers []*disc.Entry) []*disc.Entry {
	out := make([]*disc.Entry, 0, len(servers))
	for _, e := range servers {
		if e == nil || e.Server == nil {
			out = append(out, e)
			continue
		}
		entryCopy := *e
		srvCopy := *e.Server
		srvCopy.Address = ""
		srvCopy.AddressV6 = ""
		srvCopy.AddressUDP = ""
		srvCopy.AddressUDPV6 = ""
		entryCopy.Server = &srvCopy
		out = append(out, &entryCopy)
	}
	return out
}

// BootstrapDmsg creates a service's dmsg client from embedded servers, else HTTP discovery.
// With dmsgDiscoveryDmsg set it never uses plain HTTP.
func BootstrapDmsg(
	ctx context.Context,
	log *logging.Logger,
	pk cipher.PubKey,
	sk cipher.SecKey,
	embeddedServers []disc.Entry,
	dmsgDisc string,
	dmsgDiscoveryDmsg string,
	dmsgServerType string,
	options ...DmsgBootstrapOption,
) (*DmsgBootstrap, error) {
	opts := &dmsgBootstrapOpts{}
	for _, o := range options {
		o(opts)
	}

	// Step 1: Use embedded servers for initial bootstrap
	var servers []*disc.Entry
	for i := range embeddedServers {
		servers = append(servers, &embeddedServers[i])
	}

	if len(servers) > 0 {
		log.Infof("Using %d embedded DMSG servers for bootstrap", len(servers))
	}

	// With no embedded servers in plain-HTTP mode, seed from HTTP discovery. dmsg-only mode has
	// no such fallback.
	if len(servers) == 0 && dmsgDiscoveryDmsg == "" && dmsgDisc != "" {
		log.Info("No embedded DMSG servers, fetching from discovery via HTTP...")
		servers = dmsghttp.GetServers(ctx, dmsgDisc, dmsgServerType, log)
	}

	if len(servers) == 0 {
		log.Warn("No DMSG servers available for bootstrap")
	}

	// Filter by server type if specified
	if dmsgServerType != "" {
		var filtered []*disc.Entry
		for _, s := range servers {
			if s.Server != nil && s.Server.ServerType == dmsgServerType {
				filtered = append(filtered, s)
			}
		}
		if len(filtered) > 0 {
			servers = filtered
		}
	}

	// Strip fallback endpoints after the server set is final and before clients and seed caches
	// are built from it.
	if opts.strict {
		servers = stripFallbackAddrs(servers)
	}

	// The direct client serves the seed set from memory. Also seed the dmsg-disc PK, or its
	// Entry() lookup recurses over dmsg-HTTP and burns CPU.
	keys := cipher.PubKeys{pk}
	if dmsgDiscoveryDmsg != "" {
		if discPK := PKFromDmsgURL(dmsgDiscoveryDmsg); !discPK.Null() {
			keys = append(keys, discPK)
		}
	}
	directDClient := direct.NewClient(direct.GetAllEntries(keys, servers), log)

	// Fall back to real discovery for Entry(), or PKs outside the seed fail with "dmsg error
	// 100". Its HTTP rides this same client, avoiding self-eviction.
	dClient := directDClient
	var dmsgHTTPC *http.Client
	switch {
	case dmsgDiscoveryDmsg != "":
		dmsgHTTPC = &http.Client{}
		httpDiscClient := disc.NewHTTP(dmsgDiscoveryDmsg, dmsgHTTPC, log)
		dClient = dmsgclient.NewFallbackDiscClient(directDClient, httpDiscClient, log)
	case dmsgDisc != "":
		httpDiscClient := disc.NewHTTP(dmsgDisc, &http.Client{Timeout: 30 * time.Second}, log)
		dClient = dmsgclient.NewFallbackDiscClient(directDClient, httpDiscClient, log)
	}

	config := &dmsg.Config{
		MinSessions:          0, // 0 = connect to all available servers
		UpdateInterval:       dmsg.DefaultUpdateInterval,
		ConnectedServersType: dmsgServerType,
	}
	// Ordered carrier preference (WithCarriers). Empty leaves dmsg's default
	// (QUIC-when-advertised, else TCP); non-empty forces e.g. WebTransport.
	if len(opts.carriers) > 0 {
		config.Carriers = opts.carriers
	}

	// Build dmsgDC inline so the dmsg-HTTP transport is wired after NewClient and before Serve.
	dmsgDC := dmsg.NewClient(pk, sk, dClient, config)
	dmsgDC.SetLogger(log)
	for _, e := range servers {
		if e == nil || e.Static.Null() || e.Server == nil {
			continue
		}
		dmsgDC.SeedEntryCache(e.Static, e)
	}
	if dmsgDiscoveryDmsg != "" {
		dmsgHTTPC.Transport = dmsghttp.MakeHTTPTransport(ctx, dmsgDC)
	}

	wg := new(sync.WaitGroup)
	wg.Go(func() {
		dmsgDC.Serve(ctx)
	})
	closeDmsgDC := func() {
		if err := dmsgDC.Close(); err != nil {
			log.WithError(err).Debug("Disconnected from dmsg network.")
		}
		wg.Wait()
	}

	select {
	case <-ctx.Done():
		closeDmsgDC()
		return nil, ctx.Err()
	case <-dmsgDC.Ready():
	}

	// Refresh servers in the background, with no plain-HTTP egress when dmsgDiscoveryDmsg is
	// set.
	go updateServersDmsgFirst(ctx, dClient, dmsgDC, dmsgDisc, dmsgDiscoveryDmsg, dmsgServerType, log)

	return &DmsgBootstrap{
		Client:  dmsgDC,
		DClient: dClient,
		Close:   closeDmsgDC,
	}, nil
}

// updateServersDmsgFirst refreshes the server list, over dmsg only if dmsgDiscoveryDmsg is
// set, else dmsg first with HTTP fallback.
func updateServersDmsgFirst(
	ctx context.Context,
	dClient disc.APIClient,
	dmsgC *dmsg.Client,
	dmsgDisc string,
	dmsgDiscoveryDmsg string,
	dmsgServerType string,
	log *logging.Logger,
) {
	if dmsgDisc == "" && dmsgDiscoveryDmsg == "" {
		// Nothing to refresh against, so the embedded seed is final.
		return
	}
	ticker := time.NewTicker(10 * time.Minute)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			servers := fetchServers(ctx, dmsgC, dmsgDisc, dmsgDiscoveryDmsg, dmsgServerType, log)
			for _, server := range servers {
				dClient.PostEntry(ctx, server) //nolint:errcheck,gosec
				if err := dmsgC.EnsureSession(ctx, server); err != nil {
					log.WithField("remote_pk", server.Static).WithError(err).Warn("Failed to establish session")
				}
			}
		}
	}
}

// fetchServers fetches the server list, over dmsg only if dmsgDiscoveryDmsg is set, else
// dmsg first with plain-HTTP fallback on dmsgDisc.
func fetchServers(
	ctx context.Context,
	dmsgC *dmsg.Client,
	dmsgDisc string,
	dmsgDiscoveryDmsg string,
	dmsgServerType string,
	log *logging.Logger,
) []*disc.Entry {
	// Operators opted out of HTTP, so a failed refresh is better than a silent fallback.
	if dmsgDiscoveryDmsg != "" {
		if dmsgC == nil {
			return nil
		}
		dmsgHTTP := &http.Client{Transport: dmsghttp.MakeHTTPTransport(ctx, dmsgC)}
		dmsgDiscClient := disc.NewHTTP(dmsgDiscoveryDmsg, dmsgHTTP, log)

		timeoutCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		servers, err := dmsgDiscClient.AllServers(timeoutCtx)
		cancel()
		if err != nil {
			log.WithError(err).Debug("dmsg-HTTP server refresh failed (dmsg-only mode; no HTTP fallback)")
			return nil
		}
		log.Debugf("Refreshed %d servers via dmsg-HTTP", len(servers))
		return filterByType(servers, dmsgServerType)
	}

	// Legacy plain-HTTP-permitted mode: try dmsg first, fall back to
	// HTTP on the same URL.
	if dmsgC != nil {
		dmsgHTTP := &http.Client{Transport: dmsghttp.MakeHTTPTransport(ctx, dmsgC)}
		dmsgDiscClient := disc.NewHTTP(dmsgDisc, dmsgHTTP, log)

		timeoutCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		servers, err := dmsgDiscClient.AllServers(timeoutCtx)
		cancel()

		if err == nil && len(servers) > 0 {
			log.Debugf("Refreshed %d servers via DMSG", len(servers))
			return filterByType(servers, dmsgServerType)
		}
		log.WithError(err).Debug("DMSG server refresh failed, trying HTTP")
	}

	// Fall back to HTTP
	httpClient := disc.NewHTTP(dmsgDisc, &http.Client{Timeout: 30 * time.Second}, log)

	timeoutCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	servers, err := httpClient.AllServers(timeoutCtx)
	cancel()

	if err != nil {
		log.WithError(err).Error("HTTP server refresh also failed")
		return nil
	}

	log.Debugf("Refreshed %d servers via HTTP", len(servers))
	return filterByType(servers, dmsgServerType)
}

func filterByType(servers []*disc.Entry, serverType string) []*disc.Entry {
	if serverType == "" {
		return servers
	}
	var filtered []*disc.Entry
	for _, s := range servers {
		if s.Server != nil && s.Server.ServerType == serverType {
			filtered = append(filtered, s)
		}
	}
	if len(filtered) > 0 {
		return filtered
	}
	return servers
}
