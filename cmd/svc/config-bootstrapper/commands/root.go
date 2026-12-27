// Package commands cmd/svc/config-bootstrapper/commands/root.go c4-net-discovery
package commands

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"strings"

	"github.com/0magnet/calvin"
	"github.com/spf13/cobra"

	"github.com/skycoin/skywire/deployment"
	"github.com/skycoin/skywire/pkg/buildinfo"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/cmdutil"
	"github.com/skycoin/skywire/pkg/deployment/conf/api"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/metricsutil"
	"github.com/skycoin/skywire/pkg/svcmode"
)

var (
	addr           string
	tag            string
	stunPath       string
	domain         string
	dmsgDisc       string
	dmsgDiscDmsg   string
	sk             cipher.SecKey
	keyFile        string
	dmsgPort       uint16
	dmsgServerType string
	pprofAddr      string
	mode           string
)

// generateExamples creates example responses from actual struct types
func generateExamples() string {
	exPK1 := "02a49bc0aa1b5b78f638e9189be4c5d699e6d1358472d8a47f4c20daacd672d7e5"
	exPK2 := "03b160fa44bac22cae9f7eb1311f1648aaab962e1e55d8d9a22a9586ded871eb5e"

	// GET /health - api.HealthCheckResponse
	healthExample := map[string]any{
		"build_info": map[string]any{
			"version": "v1.3.29",
			"commit":  "abc1234",
			"date":    "2024-01-15T10:30:00Z",
		},
		"started_at":   "2024-01-15T10:00:00Z",
		"dmsg_address": exPK1 + ":80",
	}

	// GET / - visorconfig.Services (partial, key fields shown). Deployment
	// services are dmsg-only; the example pulls the real dmsg:// URLs from the
	// embedded services-config.json (deployment.Prod) — the single source of
	// truth — rather than hardcoding any URL.
	servicesExample := map[string]any{
		"dmsg_discovery":      deployment.Prod.DmsgDiscoveryDmsg,
		"transport_discovery": deployment.Prod.TransportDiscoveryDmsg,
		"address_resolver":    deployment.Prod.AddressResolverDmsg,
		"route_finder":        deployment.Prod.RouteFinderDmsg,
		"service_discovery":   deployment.Prod.ServiceDiscoveryDmsg,
		"route_setup_nodes":   []string{exPK1, exPK2},
		"stun_servers":        []string{"stun.l.google.com:19302"},
		"transport_setup":     []string{exPK1},
	}

	return fmt.Sprintf(`
Response Examples (from actual struct types):

GET /health - api.HealthCheckResponse
%s

GET / - visorconfig.Services
%s`,
		cmdutil.ExampleJSON(healthExample),
		cmdutil.ExampleJSON(servicesExample))
}

func init() {
	RootCmd.Flags().StringVarP(&addr, "addr", "a", ":9082", "address to bind to\n\r")
	RootCmd.Flags().StringVar(&pprofAddr, "pprof", "", "address to bind pprof debug server (e.g. localhost:6060)")
	RootCmd.Flags().StringVar(&tag, "tag", "config_bootstrapper", "logging tag\n\r")
	RootCmd.Flags().StringVarP(&stunPath, "config", "c", "./config.json", "config file of this service\n\r")
	RootCmd.Flags().StringVarP(&domain, "domain", "d", "skywire.skycoin.com", "the domain of the endpoints\n\r")
	RootCmd.Flags().StringVarP(&dmsgDisc, "dmsg-disc", "D", "", "plain-HTTP url of dmsg-discovery (deprecated; leave empty for dmsg-only)\n\r")
	RootCmd.Flags().StringVar(&dmsgDiscDmsg, "dmsg-disc-dmsg", dmsg.DiscAddr(), "dmsg-PK url of dmsg-discovery (default: embedded prod)\n\r")
	RootCmd.Flags().Var(&sk, "sk", "dmsg secret key\n\r")
	RootCmd.Flags().StringVar(&keyFile, "keyfile", "", "path to file containing secret key (auto-generated if missing)\n\r")
	RootCmd.Flags().Uint16Var(&dmsgPort, "dmsg-port", dmsg.DefaultDmsgHTTPPort, "dmsg port value\n\r")
	RootCmd.Flags().SetNormalizeFunc(cmdutil.LegacySvcFlagNormalizer)
	RootCmd.Flags().StringVar(&dmsgServerType, "dmsg-server-type", "", "type of dmsg server on dmsghttp handler")
	RootCmd.Flags().StringVar(&mode, "mode", "", "listener mode: http|dmsg|dual (default dmsg if --sk, else http)")
}

