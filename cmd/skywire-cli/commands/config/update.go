// Package cliconfig cmd/skywire-cli/commands/config/update.go c4-vis-cli
package cliconfig

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"strings"

	coinCipher "github.com/skycoin/skycoin/src/cipher"
	"github.com/spf13/cobra"

	"github.com/skycoin/skywire/deployment"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/dmsgc"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/skyenv"
	"github.com/skycoin/skywire/pkg/util/pathutil"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

func init() {
	// Only the root check. A host with no resolvable user — a js/wasm
	// instance with no $USER/$HOME, a container without a passwd entry — is
	// not root; panicking here took the whole binary down in init.
	if usrLvl, err := user.Current(); err == nil && usrLvl.Username == "root" {
		root = true
	}
	RootCmd.AddCommand(updateCmd)

	updateCmd.Flags().SortFlags = false
	updateCmd.Flags().BoolVarP(&updateEndpoints, "endpoints", "a", false, "update server endpoints")
	updateCmd.Flags().StringVar(&logLevel, "log-level", "", "level of logging in config")
	updateCmd.Flags().StringVarP(&serviceConfURL, "url", "b", deployment.ProdConf.Conf, "service config URL")
	updateCmd.Flags().StringVar(&setPublicAutoconnect, "public-autoconn", "", "change public autoconnect configuration")
	updateCmd.Flags().IntVar(&minHops, "set-minhop", -1, "change min hops value")
	updateCmd.PersistentFlags().StringVarP(&input, "input", "i", "", "path of input config file.")
	uHiddenFlags = append(uHiddenFlags, "input")
	updateCmd.PersistentFlags().StringVarP(&output, "output", "o", "", "config file to output")
	if root {
		if _, err := os.Stat(skyenv.SkywirePath + "/" + skyenv.ConfigJSON); err == nil {
			updateCmd.PersistentFlags().BoolVarP(&pkg, "pkg", "p", false, "update package config "+skyenv.SkywirePath+"/"+skyenv.ConfigJSON)
			uHiddenFlags = append(uHiddenFlags, "pkg")
		}
	}
	if !root {
		if _, err := os.Stat(visorconfig.HomePath() + "/" + skyenv.ConfigName); err == nil {
			updateCmd.PersistentFlags().BoolVarP(&usr, "user", "u", false, "update config at: $HOME/"+skyenv.ConfigName)
		}
	}

	for _, j := range uHiddenFlags {
		updateCmd.Flags().MarkHidden(j) //nolint:errcheck,gosec
	}

	updateCmd.AddCommand(hyperVisorUpdateCmd)
	hyperVisorUpdateCmd.Flags().SortFlags = false
	hyperVisorUpdateCmd.Flags().StringVarP(&addHypervisorPKs, "add-pks", "+", "", "public keys of hypervisors that should be added to this visor")
	hyperVisorUpdateCmd.Flags().BoolVarP(&resetHypervisor, "reset", "r", false, "resets hypervisor configuration")

	updateCmd.AddCommand(skySocksClientUpdateCmd)
	skySocksClientUpdateCmd.Flags().SortFlags = false
	skySocksClientUpdateCmd.Flags().StringVarP(&addSkysocksClientSrv, "add-server", "+", "", "add skysocks server address to skysock-client")
	skySocksClientUpdateCmd.Flags().BoolVarP(&resetSkysocksClient, "reset", "r", false, "reset skysocks-client configuration")

	updateCmd.AddCommand(skySocksServerUpdateCmd)
	skySocksServerUpdateCmd.Flags().SortFlags = false
	skySocksServerUpdateCmd.Flags().StringVarP(&skysocksWhitelist, "whitelist", "w", "", "comma-separated public keys allowed to connect (empty = allow all)")
	skySocksServerUpdateCmd.Flags().BoolVarP(&resetSkysocks, "reset", "r", false, "reset skysocks configuration")

	updateCmd.AddCommand(vpnClientUpdateCmd)
	vpnClientUpdateCmd.Flags().SortFlags = false
	vpnClientUpdateCmd.Flags().StringVarP(&setVPNClientKillswitch, "killsw", "x", "", "change killswitch status of vpn-client")
	vpnClientUpdateCmd.Flags().StringVar(&addVPNClientSrv, "add-server", "", "add server address to vpn-client")
	vpnClientUpdateCmd.Flags().BoolVarP(&resetVPNclient, "reset", "r", false, "reset vpn-client configurations")

	updateCmd.AddCommand(vpnServerUpdateCmd)
	vpnServerUpdateCmd.Flags().SortFlags = false
	vpnServerUpdateCmd.Flags().StringVarP(&addVPNServerWhitelist, "whitelist", "w", "", "comma-separated public keys allowed to connect (empty = allow all)")
	vpnServerUpdateCmd.Flags().StringVar(&setVPNServerSecure, "secure", "", "true (default) keeps vpn clients out of the local network of the vpn server, false lets them reach it")
	vpnServerUpdateCmd.Flags().StringVar(&setVPNServerAutostart, "autostart", "", "change autostart of vpn-server")
	vpnServerUpdateCmd.Flags().StringVar(&setVPNServerNetIfc, "netifc", "", "set default network interface")
	vpnServerUpdateCmd.Flags().BoolVarP(&resetVPNServer, "reset", "r", false, "reset vpn-server configurations")
}

