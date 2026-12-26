// Package visor pkg/visor/init_coinnode.go c3-vis-core
// Fibercoin node discovery: proxy each node's API over dmsg and register type=coin in SD
// only while it is healthy. The visor never starts or stops the node.
package visor

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/servicedisc"
	"github.com/skycoin/skywire/pkg/skyenv"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

// coinHealthProbeTimeout bounds a single /health probe. Kept short so a hung
// node can't stall the heartbeat loop.
const coinHealthProbeTimeout = 10 * time.Second

// coinHealth is the part of /api/v1/health used to build a CoinInfo. It is the same
// across fibercoins.
type coinHealth struct {
	Coin             string `json:"coin"`
	BlockchainPubkey string `json:"blockchain_pubkey"`
	Version          struct {
		Version string `json:"version"`
		Commit  string `json:"commit"`
	} `json:"version"`
	Fiber struct {
		Name string `json:"name"`
	} `json:"fiber"`
	Blockchain struct {
		Head struct {
			Seq uint64 `json:"seq"`
		} `json:"head"`
	} `json:"blockchain"`
}

// parseCoinHealth maps a health body to CoinInfo, preferring fiber.name over "coin".
// Malformed JSON errors so it never registers.
func parseCoinHealth(body []byte) (*servicedisc.CoinInfo, error) {
	var h coinHealth
	if err := json.Unmarshal(body, &h); err != nil {
		return nil, fmt.Errorf("parse coin health: %w", err)
	}
	fiber := h.Fiber.Name
	if fiber == "" {
		fiber = h.Coin
	}
	return &servicedisc.CoinInfo{
		BlockchainPubKey: h.BlockchainPubkey,
		Fiber:            fiber,
		Version:          h.Version.Version,
		Commit:           h.Version.Commit,
		HeadSeq:          h.Blockchain.Head.Seq,
	}, nil
}

// probeCoinNode GETs <localAddr>/api/v1/health and parses it into a CoinInfo.
// localAddr is the node's HTTP API address on this host (e.g. 127.0.0.1:6420).
func probeCoinNode(ctx context.Context, client *http.Client, localAddr string) (*servicedisc.CoinInfo, error) {
	url := "http://" + localAddr + "/api/v1/health"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }() //nolint:errcheck
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("coin node health: status %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	return parseCoinHealth(body)
}

// initCoinNodes gives each configured node a dmsg forward and a health-gated SD
// registrar. Without nodes or a dmsg client it does nothing.
func initCoinNodes(_ context.Context, v *Visor, log *logging.Logger) error {
	if v.conf == nil || len(v.conf.CoinNodes) == 0 {
		return nil
	}
	if v.dmsgC == nil {
		log.Warn("coin_nodes configured but dmsg client is nil; skipping")
		return nil
	}

	// The SD address must be a dmsg:// URL — the entry we register is reachable
	// over the mesh, so it's registered through the dmsg-served SD.
	sdURL := v.conf.Launcher.ServiceDiscDmsg
	if sdURL == "" {
		sdURL = v.conf.Launcher.ServiceDisc
	}
	httpC, err := getHTTPClient(context.Background(), v, sdURL)
	if err != nil {
		log.WithError(err).Warn("coin_nodes: cannot build SD dmsg client; skipping")
		return nil
	}

	// Local health probes are plain localhost HTTP (the node's own API); no
	// dmsg involved. Short per-probe timeout via the request context.
	localHTTP := &http.Client{}

	ctx, cancel := context.WithCancel(context.Background())
	for i := range v.conf.CoinNodes {
		node := v.conf.CoinNodes[i]
		if node.LocalAddr == "" || node.DmsgPort == 0 {
			log.WithField("index", i).Warn("coin_nodes: entry missing local_addr or dmsg_port; skipping")
			continue
		}

		// InjectPK makes this an HTTP proxy that rewrites Host. The daemon answers 403 to a
		// non-whitelisted Host, such as the visor PK.
		fp := visorapi.ForwardedPort{
			Port:      int(node.DmsgPort),
			ProxyAddr: node.LocalAddr,
			Label:     "coin",
			DMSG:      true,
			InjectPK:  true,
			Whitelist: node.Whitelist,
		}
		if rerr := v.forwardedPorts.Register(fp); rerr != nil {
			log.WithError(rerr).WithField("dmsg_port", node.DmsgPort).
				Warn("coin_nodes: failed to register forwarded port; skipping")
			continue
		}
		v.startDmsgForwarder(int(node.DmsgPort))

		// (2) Health-gated SD registrar for this node.
		sdClient := servicedisc.NewClient(
			logging.MustGetLogger("servicedisc.coin"),
			newInfoMasterLogger(),
			servicedisc.Config{
				Type:     servicedisc.ServiceTypeCoin,
				PK:       v.conf.PK,
				SK:       v.conf.SK,
				Port:     node.DmsgPort,
				DiscAddr: sdURL,
				Sink:     v.sdEntryMirror,
			}, httpC, "")

		go runCoinRegistrar(ctx, log.WithField("dmsg_port", node.DmsgPort), sdClient, localHTTP, node)
	}

	v.pushCloseStack("coin_nodes", func() error { cancel(); return nil })
	log.WithField("count", len(v.conf.CoinNodes)).Info("coin_nodes: fibercoin node discovery up")
	return nil
}

// newInfoMasterLogger builds an info-level master logger for a coin SD client,
// matching the convention used by the on-demand services lookup path.
func newInfoMasterLogger() *logging.MasterLogger {
	ml := logging.NewMasterLogger()
	ml.SetLevel(logging.InfoLevel)
	return ml
}

// runCoinRegistrar probes health on the SD heartbeat interval and keeps the entry
// registered only while the node answers.
func runCoinRegistrar(ctx context.Context, log logging.FieldLogger, sd *servicedisc.HTTPClient, localHTTP *http.Client, node visorconfig.CoinNodeConfig) {
	ticker := time.NewTicker(skyenv.ServiceDiscUpdateInterval)
	defer ticker.Stop()

	registered := false
	tick := func() {
		pctx, cancel := context.WithTimeout(ctx, coinHealthProbeTimeout)
		defer cancel()
		info, err := probeCoinNode(pctx, localHTTP, node.LocalAddr)
		if err != nil {
			if registered {
				log.WithError(err).Info("coin node unhealthy; deregistering")
				if derr := sd.DeleteEntry(ctx); derr != nil {
					log.WithError(derr).Debug("coin node deregister failed")
				}
				registered = false
			}
			return
		}
		sd.SetCoinInfo(info)
		if rerr := sd.RegisterEntry(ctx); rerr != nil {
			log.WithError(rerr).Debug("coin node register failed")
			return
		}
		if !registered {
			log.WithField("fiber", info.Fiber).WithField("head_seq", info.HeadSeq).
				Info("coin node healthy; registered type=coin")
			registered = true
		}
	}

	tick()
	for {
		select {
		case <-ctx.Done():
			if registered {
				// ctx is canceled at shutdown, so derive a live one for the final deregister.
				dctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), coinHealthProbeTimeout)
				_ = sd.DeleteEntry(dctx) //nolint:errcheck
				cancel()
			}
			return
		case <-ticker.C:
			tick()
		}
	}
}
