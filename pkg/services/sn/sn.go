// Package sn pkg/services/sn/sn.go c3-vis-appsvc
//
// setup-node as a pkg/services.Service. It serves route-setup RPC on dmsg port 36, with
// config inline or from `config_path`.
package sn

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"time"

	"github.com/skycoin/skywire/deployment"
	"github.com/skycoin/skywire/pkg/app/appevent"
	"github.com/skycoin/skywire/pkg/buildinfo"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/dmsg/dmsgcurl"
	"github.com/skycoin/skywire/pkg/dmsg/dmsghttp"
	"github.com/skycoin/skywire/pkg/httputil"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/metricsutil"
	"github.com/skycoin/skywire/pkg/router"
	"github.com/skycoin/skywire/pkg/router/setupmetrics"
	"github.com/skycoin/skywire/pkg/services"
	"github.com/skycoin/skywire/pkg/transport"
	"github.com/skycoin/skywire/pkg/transport/network"
	"github.com/skycoin/skywire/pkg/transport/network/addrresolver"
	"github.com/skycoin/skywire/pkg/transport/tpdclient"
	types "github.com/skycoin/skywire/pkg/transport/types"
)

// Type is the registry key used in services.json blocks.
const Type = "setup-node"

func init() {
	services.Register(Type, factory)
}

// Config is the setup-node JSON config. router.SetupConfig fields go inline or in a
// ConfigPath file, which wins when set.
type Config struct {
	router.SetupConfig

	// ConfigPath, if set, is a router.SetupConfig JSON file read at Run. Its values overwrite
	// inline ones.
	ConfigPath string `json:"config_path,omitempty"`

	MetricsAddr string `json:"metrics_addr,omitempty"`
	PProfMode   string `json:"pprof_mode,omitempty"`
	PProfAddr   string `json:"pprof_addr,omitempty"`
	Tag         string `json:"tag,omitempty"`
}

// LoadFile reads a setup-node config file into SetupConfig, as the file carries no
// supervisor-only fields.
func LoadFile(path string) (*router.SetupConfig, error) {
	data, err := os.ReadFile(path) //nolint:gosec
	if err != nil {
		return nil, fmt.Errorf("setup-node: read config %q: %w", path, err)
	}
	var sc router.SetupConfig
	if err := json.Unmarshal(data, &sc); err != nil {
		return nil, fmt.Errorf("setup-node: parse config %q: %w", path, err)
	}
	return &sc, nil
}

// ParseBlock decodes a services.json block into a Config.
func ParseBlock(raw []byte) (*Config, error) {
	var c Config
	if err := json.Unmarshal(raw, &c); err != nil {
		return nil, fmt.Errorf("setup-node: parse block: %w", err)
	}
	return &c, nil
}

func factory(raw json.RawMessage, log *logging.Logger) (services.Service, error) {
	cfg, err := ParseBlock(raw)
	if err != nil {
		return nil, err
	}
	return New(cfg, log), nil
}

// New builds a Service from an already-parsed Config.
func New(cfg *Config, log *logging.Logger) services.Service {
	return &service{cfg: cfg, log: log}
}

type service struct {
	cfg *Config
	log *logging.Logger
}