var updateCmd = &cobra.Command{
	Use:   "update",
	Short: "Update a config file",
	Long: `Update an existing skywire config file in place.

The target file must already exist; use 'config gen' to create one. Select the
target with -i/--input (read from) and -o/--output (write to); when only one is
given it is used for both. -p/--pkg targets the package config and -u/--user the
$HOME config. With no flags the running visor's app/service config subcommands
(hv, sc, ss, vpnc, vpns) rewrite launcher app args; 'svc' refreshes the local
services-config.json from the bootstrap service.

Top-level flags update service endpoints (-a/--endpoints), the log level
(--log-level), public autoconnect (--public-autoconn true|false) and the routing
min-hops (--set-minhop). Passing -b/--url a value implies --endpoints.`,
	PreRunE: func(cmd *cobra.Command, _ []string) error {
		if cmd.Flags().Changed("log-level") {
			if _, err := logging.LevelFromString(logLevel); err != nil {
				return fmt.Errorf("--log-level: %w", err)
			}
		}
		if updateEndpoints && (serviceConfURL == "") {
			serviceConfURL = deployment.ProdConf.Conf
		}
		setDefaults()
		checkConfig()
		return nil
	},
	Run: func(cmd *cobra.Command, _ []string) {
		if cmd.Flags().Changed("url") {
			updateEndpoints = true
		}
		conf = initUpdate()
		if updateEndpoints {
			// Reuse the same fetch chain `config gen` uses: DMSG first (the
			// deployment is dmsg-only, so a plain http.Client can never reach
			// the conf service), then plain HTTP, then the embedded
			// services-config.json. Every branch leaves `services` populated,
			// so there is no nil to dereference below.
			fetchServiceConfig(logging.MustGetLogger("config-update"))
			applyServiceEndpoints(conf)
		}

		if cmd.Flags().Changed("log-level") {
			conf.LogLevel = logLevel
		}

		switch setPublicAutoconnect {
		case "true":
			conf.Transport.PublicAutoconnect = true
		case "false":
			conf.Transport.PublicAutoconnect = false
		case "":
			break
		default:
			logger.Fatal("Unrecognized public autoconnect value: ", setPublicAutoconnect)
		}
		if minHops >= 0 {
			conf.Routing.MinHops = uint16(minHops)
		}
		saveConfig(conf)
	},
}

