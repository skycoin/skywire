// Package clivisor cmd/skywire-cli/commands/visor/pq.go c4-vis-cli
//
// `visor pq` shows post-quantum bindings (docs/design/pq-identity.md §5):
// this visor's own, or another key's as dmsg discovery holds it.
package clivisor

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	internal "github.com/skycoin/skywire/cmd/skywire-cli/cliutil"
	clirpc "github.com/skycoin/skywire/cmd/skywire-cli/commands/rpc"
	"github.com/skycoin/skywire/deployment"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/cmdutil"
	"github.com/skycoin/skywire/pkg/dmsg/disc"
	"github.com/skycoin/skywire/pkg/pqbinding"
)

var (
	pqDiscoveryURL  string
	pqRecoveryPath  string
	pqDiscoveryHelp = "dmsg discovery url"
)

// pqCommandsAdd adds the pq commands to RootCmd.
func pqCommandsAdd() {
	pqCheckCmd.Flags().StringVar(&pqDiscoveryURL, "url", deployment.Prod.DmsgDiscovery, pqDiscoveryHelp)
	pqHistoryCmd.Flags().StringVar(&pqDiscoveryURL, "url", deployment.Prod.DmsgDiscovery, pqDiscoveryHelp)
	pqRebindCmd.Flags().StringVar(&pqDiscoveryURL, "url", deployment.Prod.DmsgDiscovery, pqDiscoveryHelp+"; the visor sends the rebind to its own discovery, which must be this one")
	pqRebindCmd.Flags().StringVar(&pqRecoveryPath, "recovery", "", "path to the pq-recovery.json the current binding commits to")
	pqCmd.AddCommand(pqBindingCmd, pqCheckCmd, pqHistoryCmd, pqRebindCmd)
	RootCmd.AddCommand(pqCmd)
}

// pqBindingReport is the JSON output of the binding commands.
type pqBindingReport struct {
	ID       string             `json:"id"`
	IDBase32 string             `json:"id_base32"`
	Verified bool               `json:"verified"`
	Binding  *pqbinding.Binding `json:"binding"`
}

func pqBindingText(r pqBindingReport) string {
	b := r.Binding
	var s strings.Builder
	fmt.Fprintf(&s, "pk                %s\n", b.PK)
	fmt.Fprintf(&s, "id                %s\n", r.ID)
	fmt.Fprintf(&s, "id base32         %s\n", r.IDBase32)
	fmt.Fprintf(&s, "label             %s\n", b.Label)
	fmt.Fprintf(&s, "ml-kem-768 key    %d bytes\n", len(b.MLKEMKey))
	fmt.Fprintf(&s, "ml-dsa-65 key     %d bytes\n", len(b.MLDSAKey))
	fmt.Fprintf(&s, "recovery digest   %s\n", b.RecoveryDigest)
	fmt.Fprintf(&s, "content hash      %s\n", b.ContentHash())
	fmt.Fprintf(&s, "signatures valid  %t (secp256k1 and ML-DSA self-signature)\n", r.Verified)
	return s.String()
}

func pqBindingReportOf(b *pqbinding.Binding) pqBindingReport {
	id := b.ID()
	return pqBindingReport{ID: id.Hex(), IDBase32: id.DNSLabel(), Verified: b.Verify() == nil, Binding: b}
}

// pqBindingFetch fetches the binding dmsg discovery holds for pk and checks it.
func pqBindingFetch(cmd *cobra.Command, pk cipher.PubKey) (*pqbinding.Binding, error) {
	body, err := clirpc.FetchServiceURL(cmd.Flags(), fmt.Sprintf("%s/dmsg-discovery/pq-binding/%s", pqDiscoveryURL, pk.Hex()))
	if err != nil {
		return nil, err
	}
	var b pqbinding.Binding
	if err := json.Unmarshal(body, &b); err != nil {
		return nil, err
	}
	if b.PK != pk {
		return nil, fmt.Errorf("discovery returned a binding for %s, not %s", b.PK, pk)
	}
	if err := b.Verify(); err != nil {
		return nil, fmt.Errorf("the binding for %s does not verify: %w", pk, err)
	}
	return &b, nil
}