func (s *service) Run(ctx context.Context) error {
	cfg := s.cfg
	tag := cfg.Tag
	if tag == "" {
		tag = "setup_node"
	}
	log := logging.MustGetLogger(tag)
	mLog := logging.NewMasterLogger()
	_ = s.log // logger replaced

	if cfg.PProfMode == "http" {
		metricsutil.ServePProf(log, cfg.PProfAddr, "setup-node")
	}

	// Resolve the SetupConfig: file wins over inline.
	conf := &cfg.SetupConfig
	if cfg.ConfigPath != "" {
		fileSetup, err := LoadFile(cfg.ConfigPath)
		if err != nil {
			return err
		}
		conf = fileSetup
	}
	if conf.PK.Null() || conf.SK.Null() {
		return errors.New("setup-node: public_key and secret_key required (inline or via config_path)")
	}

	// A scoped logger: inside a visor, this block's log_level must not set the
	// level for every other service and library sharing the process.
	log = services.NewLogger(tag, conf.LogLevel)

	// Never log the whole SetupConfig. It holds the SECRET KEY, and SecKey.String() returns raw
	// hex, so no format verb is safe.
	log.Infof("Config: public_key=%s transport_discovery=%s log_level=%s cascade=%t transport=%t",
		conf.PK, conf.TransportDiscovery, conf.LogLevel, conf.Cascade != nil, conf.Transport != nil)
	sn, err := router.NewNode(ctx, conf)
	if err != nil {
		if ctx.Err() != nil {
			return nil
		}
		return fmt.Errorf("setup-node: create node: %w", err)
	}
	defer sn.Close() //nolint:errcheck

	collector := setupmetrics.NewCollector(setupmetrics.CollectorConfig{})
	if cfg.MetricsAddr != "" {
		_ = setupmetrics.NewVictoriaMetrics()
		metricsutil.ServeHTTPMetrics(ctx, log, cfg.MetricsAddr)
	}

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	// Cascade route-setup transport manager: STCPR transports labeled
	// "setup" reach visors directly, enabling route setup without DMSG.
	if conf.Transport != nil && conf.Cascade != nil {
		defer s.startCascade(runCtx, conf, sn, log, mLog)()
	}

	// Serve /health and /stats on the setup node's own dmsg client, as a second client with the
	// same PK gives "no associated listener".
	s.startDMSGHealth(runCtx, conf, sn, collector, log)

	if err := sn.Serve(runCtx, collector); err != nil {
		return fmt.Errorf("setup-node: serve: %w", err)
	}
	return nil
}

// startCascade returns what closes the transport manager, whose port a restart needs.
func (s *service) startCascade(
	ctx context.Context,
	conf *router.SetupConfig,
	sn *router.Node,
	log *logging.Logger,
	mLog *logging.MasterLogger,
) (stop func()) {
	tpLabel := transport.LabelSetup
	if conf.Transport.DefaultLabel != "" {
		tpLabel = transport.Label(conf.Transport.DefaultLabel)
	}

	snDmsgC := sn.DmsgClient()

	var tpdC transport.DiscoveryClient
	if conf.TransportDiscovery != "" {
		httpC, hcErr := getHTTPClient(snDmsgC, conf.TransportDiscovery)
		if hcErr != nil {
			log.WithError(hcErr).Warn("Failed to build TPD HTTP client — using mock")
			tpdC = transport.NewDiscoveryMock()
		} else {
			var tpdErr error
			tpdC, tpdErr = tpdclient.NewHTTP(
				conf.TransportDiscovery,
				conf.PK, conf.SK,
				httpC, "",
				mLog,
			)
			if tpdErr != nil {
				log.WithError(tpdErr).Warn("Failed to create TPD client — using mock")
				tpdC = transport.NewDiscoveryMock()
			}
		}
	} else {
		tpdC = transport.NewDiscoveryMock()
	}

	tpMConf := transport.ManagerConfig{
		PubKey:           conf.PK,
		SecKey:           conf.SK,
		DiscoveryClient:  tpdC,
		LogStore:         transport.InMemoryTransportLogStore(),
		Version:          buildinfo.Version(),
		ARTransportLimit: -1, // RSN never registers with AR
	}

	var arC addrresolver.APIClient
	if conf.Transport.AddressResolver != "" {
		httpC, hcErr := getHTTPClient(snDmsgC, conf.Transport.AddressResolver)
		if hcErr != nil {
			log.WithError(hcErr).Warn("Failed to build AR HTTP client — AR disabled")
		} else {
			// sn only forwards and never registers at the AR, so the v6 HTTP client is nil. The visor's
			// init_transport supplies it.
			arC, _ = addrresolver.NewHTTP( //nolint:errcheck
				conf.Transport.AddressResolver,
				conf.PK, conf.SK,
				httpC, nil, "", "",
				log, mLog,
			)
		}
	}

	eb := appevent.NewBroadcaster(log, 0)
	factory := network.ClientFactory{
		PK:         conf.PK,
		SK:         conf.SK,
		ListenAddr: conf.Transport.STCPRAddr,
		ARClient:   arC,
		EB:         eb,
		MLogger:    mLog,
	}

	tpM, tpErr := transport.NewManager(log, arC, eb, &tpMConf, factory)
	if tpErr != nil {
		log.WithError(tpErr).Warn("Failed to create transport manager — cascade disabled")
		return func() {}
	}
	tpM.InitClient(ctx, types.STCPR, 0)
	log.WithField("stcpr_addr", conf.Transport.STCPRAddr).
		WithField("label", tpLabel).
		Info("RSN transport manager started (STCPR)")
	sn.InitCascade(conf, tpM)
	return tpM.Close
}

