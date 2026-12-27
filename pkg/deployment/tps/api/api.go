// Package api pkg/deployment/tps/api/api.go c2-net-transport
package api

import (
	"context"
	"net/http"

	"github.com/skycoin/skywire/deployment"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/deployment/tps/config"
	"github.com/skycoin/skywire/pkg/dmsg/direct"
	"github.com/skycoin/skywire/pkg/dmsg/disc"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/dmsg/dmsgclient"
	"github.com/skycoin/skywire/pkg/dmsg/dmsghttp"
	"github.com/skycoin/skywire/pkg/httputil"
	"github.com/skycoin/skywire/pkg/logging"
)

// API register all the API endpoints.
// It implements a net/http.Handler.
type API struct {
	http.Handler
	dmsgC  *dmsg.Client
	logger *logging.Logger
}

// New constructs a new API instance.
func New(log *logging.Logger, conf config.Config) *API {
	if log == nil {
		log = logging.NewMasterLogger().PackageLogger("transport_setup")
	}
	api := &API{logger: log}
	api.dmsgC = setupDmsgC(conf, log)

	r := httputil.NewRouter()

	r.Use(httputil.RequestID)
	r.Use(httputil.RealIP) //nolint:staticcheck
	r.Use(httputil.NewLogMiddleware(log))
	r.Use(httputil.Recoverer)
	r.Use(httputil.SetLoggerMiddleware(log))

	r.Post("/add", api.addTransport)
	r.Post("/remove", api.removeTransport)
	r.Get("/{pk}/transports", api.getTransports)
	api.Handler = r

	return api
}

func setupDmsgC(conf config.Config, log *logging.Logger) *dmsg.Client {
	// Honor conf.Dmsg.SessionsCount as RSN does (pkg/router/setupnode.go). With the default
	// MinSessions=1, the one random server may not reach the discovery and the entry stays unsent.
	dmsgConf := &dmsg.Config{MinSessions: conf.Dmsg.SessionsCount}

	// One dmsg client with dmsg-only discovery, so conf.Dmsg.DiscoveryDmsg is required. It reads
	// the direct client first and writes over dmsg-HTTP, whose transport is wired afterwards.
	httpC := &http.Client{}
	dmsgDisc := disc.NewHTTP(conf.Dmsg.DiscoveryDmsg, httpC, log)

	servers := make([]*disc.Entry, 0, len(conf.Dmsg.Servers))
	seenPK := map[cipher.PubKey]struct{}{}
	addServer := func(e *disc.Entry) {
		if e == nil || e.Static.Null() || e.Server == nil {
			return
		}
		if _, ok := seenPK[e.Static]; ok {
			return
		}
		seenPK[e.Static] = struct{}{}
		servers = append(servers, e)
	}
	for _, e := range conf.Dmsg.Servers {
		addServer(e)
	}
	for _, e := range deployment.EmbeddedServersForDiscoveryDmsg(conf.Dmsg.DiscoveryDmsg) {
		addServer(e)
	}

	seedKeys := append(cipher.PubKeys{conf.PK}, dmsgServicePKs(conf.Dmsg.DiscoveryDmsg)...)
	entries := direct.GetAllEntries(seedKeys, servers)
	directDisc := direct.NewClient(entries, log)
	discClient := dmsgclient.NewRegisteringFallbackDiscClient(directDisc, dmsgDisc, log)

	client := dmsg.NewClient(conf.PK, conf.SK, discClient, dmsgConf)
	for _, srv := range servers {
		client.SeedEntryCache(srv.Static, srv)
	}
	httpC.Transport = dmsghttp.MakeHTTPTransport(context.Background(), client)

	return client
}

// dmsgServicePKs extracts the key from a dmsg:// URL for the seed-client map. A blank or
// malformed URL returns an empty slice.
func dmsgServicePKs(discoveryDmsg string) cipher.PubKeys {
	if discoveryDmsg == "" {
		return nil
	}
	const prefix = "dmsg://"
	if len(discoveryDmsg) <= len(prefix) || discoveryDmsg[:len(prefix)] != prefix {
		return nil
	}
	var addr dmsg.Addr
	if err := addr.Set(discoveryDmsg[len(prefix):]); err != nil {
		return nil
	}
	return cipher.PubKeys{addr.PK}
}
