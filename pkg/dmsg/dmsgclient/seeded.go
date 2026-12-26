// Package dmsgclient pkg/dmsg/dmsgclient/seeded.go c1-net-dmsg
package dmsgclient

import (
	"context"
	"errors"

	"github.com/skycoin/skywire/deployment"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/direct"
	"github.com/skycoin/skywire/pkg/dmsg/disc"
	dmsg "github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/logging"
)

// StartDmsgSeeded starts a dmsg client from seed entries, preferring WebSocket, then moves to
// discovery over dmsg unless discDmsgAddr is empty. Seeds need AddressWS for browsers.
func StartDmsgSeeded(ctx context.Context, log *logging.Logger, pk cipher.PubKey, sk cipher.SecKey, seedServers []*disc.Entry, discDmsgAddr string, preferWS bool, servicePKs ...cipher.PubKey) (*dmsg.Client, func(), error) {
	if len(seedServers) == 0 {
		return nil, nil, errors.New("dmsg: no seed servers provided")
	}

	keys := cipher.PubKeys{pk}
	entries := direct.GetAllEntries(keys, seedServers)

	// Seed the discovery's own client entry too. Without it, resolving the discovery dials the
	// discovery and recurses until the stack overflows.
	var seedServerPKs []cipher.PubKey
	for _, s := range seedServers {
		seedServerPKs = append(seedServerPKs, s.Static)
	}
	if discDmsgAddr != "" {
		if discPKHex := dmsg.ExtractPKFromDmsgAddr(discDmsgAddr); discPKHex != "" {
			var discPK cipher.PubKey
			if err := discPK.UnmarshalText([]byte(discPKHex)); err == nil {
				entries = append(entries, &disc.Entry{
					Version: "0.0.1",
					Static:  discPK,
					Client:  &disc.Client{DelegatedServers: seedServerPKs},
				})
			}
		}
	}
	// Services never publish to dmsg-discovery, so preload them as direct entries. Without this,
	// multihop DialRoutes fails at the route-finder POST.
	for _, spk := range servicePKs {
		if spk.Null() {
			continue
		}
		entries = append(entries, &disc.Entry{
			Version: "0.0.1",
			Static:  spk,
			Client:  &disc.Client{DelegatedServers: seedServerPKs},
		})
	}
	dClient := direct.NewClient(entries, log)

	conf := dmsg.DefaultConfig()
	// A seed-only client has nowhere to publish. Without NoRegister, direct PutEntry reports
	// success while publishing nothing. It still resolves seeds and stays dialable.
	conf.NoRegister = discDmsgAddr == ""
	if preferWS {
		// Browsers prefer WebTransport. The seed has only a wss:// address and no WT cert hash, so
		// the first session is WebSocket and later ones use WT once discovery provides hashes.
		conf.Carriers = []string{dmsg.CarrierWT, dmsg.CarrierWS}
	}
	// Hold two sessions, so one seed going down does not sever the client from discovery.
	conf.MinSessions = 2

	// Install the fallback discovery before serving. Otherwise the first update goes to the no-op
	// direct client, registration is delayed for minutes and route setup fails.
	beforeServe := func(c *dmsg.Client) error {
		// Services never publish to discovery, so seed them into the permanent entry cache. It is
		// checked before any discovery call and survives the upgrade below.
		seed := func(spk cipher.PubKey) {
			if spk.Null() {
				return
			}
			c.SeedEntryCache(spk, &disc.Entry{
				Version: "0.0.1",
				Static:  spk,
				Client:  &disc.Client{DelegatedServers: seedServerPKs},
			})
		}
		for _, spk := range servicePKs {
			seed(spk)
		}
		if discDmsgAddr != "" {
			if discPKHex := dmsg.ExtractPKFromDmsgAddr(discDmsgAddr); discPKHex != "" {
				var discPK cipher.PubKey
				if err := discPK.UnmarshalText([]byte(discPKHex)); err == nil {
					seed(discPK)
				}
			}
		}
		if discDmsgAddr == "" {
			return nil
		}
		// Reads resolve seeds first to avoid HTTP-over-dmsg recursion, while unknown peers and writes
		// go to real discovery. On failure we stay seed-only, which is never fatal.
		if err := upgradeDiscovery(ctx, log, c, dClient, seedServers, discDmsgAddr); err != nil {
			log.WithError(err).Warn("dmsg: discovery upgrade failed; continuing seed-only (dialable but can't resolve new peers)")
		}
		return nil
	}
	return direct.StartDmsgWithSetup(ctx, log, pk, sk, dClient, conf, beforeServe)
}

// StartDmsgEmbedded starts a dmsg client seeded from the embedded production servers, with
// discovery over dmsg. Pass servicePKs for services, which publish no entry.
func StartDmsgEmbedded(ctx context.Context, log *logging.Logger, pk cipher.PubKey, sk cipher.SecKey, preferWS bool, servicePKs ...cipher.PubKey) (*dmsg.Client, func(), error) {
	servers := dmsg.Prod.DmsgServers
	if len(servers) == 0 {
		return nil, nil, errors.New("dmsg: no embedded dmsg servers in deployment config")
	}
	seeds := make([]*disc.Entry, len(servers))
	for i := range servers {
		seeds[i] = &servers[i]
	}
	return StartDmsgSeeded(ctx, log, pk, sk, seeds, deployment.Prod.DmsgDiscoveryDmsg, preferWS, servicePKs...)
}

// StartDmsgEmbeddedForServices dials only the named services and publishes no entry. It
// cannot resolve other peers, so use StartDmsgEmbedded to reach arbitrary ones.
func StartDmsgEmbeddedForServices(ctx context.Context, log *logging.Logger, pk cipher.PubKey, sk cipher.SecKey, preferWS bool, servicePKs ...cipher.PubKey) (*dmsg.Client, func(), error) {
	servers := dmsg.Prod.DmsgServers
	if len(servers) == 0 {
		return nil, nil, errors.New("dmsg: no embedded dmsg servers in deployment config")
	}
	seeds := make([]*disc.Entry, len(servers))
	for i := range servers {
		seeds[i] = &servers[i]
	}
	return StartDmsgSeeded(ctx, log, pk, sk, seeds, "", preferWS, servicePKs...)
}