// applyServiceEndpoints writes the service endpoints held in the package-level
// `services` (filled by fetchServiceConfig) into an EXISTING config.
//
// It mutates only the endpoint fields. It deliberately does NOT replace
// conf.Dmsg / conf.Transport / conf.Routing / conf.Launcher with fresh structs
// the way this code used to: those carry unrelated operator state — launcher
// apps and binary paths, the transport log store and stcpr/sudph/quic ports,
// the dmsg session count, carriers and protocol, min-hops — and `config update
// -a` (documented as "update server endpoints") must not silently discard it.
//
// Empty values are skipped rather than written, so a services payload that
// omits a field leaves the config's existing value alone instead of blanking
// it. The deployment is dmsg-only, so the plain-HTTP endpoint fields in
// services-config.json are all null today; the *_dmsg URLs are applied to the
// primary config fields exactly as `config gen` does.
func applyServiceEndpoints(conf *visorconfig.V1) {
	if conf.Dmsg == nil {
		conf.Dmsg = &dmsgc.DmsgConfig{}
	}
	if conf.Transport == nil {
		conf.Transport = &visorconfig.Transport{}
	}
	if conf.Routing == nil {
		conf.Routing = &visorconfig.Routing{}
	}
	if conf.Launcher == nil {
		conf.Launcher = &visorconfig.Launcher{}
	}

	setIfNotEmpty(&conf.Dmsg.Discovery, services.DmsgDiscovery)
	setIfNotEmpty(&conf.Transport.Discovery, services.TransportDiscovery)
	setIfNotEmpty(&conf.Transport.AddressResolver, services.AddressResolver)
	setIfNotEmpty(&conf.Routing.RouteFinder, services.RouteFinder)
	setIfNotEmpty(&conf.Launcher.ServiceDisc, services.ServiceDiscovery)
	setIfNotEmpty(&conf.ConfServiceDmsg, services.ConfDmsg)

	// Deployment services are dmsg-only: the dmsg:// URLs go into the primary
	// fields, mirroring configureServiceURLs() in gen.go.
	if services.DmsgEndpointsSet() {
		if servers := deployment.DmsgServerEntriesToDisc(services.DmsgServers); len(servers) > 0 && !conf.Dmsg.ServersOnly {
			conf.Dmsg.Servers = servers
		}
		setIfNotEmpty(&conf.Dmsg.Discovery, services.DmsgDiscoveryDmsg)
		setIfNotEmpty(&conf.Transport.Discovery, services.TransportDiscoveryDmsg)
		setIfNotEmpty(&conf.Transport.AddressResolver, services.AddressResolverDmsg)
		setIfNotEmpty(&conf.Routing.RouteFinder, services.RouteFinderDmsg)
		setIfNotEmpty(&conf.Launcher.ServiceDisc, services.ServiceDiscoveryDmsg)
	}

	if len(services.RouteSetupNodes) > 0 {
		conf.Routing.RouteSetupNodes = services.RouteSetupNodes
	}
	if len(services.TransportSetupPKs) > 0 {
		conf.Transport.TransportSetupPKs = services.TransportSetupPKs
	}
	if len(services.StunServers) > 0 {
		conf.StunServers = services.StunServers
	}
}

// setIfNotEmpty assigns v to *dst unless v is empty.
func setIfNotEmpty(dst *string, v string) {
	if v != "" {
		*dst = v
	}
}

func changeAppsConfig(conf *visorconfig.V1, appName string, argName string, argValue string) {
	var value any = argValue
	if argName == "--secure" || argName == "--killswitch" {
		value = argValue == "true"
	}
	for i, app := range conf.Launcher.Apps {
		if app.Name != appName {
			continue
		}
		args, err := visorconfig.AppArgsSet(app.Args, argName, value)
		if err != nil {
			logger.WithError(err).Fatal("Failed to set " + argName)
		}
		conf.Launcher.Apps[i].Args = args
	}
}

// resetAppsConfig drops the args of an app, but not the "app <name>" words that
// start an external one.
func resetAppsConfig(conf *visorconfig.V1, appName string) {
	apps := conf.Launcher.Apps
	for index := range apps {
		if apps[index].Name == appName {
			apps[index].Args = append([]string{}, appCommandWords(apps[index].Args)...)
		}
	}
}

func saveConfig(conf *visorconfig.V1) {
	// Save config to file.
	if err := conf.Flush(); err != nil {
		logger.WithError(err).Fatal("Failed to flush config to file.")
	}
	// Flush keeps the unknown keys of the file it overwrites. A separate
	// input file has its own, which this carries across.
	if input != "" && input != output {
		if err := unknownKeysCarryFrom(input, output); err != nil {
			logger.WithError(err).Warn("Could not keep the unrecognized keys of the input config")
		}
	}

	// Print results.
	j, err := json.Marshal(conf)
	if err != nil {
		logger.WithError(err).Fatal("Could not unmarshal json.")
	}
	logger.Infof("Updated file '%s' to: %s", output, configSecretsRedact(j))
}