var pqCmd = &cobra.Command{
	Use:   "pq",
	Short: "Post-quantum identity bindings",
	Long: `Post-quantum identity bindings (docs/design/pq-identity.md).

Each visor binds an ML-KEM-768 key, an ML-DSA-65 key and the digest of an
offline recovery key to its public key, and publishes the binding in its
dmsg discovery entry. The seeds live in the visor config as pq_seeds, and
the recovery key in pq-recovery.json, meant to be moved offline. Discovery
keeps the first binding for each key and replaces it only through a rebind
signed by the recovery key.

The ID is the hash of the keys. It is not used as an address yet.`,
}

var pqBindingCmd = &cobra.Command{
	Use:   "binding",
	Short: "Show this visor's post-quantum binding and ID",
	Args:  cobra.NoArgs,
	Run: func(cmd *cobra.Command, _ []string) {
		rpcClient, err := clirpc.Client(cmd.Flags())
		if err != nil {
			cmdutil.Exit(1)
		}
		b, err := rpcClient.PQBinding()
		if err != nil {
			internal.PrintFatalRPCError(cmd.Flags(), err)
		}
		r := pqBindingReportOf(b)
		internal.PrintOutput(cmd.Flags(), r, pqBindingText(r))
	},
}

var pqCheckCmd = &cobra.Command{
	Use:   "check <public-key>",
	Short: "Fetch a key's post-quantum binding from dmsg discovery and verify it",
	Long: `Fetch the post-quantum binding dmsg discovery holds for a key, check
both its signatures and that it binds that key, and print its ID.

Fetches over dmsg through the visor RPC. --url takes a dmsg:// address or a
deployment URL that maps to one.`,
	Args: cobra.ExactArgs(1),
	Run: func(cmd *cobra.Command, args []string) {
		pk := internal.ParsePK(cmd.Flags(), "public-key", args[0])
		b, err := pqBindingFetch(cmd, pk)
		internal.Catch(cmd.Flags(), err)
		r := pqBindingReportOf(b)
		internal.PrintOutput(cmd.Flags(), r, pqBindingText(r))
	},
}

// pqHistoryReport is one checked rebind of a key's binding.
type pqHistoryReport struct {
	At       int64  `json:"at"`
	Replaced string `json:"replaced"`
	Binding  string `json:"binding"`
	Verified bool   `json:"verified"`
}

var pqHistoryCmd = &cobra.Command{
	Use:   "history <public-key>",
	Short: "Show and check the rebinds dmsg discovery recorded for a key",
	Long: `Fetch the rebinds dmsg discovery recorded for a key, oldest first, and
check each one again: the revealed recovery key matches the replaced
binding's digest and every signature holds. Fetches over dmsg through the
visor RPC.`,
	Args: cobra.ExactArgs(1),
	Run: func(cmd *cobra.Command, args []string) {
		pk := internal.ParsePK(cmd.Flags(), "public-key", args[0])
		body, err := clirpc.FetchServiceURL(cmd.Flags(), fmt.Sprintf("%s/dmsg-discovery/pq-binding/%s/history", pqDiscoveryURL, pk.Hex()))
		internal.Catch(cmd.Flags(), err)
		var records []disc.PQRebindRecord
		internal.Catch(cmd.Flags(), json.Unmarshal(body, &records))
		out := make([]pqHistoryReport, 0, len(records))
		var s strings.Builder
		for _, rec := range records {
			if rec.Replaced == nil || rec.Rebind == nil || rec.Rebind.Binding == nil {
				internal.PrintFatalError(cmd.Flags(), fmt.Errorf("discovery returned an incomplete rebind record"))
			}
			r := pqHistoryReport{
				At:       rec.At,
				Replaced: rec.Replaced.ContentHash().Hex(),
				Binding:  rec.Rebind.Binding.ContentHash().Hex(),
				Verified: rec.Replaced.PK == pk && rec.Replaced.Verify() == nil && rec.Rebind.Verify(rec.Replaced) == nil,
			}
			out = append(out, r)
			fmt.Fprintf(&s, "%d  %s -> %s  verified %t\n", r.At, r.Replaced, r.Binding, r.Verified)
		}
		if len(out) == 0 {
			s.WriteString("no rebinds recorded\n")
		}
		internal.PrintOutput(cmd.Flags(), out, s.String())
	},
}