// RootCmd contains the root command
var RootCmd = &cobra.Command{
	Use: func() string {
		return strings.Split(filepath.Base(strings.ReplaceAll(strings.ReplaceAll(fmt.Sprintf("%v", os.Args), "[", ""), "]", "")), " ")[0]
	}(),
	Short: "Config Bootstrap Server for skywire",
	Long: calvin.AsciiFont("config-bootstrapper") + `
Config Bootstrap Server - provides initial configuration for visors.

Production: ` + deployment.ProdConf.Conf + `

HTTP Endpoints:
  GET  /health     Health check
  GET  /           Bootstrap configuration (services URLs, keys, etc.)
  GET  /dmsghttp   DMSG HTTP configuration
` + generateExamples(),
	SilenceErrors:         true,
	SilenceUsage:          true,
	DisableSuggestions:    true,
	DisableFlagsInUseLine: true,
	Version:               buildinfo.Version(),
	Run: func(_ *cobra.Command, _ []string) {
		var listenErr error
		defer func() {
			if listenErr != nil {
				cmdutil.Exit(1) // after the cleanup, so that a service manager restarts it
			}
		}()

		if _, err := buildinfo.Get().WriteTo(cmdutil.Stdout()); err != nil {
			log.Printf("Failed to output build info: %v", err)
		}

		logger := logging.MustGetLogger(tag)

		metricsutil.ServePProf(logger, pprofAddr, "config-bootstrapper")

		config := readConfig(logger, stunPath)

		if keyFile != "" {
			if err := cipher.LoadOrGenerateKey(keyFile, &sk); err != nil {
				logger.Fatal("Failed to load keyfile: ", err)
			}
		}
		pk, err := sk.PubKey()
		if err != nil {
			logger.WithError(err).Warn("No SecKey found. Skipping serving on dmsghttp.")
		}

		var dmsgAddr string
		if !pk.Null() {
			dmsgAddr = fmt.Sprintf("%s:%d", pk.Hex(), dmsgPort)
		}

		conAPI := api.New(logger, config, domain, dmsgAddr)

		ctx, cancel := cmdutil.SignalContext(context.Background(), logger)
		defer cancel()

		resolvedMode, err := svcmode.ResolveMode(mode, !sk.Null())
		if err != nil {
			logger.WithError(err).Fatal("invalid --mode")
		}

		h, err := svcmode.Start(ctx, svcmode.Config{
			Mode:                resolvedMode,
			HTTPAddr:            addr,
			Handler:             conAPI,
			PK:                  pk,
			SK:                  sk,
			DmsgPort:            dmsgPort,
			DmsgDiscovery:       dmsgDisc,
			DmsgDiscoveryDmsg:   dmsgDiscDmsg,
			DmsgServerType:      dmsgServerType,
			EmbeddedDmsgServers: dmsg.Prod.DmsgServers,
			SurveyWhitelist:     deployment.Prod.SurveyWhitelist,
			Log:                 logger,
		})
		if err != nil {
			logger.WithError(err).Fatal("failed to start listeners")
		}
		defer h.Close()

		// Publish the services config as a CXO feed signed by this service's
		// key, so visors follow deployment key changes without a release.
		if h.DmsgClient != nil {
			sp, err := api.StartServicesCXOPublisher(ctx, conAPI, h.DmsgClient, sk, logger)
			if err != nil {
				logger.WithError(err).Warn("CXO services publisher not started")
			} else {
				defer sp.Close() //nolint:errcheck
			}
		}

		select {
		case <-ctx.Done():
		case listenErr = <-h.Errors():
			logger.WithError(listenErr).Error("listener failed")
			cancel()
		}

		conAPI.Close()
	},
}

func readConfig(log *logging.Logger, confPath string) (config api.Config) {
	f, err := os.Open(confPath) //nolint:gosec
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			log.WithField("filepath", confPath).
				Info("Config file not found, using embedded defaults.")
			return api.Config{}
		}
		log.WithError(err).
			WithField("filepath", confPath).
			Fatal("Failed to read config file.")
	}
	defer func() {
		if err := f.Close(); err != nil {
			log.WithError(err).Fatal("Closing config file resulted in error.")
		}
	}()

	raw, err := io.ReadAll(f)
	if err != nil {
		log.WithError(err).Fatal("Failed to read in config.")
	}
	conf := api.Config{}

	if err := json.Unmarshal(raw, &conf); err != nil {
		log.WithError(err).Fatal("failed to convert config into json.")
	}

	return conf
}

// Execute executes root CLI command.
func Execute() {
	cmdutil.RunRoot(RootCmd)
}