// configSecretsRedact returns a config as indented JSON without its secrets.
// pq_seeds is secret material from older develop builds.
func configSecretsRedact(raw []byte) []byte {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var tree map[string]any
	if err := dec.Decode(&tree); err != nil {
		return nil
	}
	delete(tree, "pq_seeds")
	visorconfig.SecretsDelete(tree)
	out, err := json.MarshalIndent(tree, "", "\t")
	if err != nil {
		return nil
	}
	return out
}

func initUpdate() (conf *visorconfig.V1) {
	mLog := logging.NewMasterLogger()
	mLog.SetLevel(logging.InfoLevel)
	if input == "" {
		input = output
	}
	conf, ok := visorconfig.ReadFile(input)
	if ok != nil {
		mLog.WithError(ok).Fatal("Failed to parse config.")
	}
	cc, err := visorconfig.NewCommon(mLog, output, &conf.SK)
	if err != nil {
		mLog.WithError(ok).Fatal("Failed to regenerate config.")
	}
	conf.Common = cc
	return conf
}

func checkConfig() {
	//set default output filename
	if output == "" {
		output = skyenv.ConfigName
	}
	var err error
	if output, err = filepath.Abs(output); err != nil {
		logger.WithError(err).Fatal("Invalid config output.")
	}
	if _, err := os.Stat(output); err != nil {
		logger.WithError(err).Fatal("Invalid config output.")
	}
	if (input != output) && (input != "") {
		if input, err = filepath.Abs(input); err != nil {
			logger.WithError(err).Fatal("Invalid config input.")
		}
		if _, err := os.Stat(input); err != nil {
			logger.WithError(err).Fatal("Invalid config input.")
		}
	}
}

func setDefaults() {
	if (input != "") && (output == "") {
		output = input
	}
	if pkg {
		output = skyenv.SkywirePath + "/" + skyenv.ConfigJSON
		input = skyenv.SkywirePath + "/" + skyenv.ConfigJSON
	}
	if usr {
		output = visorconfig.HomePath() + "/" + skyenv.ConfigName
		input = visorconfig.HomePath() + "/" + skyenv.ConfigName
	}

}

var hyperVisorUpdateCmd = &cobra.Command{
	Use:   "hv",
	Short: "update hypervisor config",
	PreRun: func(_ *cobra.Command, _ []string) {
		setDefaults()
		checkConfig()
	},
	Run: func(_ *cobra.Command, _ []string) {
		conf = initUpdate()
		if resetHypervisor {
			conf.Hypervisors = []cipher.PubKey{}
		}
		if addHypervisorPKs != "" {
			keys := strings.SplitSeq(addHypervisorPKs, ",")
			for key := range keys {
				keyParsed, err := coinCipher.PubKeyFromHex(strings.TrimSpace(key))
				if err != nil {
					logger.WithError(err).Fatalf("Failed to parse hypervisor private key: %s.", key)
				}
				conf.Hypervisors = append(conf.Hypervisors, cipher.PubKey(keyParsed))
			}
		}
		saveConfig(conf)
	},
}

var skySocksClientUpdateCmd = &cobra.Command{
	Use:   "sc",
	Short: "update skysocks-client config",
	PreRun: func(_ *cobra.Command, _ []string) {
		setDefaults()
		checkConfig()
	},
	Run: func(_ *cobra.Command, _ []string) {
		conf = initUpdate()
		if resetSkysocksClient {
			resetAppsConfig(conf, "skysocks-client")
		}
		if addSkysocksClientSrv != "" {
			keyParsed, err := coinCipher.PubKeyFromHex(strings.TrimSpace(addSkysocksClientSrv))
			if err != nil {
				logger.WithError(err).Fatalf("Failed to parse public key: %s.", addSkysocksClientSrv)
			}
			changeAppsConfig(conf, "skysocks-client", "--srv", keyParsed.Hex())
		}
		saveConfig(conf)
	},
}

