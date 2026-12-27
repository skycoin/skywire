// Package clisshd cmd/skywire-cli/commands/sshd/sshd.go c4-vis-cli
//
// `sshd`, an OpenSSH-like server over skywire identity wrapping pty.Host's TCP entry. It
// is TCP only, uses the visor SK by default and needs a whitelist.
package clisshd

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"

	"github.com/spf13/cobra"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/cmdutil"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/pty"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

// jsonDecode is a tiny wrapper over encoding/json that doesn't
// require importing dmsgpty's codec alias just for this one call.
func jsonDecode(r io.Reader, v any) error {
	return json.NewDecoder(r).Decode(v)
}

// Flags.
var (
	sshdListen     string
	sshdSKFromConf string
	sshdAllow      []string
	sshdConfPath   string
	sshdLog        string
)

func init() {
	RootCmd.Flags().SortFlags = false
	RootCmd.Flags().StringVarP(&sshdListen, "listen", "l", ":2022",
		"TCP listen address (e.g. :2022, 0.0.0.0:2022, 127.0.0.1:2022)")
	RootCmd.Flags().StringVar(&sshdSKFromConf, "sk-from-visor", "",
		"path to a skywire-config.json whose .sk we use as the server identity; empty means try the default "+visorconfig.SkywireConfig())
	RootCmd.Flags().StringSliceVar(&sshdAllow, "allow", nil,
		"comma-separated client PKs that may connect (authorized_keys equivalent); merged with --conf's whitelist if both are set")
	RootCmd.Flags().StringVarP(&sshdConfPath, "conf", "c", "",
		"optional dmsgpty config.json with whitelist + identity; --allow + --sk-from-visor override matching fields")
	RootCmd.Flags().StringVar(&sshdLog, "log-level", "info",
		"log level: trace|debug|info|warn|error")
}

// RootCmd is `skywire cli pty host`, the OpenSSH-like server. --listen is Port and
// --allow is authorized_keys.
var RootCmd = &cobra.Command{
	Use:   "sshd",
	Short: "Run a direct-TCP pty-subsystem server (peers connect by PK)",
	Long: `skywire cli pty host — OpenSSH-equivalent server over skywire identity.

Binds a TCP port and serves the dmsgpty protocol over it, gated by an
XK noise handshake against this server's PK + a whitelist of client
PKs. The protocol underneath is identical to the dmsg-overlay
dmsgpty-host; sshd is the discoverable, ssh-shaped surface over the
direct-TCP entry point.

Use this when:
  - You want a peer-to-peer remote shell that doesn't require running
    a full skywire visor on the server (or that runs ALONGSIDE one,
    sharing the visor's PK without contending for the dmsg-disc entry).
  - You have direct IP reachability to the server and want lower
    latency than the dmsg overlay path.
  - You're scripting ssh-like access into your skywire fleet.

Use the visor's embedded pty.ssh_listen field instead when:
  - You want the same port served by your already-running visor.
  - You want the dmsg-overlay path AND the TCP path on the same
    process (sshd is TCP-only by design).

Examples:
  # Run on :2022 with two PKs allowed, identity from default visor config:
  skywire cli pty host --listen :2022 --allow 02f9...,03d1...

  # Use a non-default visor config for the server identity:
  skywire cli pty host --listen :2022 --sk-from-visor /etc/skywire/skywire.json --allow 02f9...

  # Use a standalone dmsgpty config.json for both identity AND whitelist:
  skywire cli pty host --listen :2022 --conf /etc/skywire/pty.json`,
	SilenceErrors:         true,
	SilenceUsage:          true,
	DisableSuggestions:    true,
	DisableFlagsInUseLine: true,
	RunE: func(cmd *cobra.Command, _ []string) error {
		if sshdListen == "" {
			return fmt.Errorf("pty host: --listen is required")
		}

		log := logging.MustGetLogger("sshd")
		lvl, err := logging.LevelFromString(sshdLog)
		if err != nil {
			return fmt.Errorf("pty host: --log-level: %w", err)
		}
		logging.SetLevel(lvl)

		// Resolve the server identity (host key) from --sk-from-visor, else --conf's .sk, else
		// the default visor config's .sk.
		sk, err := resolveServerSK(sshdConfPath, sshdSKFromConf)
		if err != nil {
			return err
		}
		pk, err := sk.PubKey()
		if err != nil {
			return fmt.Errorf("pty host: derive PK from SK: %w", err)
		}

		// Build the whitelist. --allow is the inline form; --conf
		// supplies the file-based form; both are unioned.
		wl, wlSize, err := buildSshdWhitelist(sshdConfPath, sshdAllow)
		if err != nil {
			return err
		}

		// A standalone TCP host passes a nil dmsg.Client, which pkg/dmsg/dmsgpty/host_tcp.go
		// guards against (#2569).
		host := pty.NewHost(nil, wl)

		ctx, cancel := cmdutil.SignalContext(context.Background(), log)
		defer cancel()

		log.WithField("addr", sshdListen).
			WithField("pk", pk.String()).
			WithField("whitelist_size", wlSize).
			Info("pty host: listening")

		var wg sync.WaitGroup
		wg.Add(1)
		errCh := make(chan error, 1)
		go func() {
			defer wg.Done()
			errCh <- host.ListenAndServeTCP(ctx, sshdListen, pk, sk)
		}()

		select {
		case <-ctx.Done():
			log.Info("pty host: shutting down on signal")
		case err := <-errCh:
			if err != nil {
				return fmt.Errorf("pty host: listen %s: %w", sshdListen, err)
			}
		}
		wg.Wait()
		return nil
	},
}

