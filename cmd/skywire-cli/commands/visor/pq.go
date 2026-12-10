// Package clivisor cmd/skywire-cli/commands/visor/pq.go c4-vis-cli
//
// `visor pq` shows post-quantum bindings (docs/design/pq-identity.md §5,
// Phase 1): this visor's own, or another key's as dmsg discovery holds it.
package clivisor

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/spf13/cobra"

	internal "github.com/skycoin/skywire/cmd/skywire-cli/cliutil"
	clirpc "github.com/skycoin/skywire/cmd/skywire-cli/commands/rpc"
	"github.com/skycoin/skywire/deployment"
	"github.com/skycoin/skywire/pkg/cmdutil"
	"github.com/skycoin/skywire/pkg/pqbinding"
)

var pqDiscoveryURL string

// pqCommandsAdd adds the pq commands to RootCmd.
func pqCommandsAdd() {
	pqCheckCmd.Flags().StringVar(&pqDiscoveryURL, "url", deployment.Prod.DmsgDiscovery, "dmsg discovery url")
	pqCmd.AddCommand(pqBindingCmd, pqCheckCmd)
	RootCmd.AddCommand(pqCmd)
}

// pqBindingReport is the JSON output of both commands.
type pqBindingReport struct {
	ID       string             `json:"id"`
	IDBase32 string             `json:"id_base32"`
	Verified bool               `json:"verified"`
	Binding  *pqbinding.Binding `json:"binding"`
}

func pqBindingText(r pqBindingReport) string {
	b := r.Binding
	var s strings.Builder
	fmt.Fprintf(&s, "pk               %s\n", b.PK)
	fmt.Fprintf(&s, "id               %s\n", r.ID)
	fmt.Fprintf(&s, "id base32        %s\n", r.IDBase32)
	fmt.Fprintf(&s, "label            %s\n", b.Label)
	fmt.Fprintf(&s, "ml-kem-768 key   %d bytes\n", len(b.MLKEMKey))
	fmt.Fprintf(&s, "ml-dsa-65 key    %d bytes\n", len(b.MLDSAKey))
	fmt.Fprintf(&s, "recovery digest  %s\n", b.RecoveryDigest)
	fmt.Fprintf(&s, "bound at         %s\n", time.Unix(b.Timestamp, 0).UTC().Format(time.RFC3339))
	fmt.Fprintf(&s, "signature valid  %t\n", r.Verified)
	return s.String()
}

func pqBindingReportOf(b *pqbinding.Binding) pqBindingReport {
	id := b.ID()
	return pqBindingReport{ID: id.Hex(), IDBase32: id.DNSLabel(), Verified: b.Verify() == nil, Binding: b}
}

var pqCmd = &cobra.Command{
	Use:   "pq",
	Short: "Post-quantum identity bindings",
	Long: `Post-quantum identity bindings (docs/design/pq-identity.md).

Each visor binds an ML-KEM-768 key, an ML-DSA-65 key and the digest of an
offline recovery key to its public key, and publishes the binding in its
dmsg discovery entry. Discovery keeps the first binding for each key.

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
	Long: `Fetch the first post-quantum binding dmsg discovery recorded for a key,
check its signature and that it binds that key, and print its ID.

Fetches over dmsg through the visor RPC. --url takes a dmsg:// address or a
deployment URL that maps to one.`,
	Args: cobra.ExactArgs(1),
	Run: func(cmd *cobra.Command, args []string) {
		pk := internal.ParsePK(cmd.Flags(), "public-key", args[0])
		body, err := clirpc.FetchServiceURL(cmd.Flags(), fmt.Sprintf("%s/dmsg-discovery/pq-binding/%s", pqDiscoveryURL, pk.Hex()))
		internal.Catch(cmd.Flags(), err)
		var b pqbinding.Binding
		internal.Catch(cmd.Flags(), json.Unmarshal(body, &b))
		if b.PK != pk {
			internal.PrintFatalError(cmd.Flags(), fmt.Errorf("discovery returned a binding for %s, not %s", b.PK, pk))
		}
		if err := b.Verify(); err != nil {
			internal.PrintFatalError(cmd.Flags(), fmt.Errorf("the binding for %s does not verify: %w", pk, err))
		}
		r := pqBindingReportOf(&b)
		internal.PrintOutput(cmd.Flags(), r, pqBindingText(r))
	},
}