func (s *service) startDMSGHealth(
	ctx context.Context,
	conf *router.SetupConfig,
	sn *router.Node,
	collector *setupmetrics.Collector,
	log *logging.Logger,
) {
	startedAt := time.Now()
	dmsgAddr := fmt.Sprintf("%s:%d", conf.PK.Hex(), dmsg.DefaultDmsgHTTPPort)

	mux := http.NewServeMux()
	mux.HandleFunc("/health", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		resp := httputil.HealthCheckResponse{
			ServiceName: "setup-node",
			BuildInfo:   buildinfo.Get(),
			StartedAt:   startedAt,
			DmsgAddr:    dmsgAddr,
			DmsgServers: sn.DmsgClient().ConnectedServersPK(),
		}
		json.NewEncoder(w).Encode(resp) //nolint:errcheck,gosec
	})
	mux.Handle("/stats", statsHandler(collector, deployment.Prod.SurveyWhitelist))

	snClient := sn.DmsgClient()
	// Put pprof and /debug/log on dmsg :80 behind the survey gate. WithDebug gates only /debug/,
	// so /stats has its own whitelist. The ring buffer needs no log file.
	rb := logging.RingBufferHooked(ctx, conf.LogHookLevel)
	handler := dmsghttp.WithDebug(mux, deployment.Prod.SurveyWhitelist, rb.Bytes)
	go func() {
		if err := dmsghttp.ListenAndServe(ctx, conf.SK, handler, nil,
			dmsg.DefaultDmsgHTTPPort, snClient, log); err != nil {
			log.WithError(err).Error("DMSG HTTP server stopped")
		}
	}()
	log.Infof("DMSG HTTP (health/stats/debug) available at %s", dmsgAddr)
}

// statsHandler serves route-setup metrics, restricted to the survey whitelist. Blanking keys
// did not work, as error strings carry them. /health stays public.
func statsHandler(collector *setupmetrics.Collector, whitelist []cipher.PubKey) http.Handler {
	gated := dmsghttp.WhitelistMiddleware(whitelist, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(collector.Snapshot()) //nolint:errcheck,gosec
	}))

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if dmsghttp.RemoteIsWhitelisted(r, whitelist) {
			gated.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		// A caller off the whitelist gets the aggregate and its own rows, which reveal nothing new to
		// it (see setupmetrics/own_view.go).
		json.NewEncoder(w).Encode(collector.SnapshotFor(remotePK(r), false)) //nolint:errcheck,gosec
	})
}

// remotePK reads the caller's key from a dmsg RemoteAddr "<pk>:<port>". The null key, on a
// parse failure, gets the aggregate only.
func remotePK(r *http.Request) cipher.PubKey {
	if r == nil {
		return cipher.PubKey{}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return cipher.PubKey{}
	}
	var pk cipher.PubKey
	if err := pk.Set(host); err != nil {
		return cipher.PubKey{}
	}
	return pk
}

// getHTTPClient returns a client for service, over dmsghttp through snDmsgC for dmsg:// URLs
// and plain for http(s).
func getHTTPClient(snDmsgC *dmsg.Client, service string) (*http.Client, error) {
	if service == "" {
		return nil, fmt.Errorf("service URL is empty")
	}
	var serviceURL dmsgcurl.URL
	if err := serviceURL.Fill(service); err != nil {
		return plainHTTPClient(), nil
	}
	if serviceURL.Scheme != "dmsg" {
		return plainHTTPClient(), nil
	}
	if snDmsgC == nil {
		return nil, fmt.Errorf("dmsg URL %q requires a DMSG client; none available", service)
	}
	return &http.Client{
		Transport: dmsghttp.MakeHTTPTransport(context.Background(), snDmsgC),
	}, nil
}

func plainHTTPClient() *http.Client {
	return &http.Client{
		Transport: &http.Transport{
			DisableKeepAlives: true,
			IdleConnTimeout:   5 * time.Second,
		},
	}
}
