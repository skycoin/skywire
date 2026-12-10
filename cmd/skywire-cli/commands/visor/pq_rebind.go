// Package clivisor cmd/skywire-cli/commands/visor/pq_rebind.go c4-vis-cli
//
// `visor pq rebind` replaces a visor's post-quantum binding through its
// offline recovery key (docs/design/pq-identity.md §5).
package clivisor

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"

	"github.com/spf13/cobra"

	internal "github.com/skycoin/skywire/cmd/skywire-cli/cliutil"
	clirpc "github.com/skycoin/skywire/cmd/skywire-cli/commands/rpc"
	"github.com/skycoin/skywire/pkg/cmdutil"
	"github.com/skycoin/skywire/pkg/pqbinding"
	"github.com/skycoin/skywire/pkg/pqidentity"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

var pqRebindCmd = &cobra.Command{
	Use:   "rebind --recovery <pq-recovery.json>",
	Short: "Replace this visor's post-quantum binding through its offline recovery key",
	Long: `Replace this visor's post-quantum binding through the recovery key its
current binding commits to (docs/design/pq-identity.md §5).

The command makes new PQ seeds and a new recovery key, signs the
replacement with the recovery key given by --recovery, and asks the visor
to send it to dmsg discovery. Once discovery accepts it the visor writes
the new seeds into its config, and the new recovery key replaces the file
given by --recovery. The recovery key never leaves this machine.

The new recovery key is written first, as <file>.next, and the old one is
kept until discovery confirms. If the command stops part way, run it again
with the same --recovery: it finds which key discovery now expects.

Use it when the PQ seeds were lost with the config, so discovery refuses
the visor's new binding, or to rotate the PQ keys.`,
	Args: cobra.NoArgs,
	Run: func(cmd *cobra.Command, _ []string) {
		if pqRecoveryPath == "" {
			internal.PrintFatalError(cmd.Flags(), errors.New("--recovery is required"))
		}
		recovery, err := pqidentity.RecoveryFileRead(pqRecoveryPath)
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
		if recovery.PK != pk {
			internal.PrintFatalError(cmd.Flags(), fmt.Errorf("%s is the recovery key of %s, not of this visor %s", pqRecoveryPath, recovery.PK, pk))
		}
		current, err := pqBindingFetch(cmd, pk)
		internal.Catch(cmd.Flags(), err)

		nextPath := pqRecoveryPath + ".next"
		if recovery.Digest != current.RecoveryDigest {
			// An earlier run may have stopped after discovery accepted its rebind.
			next, err := pqidentity.RecoveryFileRead(nextPath)
			if err != nil || next.Digest != current.RecoveryDigest {
				internal.PrintFatalError(cmd.Flags(), fmt.Errorf("%s: %w", pqRecoveryPath, pqbinding.ErrRebindRecoveryKey))
			}
			internal.Catch(cmd.Flags(), os.Rename(nextPath, pqRecoveryPath))
			cmdutil.Eprintf("Finished an earlier rebind: %s now holds the recovery key discovery expects.\n", pqRecoveryPath)
			recovery = next
			if own, err := rpcClient.PQBinding(); err == nil && own.SameContent(current) {
				r := pqBindingReportOf(current)
				internal.PrintOutput(cmd.Flags(), r, pqBindingText(r))
				return
			}
		}

		seeds, recoverySeed, err := pqidentity.SeedsGenerate()
		internal.Catch(cmd.Flags(), err)
		next, err := seeds.Unsigned(pk)
		internal.Catch(cmd.Flags(), err)
		rebind, err := pqbinding.RebindSign(recovery.Key, current, next)
		internal.Catch(cmd.Flags(), err)

		// A leftover .next does not match the current binding, so it was
		// never accepted and its key commits to nothing.
		if err := os.Remove(nextPath); err != nil && !errors.Is(err, fs.ErrNotExist) {
			internal.PrintFatalError(cmd.Flags(), err)
		}
		internal.Catch(cmd.Flags(), pqidentity.RecoveryFileWrite(nextPath, pk, recoverySeed))

		b, err := rpcClient.PQRebind(&visorapi.PQRebindIn{
			Seeds:             *seeds,
			Replaced:          rebind.Replaced,
			RecoveryKey:       rebind.RecoveryKey,
			RecoverySignature: rebind.RecoverySignature,
		})
		seedsNotStored := err != nil && strings.Contains(err.Error(), visorapi.ErrPQSeedsNotStored.Error())
		if err != nil && !seedsNotStored {
			internal.PrintFatalRPCError(cmd.Flags(), fmt.Errorf("discovery did not accept the rebind, %s is still current: %w", pqRecoveryPath, err))
		}
		internal.Catch(cmd.Flags(), os.Rename(nextPath, pqRecoveryPath))
		cmdutil.Eprintln(pqidentity.RecoveryNote(pqRecoveryPath))
		if seedsNotStored {
			cmdutil.Eprintf("Warning: %s. The visor publishes the new binding until it restarts. "+
				"Make the config writable and run this command again.\n", visorapi.ErrPQSeedsNotStored)
			b, err = rpcClient.PQBinding()
			if err != nil {
				internal.PrintFatalRPCError(cmd.Flags(), err)
			}
		}
		r := pqBindingReportOf(b)
		internal.PrintOutput(cmd.Flags(), r, pqBindingText(r))
	},
}