var skySocksServerUpdateCmd = &cobra.Command{
	Use:   "ss",
	Short: "update skysocks-server config",
	PreRun: func(_ *cobra.Command, _ []string) {
		setDefaults()
		checkConfig()
	},
	Run: func(_ *cobra.Command, _ []string) {

		conf = initUpdate()
		if resetSkysocks {
			resetAppsConfig(conf, "skysocks")
		}
		if skysocksWhitelist != "" {
			changeAppsConfig(conf, "skysocks", "--whitelist", skysocksWhitelist)
		}
		saveConfig(conf)
	},
}

var vpnClientUpdateCmd = &cobra.Command{
	Use:   "vpnc",
	Short: "update vpn-client config",
	PreRun: func(_ *cobra.Command, _ []string) {
		setDefaults()
		checkConfig()
	},
	Run: func(_ *cobra.Command, _ []string) {
		conf = initUpdate()
		if resetVPNclient {
			resetAppsConfig(conf, "vpn-client")
		}
		switch setVPNClientKillswitch {
		case "true":
			changeAppsConfig(conf, "vpn-client", "--killswitch", setVPNClientKillswitch)
		case "false":
			changeAppsConfig(conf, "vpn-client", "--killswitch", setVPNClientKillswitch)
		case "":
			break
		default:
			logger.Fatal("Unrecognized killswitch value: ", setVPNClientKillswitch)
		}
		if addVPNClientSrv != "" {
			keyParsed, err := coinCipher.PubKeyFromHex(strings.TrimSpace(addVPNClientSrv))
			if err != nil {
				logger.WithError(err).Fatalf("Failed to parse hypervisor private key: %s.", addVPNClientSrv)
			}
			changeAppsConfig(conf, "vpn-client", "--srv", keyParsed.Hex())
		}
		saveConfig(conf)
	},
}

var vpnServerUpdateCmd = &cobra.Command{
	Use:   "vpns",
	Short: "update vpn-server config",
	PreRun: func(_ *cobra.Command, _ []string) {
		setDefaults()
		checkConfig()
	},
	Run: func(_ *cobra.Command, _ []string) {
		conf = initUpdate()
		if resetVPNServer {
			resetAppsConfig(conf, "vpn-server")
		}
		if addVPNServerWhitelist != "" {
			changeAppsConfig(conf, "vpn-server", "--whitelist", addVPNServerWhitelist)
		}
		if setVPNServerNetIfc != "" {
			changeAppsConfig(conf, "vpn-server", "--netifc", setVPNServerNetIfc)
		}
		switch setVPNServerSecure {
		case "true":
			changeAppsConfig(conf, "vpn-server", "--secure", setVPNServerSecure)
		case "false":
			changeAppsConfig(conf, "vpn-server", "--secure", setVPNServerSecure)
		case "":
			break
		default:
			logger.Fatal("Unrecognized vpn server secure value: ", setVPNServerSecure)
		}
		switch setVPNServerAutostart {
		case "true":
			for i, app := range conf.Launcher.Apps {
				if app.Name == "vpn-server" {
					conf.Launcher.Apps[i].AutoStart = true
				}
			}
		case "false":
			for i, app := range conf.Launcher.Apps {
				if app.Name == "vpn-server" {
					conf.Launcher.Apps[i].AutoStart = false
				}
			}
		case "":
			break
		default:
			logger.Fatal("Unrecognized vpn server autostart value: ", setVPNServerAutostart)
		}
		saveConfig(conf)
	},
}

// unknownKeysCarryFrom adds the keys of the config at from that this build
// has no field for to the config at to.
func unknownKeysCarryFrom(from, to string) error {
	prior, err := os.ReadFile(from) //nolint:gosec // the operator's own config
	if err != nil {
		return err
	}
	written, err := os.ReadFile(to) //nolint:gosec // the config just written
	if err != nil {
		return err
	}
	merged, err := visorconfig.UnknownKeysCarry(prior, written)
	if err != nil {
		return err
	}
	var indented bytes.Buffer
	if err := json.Indent(&indented, merged, "", "\t"); err != nil {
		return err
	}
	return pathutil.FileReplace(to, indented.Bytes(), 0o640) // same mode as Common.flush
}