// resolveServerSK reads .sk from skFromConfPath if set, else from confPath if non-empty,
// else from the default skywire-config.json.
func resolveServerSK(confPath, skFromConfPath string) (cipher.SecKey, error) {
	var zero cipher.SecKey
	if skFromConfPath == "" && confPath != "" {
		c, err := readDmsgptyConf(confPath)
		if err == nil && c.SK != "" {
			var sk cipher.SecKey
			if err := sk.Set(c.SK); err != nil {
				return zero, fmt.Errorf("pty host: --conf %s sk invalid: %w", confPath, err)
			}
			return sk, nil
		}
	}
	path := skFromConfPath
	if path == "" {
		path = visorconfig.SkywireConfig()
	}
	conf, err := visorconfig.ReadFile(path)
	if err != nil {
		return zero, fmt.Errorf("pty host: read visor config %s: %w (use --sk-from-visor or --conf)", path, err)
	}
	if conf.SK == zero {
		return zero, fmt.Errorf("pty host: visor config %s has empty SK", path)
	}
	return conf.SK, nil
}

// buildSshdWhitelist merges --allow and --conf into an in-memory whitelist that is never
// written back. It errors if empty, so an open server is never started.
func buildSshdWhitelist(confPath string, inline []string) (pty.Whitelist, int, error) {
	keys := make(map[cipher.PubKey]struct{})

	if confPath != "" {
		c, err := readDmsgptyConf(confPath)
		if err != nil {
			return nil, 0, fmt.Errorf("pty host: --conf %s: %w", confPath, err)
		}
		for _, s := range c.WL {
			s = strings.TrimSpace(s)
			if s == "" {
				continue
			}
			var pk cipher.PubKey
			if err := pk.Set(s); err != nil {
				return nil, 0, fmt.Errorf("pty host: --conf %s: invalid pk %q: %w", confPath, s, err)
			}
			keys[pk] = struct{}{}
		}
	}

	for _, raw := range inline {
		for s := range strings.SplitSeq(raw, ",") {
			s = strings.TrimSpace(s)
			if s == "" {
				continue
			}
			var pk cipher.PubKey
			if err := pk.Set(s); err != nil {
				return nil, 0, fmt.Errorf("pty host: --allow %q invalid: %w", s, err)
			}
			keys[pk] = struct{}{}
		}
	}

	if len(keys) == 0 {
		return nil, 0, fmt.Errorf("pty host: refusing to start with an empty whitelist (use --allow <pk>,... or --conf <path>)")
	}

	// Materialize into an in-memory whitelist.
	pks := make([]cipher.PubKey, 0, len(keys))
	for pk := range keys {
		pks = append(pks, pk)
	}
	wl := pty.NewMemoryWhitelist()
	if err := wl.Add(pks...); err != nil {
		return nil, 0, fmt.Errorf("pty host: build whitelist: %w", err)
	}
	return wl, len(pks), nil
}

// readDmsgptyConf reads a standalone dmsgpty config.json. Wraps
// the public DefaultConfig to avoid duplicating the JSON shape.
func readDmsgptyConf(path string) (pty.Config, error) {
	f, err := os.Open(path) //nolint:gosec
	if err != nil {
		return pty.Config{}, err
	}
	defer f.Close() //nolint:errcheck
	conf := pty.DefaultConfig()
	if err := jsonDecode(f, &conf); err != nil {
		return pty.Config{}, err
	}
	return conf, nil
}
