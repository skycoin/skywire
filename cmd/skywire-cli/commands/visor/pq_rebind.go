// Package clivisor cmd/skywire-cli/commands/visor/pq_rebind.go c4-vis-cli
//
// `visor pq rebind` replaces a visor's post-quantum binding with a recovery
// seed brought back from a config backup (docs/design/pq-identity.md §5).
package clivisor

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"

	internal "github.com/skycoin/skywire/cmd/skywire-cli/cliutil"
	clirpc "github.com/skycoin/skywire/cmd/skywire-cli/commands/rpc"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/cmdutil"
	"github.com/skycoin/skywire/pkg/pqbinding"
	"github.com/skycoin/skywire/pkg/pqidentity"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

var pqRebindCmd = &cobra.Command{
	Use:   "rebind --recovery <config-backup.json>",
	Short: "Replace this visor's post-quantum binding with a recovery seed from a config backup",
	Long: `Replace this visor's post-quantum binding through the recovery key its
current binding commits to (docs/design/pq-identity.md §5).

The visor rebinds by itself when its own config holds that recovery seed.
Use this command when it does not, with --recovery naming a visor config, or
a backup of one, that does. The command makes new PQ seeds and a new
recovery seed, signs the replacement on this machine, and asks the visor to
send it to dmsg discovery. The visor writes the new seeds into its config
before sending, and puts the old ones back if discovery refuses.

Signing with SLH-DSA takes a few seconds.`,
	Args: cobra.NoArgs,
	Run: func(cmd *cobra.Command, _ []string) {
		if pqRecoveryPath == "" {
			internal.PrintFatalError(cmd.Flags(), errors.New("--recovery is required"))
		}
		backupPK, backup, err := pqConfigSeedsRead(pqRecoveryPath)
		internal.Catch(cmd.Flags(), err)
		rpcClient, err := clirpc.Client(cmd.Flags())
		if err != nil {
			cmdutil.Exit(1)
		}
		overview, err := rpcClient.Overview()
		if err != nil {
			internal.PrintFatalRPCError(cmd.Flags(), err)
		}
		pk := overview.PubKey
		if backupPK != pk {
			internal.PrintFatalError(cmd.Flags(), fmt.Errorf("%s is the config of %s, not of this visor %s", pqRecoveryPath, backupPK, pk))
		}
		chain, id, err := pqChainFetch(cmd, pk)
		internal.Catch(cmd.Flags(), err)
		current := chain.Current()
		if own, err := rpcClient.PQBinding(); err == nil && own.SameContent(current) {
			cmdutil.Eprintln("Discovery already holds this visor's binding.")
			r := pqBindingReport{ID: id.Hex(), IDBase32: id.DNSLabel(), Rebinds: len(chain.Rebinds), Verified: true, Binding: current}
			internal.PrintOutput(cmd.Flags(), r, pqBindingText(r))
			return
		}
		key, err := backup.RecoveryKeyFor(current.Recovery())
		if err != nil {
			internal.PrintFatalError(cmd.Flags(), fmt.Errorf("%s: %w", pqRecoveryPath, err))
		}

		seeds, err := pqidentity.SeedsGenerate()
		internal.Catch(cmd.Flags(), err)
		next, err := seeds.Unsigned(pk)
		internal.Catch(cmd.Flags(), err)
		cmdutil.Eprintln("Signing the rebind with the SLH-DSA recovery key...")
		rebind, err := pqbinding.RebindSign(key, current, next)
		internal.Catch(cmd.Flags(), err)

		b, err := rpcClient.PQRebind(&visorapi.PQRebindIn{
			Seeds:             *seeds,
			Replaced:          rebind.Replaced,
			RecoveryAlgorithm: rebind.RecoveryAlgorithm,
			RecoveryKey:       rebind.RecoveryKey,
			RecoverySignature: rebind.RecoverySignature,
		})
		seedsNotStored := err != nil && strings.Contains(err.Error(), visorapi.ErrPQSeedsNotStored.Error())
		if err != nil && !seedsNotStored {
			internal.PrintFatalRPCError(cmd.Flags(), fmt.Errorf("discovery did not accept the rebind: %w", err))
		}
		if seedsNotStored {
			cmdutil.Eprintf("Warning: %s. The visor publishes the new binding until it restarts. "+
				"Make the config writable and run this command again.\n", visorapi.ErrPQSeedsNotStored)
			if b, err = rpcClient.PQBinding(); err != nil {
				internal.PrintFatalRPCError(cmd.Flags(), err)
			}
		}
		r := pqBindingReport{ID: id.Hex(), IDBase32: id.DNSLabel(), Rebinds: len(chain.Rebinds) + 1, Verified: b.Verify() == nil, Binding: b}
		internal.PrintOutput(cmd.Flags(), r, pqBindingText(r))
	},
}

// pqConfigSeedsRead reads the public key and the PQ seeds of a visor config.
func pqConfigSeedsRead(path string) (cipher.PubKey, *pqidentity.Seeds, error) {
	raw, err := os.ReadFile(path) //nolint:gosec // the operator's own config backup
	if err != nil {
		return cipher.PubKey{}, nil, err
	}
	var conf struct {
		PK      cipher.PubKey     `json:"pk"`
		PQSeeds *pqidentity.Seeds `json:"pq_seeds"`
	}
	if err := json.Unmarshal(raw, &conf); err != nil {
		return cipher.PubKey{}, nil, fmt.Errorf("%s: %w", path, err)
	}
	if conf.PQSeeds == nil {
		return cipher.PubKey{}, nil, fmt.Errorf("%s holds no pq_seeds", path)
	}
	return conf.PK, conf.PQSeeds, nil
}
