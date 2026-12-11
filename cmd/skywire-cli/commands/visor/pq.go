// Package clivisor cmd/skywire-cli/commands/visor/pq.go c4-vis-cli
//
// `visor pq` shows post-quantum bindings (docs/design/pq-identity.md §5):
// this visor's own, or another key's chain as dmsg discovery holds it.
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
	"github.com/skycoin/skywire/pkg/pqbinding"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

var (
	pqDiscoveryURL  string
	pqRecoveryPath  string
	pqChainID       string
	pqDiscoveryHelp = "dmsg discovery url"
	pqChainIDHelp   = "the ID the chain must start from; without it the chain's own inception ID is printed and trusted"
)

// pqCommandsAdd adds the pq commands to RootCmd.
func pqCommandsAdd() {
	pqCheckCmd.Flags().StringVar(&pqDiscoveryURL, "url", deployment.Prod.DmsgDiscovery, pqDiscoveryHelp)
	pqCheckCmd.Flags().StringVar(&pqChainID, "id", "", pqChainIDHelp)
	pqHistoryCmd.Flags().StringVar(&pqDiscoveryURL, "url", deployment.Prod.DmsgDiscovery, pqDiscoveryHelp)
	pqHistoryCmd.Flags().StringVar(&pqChainID, "id", "", pqChainIDHelp)
	pqRebindCmd.Flags().StringVar(&pqDiscoveryURL, "url", deployment.Prod.DmsgDiscovery, pqDiscoveryHelp+"; the visor sends the rebind to its own discovery, which must be this one")
	pqRebindCmd.Flags().StringVar(&pqRecoveryPath, "recovery", "", "a visor config, or a backup of one, whose pq_seeds hold the recovery seed the current binding commits to")
	pqCmd.AddCommand(pqBindingCmd, pqCheckCmd, pqHistoryCmd, pqRebindCmd)
	RootCmd.AddCommand(pqCmd)
}

// pqBindingReport is the JSON output of the binding commands.
type pqBindingReport struct {
	// ID names the node: the hash of the inception binding. Empty when it is
	// not known, as for a visor whose chain discovery has not confirmed.
	ID       string                    `json:"id,omitempty"`
	IDBase32 string                    `json:"id_base32,omitempty"`
	Rebinds  int                       `json:"rebinds"`
	Verified bool                      `json:"verified"`
	Status   *visorapi.PQBindingStatus `json:"status,omitempty"`
	Binding  *pqbinding.Binding        `json:"binding"`
}

func pqBindingText(r pqBindingReport) string {
	b := r.Binding
	var s strings.Builder
	fmt.Fprintf(&s, "pk                 %s\n", b.PK)
	if r.ID != "" {
		fmt.Fprintf(&s, "id                 %s\n", r.ID)
		fmt.Fprintf(&s, "id base32          %s\n", r.IDBase32)
		fmt.Fprintf(&s, "rebinds            %d\n", r.Rebinds)
	}
	if st := r.Status; st != nil {
		fmt.Fprintf(&s, "status             %s\n", st.State)
		if st.Reason != "" {
			fmt.Fprintf(&s, "reason             %s\n", st.Reason)
		}
	}
	fmt.Fprintf(&s, "label              %s\n", b.Label)
	fmt.Fprintf(&s, "ml-kem-768 key     %d bytes\n", len(b.MLKEMKey))
	fmt.Fprintf(&s, "ml-dsa-65 key      %d bytes\n", len(b.MLDSAKey))
	fmt.Fprintf(&s, "recovery algorithm %s\n", b.RecoveryAlgorithm)
	fmt.Fprintf(&s, "recovery digest    %s\n", b.RecoveryDigest)
	fmt.Fprintf(&s, "content hash       %s\n", b.ContentHash())
	fmt.Fprintf(&s, "verified           %t\n", r.Verified)
	return s.String()
}

// pqChainFetch fetches the chain dmsg discovery holds for pk and verifies it
// against the --id flag, or against its own inception ID when the flag is unset.
func pqChainFetch(cmd *cobra.Command, pk cipher.PubKey) (*pqbinding.Chain, pqbinding.ID, error) {
	body, err := clirpc.FetchServiceURL(cmd.Flags(), fmt.Sprintf("%s/dmsg-discovery/pq-binding/%s/chain", pqDiscoveryURL, pk.Hex()))
	if err != nil {
		return nil, pqbinding.ID{}, err
	}
	var chain pqbinding.Chain
	if err := json.Unmarshal(body, &chain); err != nil {
		return nil, pqbinding.ID{}, err
	}
	if chain.Inception == nil {
		return nil, pqbinding.ID{}, pqbinding.ErrChainEmpty
	}
	if chain.Inception.PK != pk {
		return nil, pqbinding.ID{}, fmt.Errorf("discovery returned a chain for %s, not %s", chain.Inception.PK, pk)
	}
	id := chain.ID()
	if pqChainID != "" {
		if err := id.UnmarshalText([]byte(pqChainID)); err != nil {
			return nil, pqbinding.ID{}, fmt.Errorf("--id: %w", err)
		}
	}
	if err := chain.Verify(id); err != nil {
		return nil, pqbinding.ID{}, fmt.Errorf("the chain for %s does not verify: %w", pk, err)
	}
	return &chain, id, nil
}

var pqCmd = &cobra.Command{
	Use:   "pq",
	Short: "Post-quantum identity bindings",
	Long: `Post-quantum identity bindings (docs/design/pq-identity.md).

Each visor binds an ML-KEM-768 key, an ML-DSA-65 key and the commitment to
an SLH-DSA recovery key to its public key, and publishes the binding in its
dmsg discovery entry. The seeds, the recovery seed among them, live in the
visor config as pq_seeds. Discovery keeps the first binding for each key and
replaces it only through a rebind signed by the recovery key. When the config
lost its seeds but kept the recovery seed, the visor rebinds by itself.

The ID is the hash of a key's first binding, and a rebind does not change it.
It is not used as an address yet.`,
}

var pqBindingCmd = &cobra.Command{
	Use:   "binding",
	Short: "Show this visor's post-quantum binding, ID and status",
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
		r := pqBindingReport{Verified: b.Verify() == nil, Binding: b}
		if h, err := rpcClient.Health(); err == nil && h.PQBinding != nil {
			r.Status = h.PQBinding
			r.Rebinds = h.PQBinding.Rebinds
			var id pqbinding.ID
			if id.UnmarshalText([]byte(h.PQBinding.ID)) == nil {
				r.ID, r.IDBase32 = id.Hex(), id.DNSLabel()
			}
		}
		internal.PrintOutput(cmd.Flags(), r, pqBindingText(r))
	},
}

var pqCheckCmd = &cobra.Command{
	Use:   "check <public-key>",
	Short: "Fetch a key's post-quantum chain from dmsg discovery and verify it",
	Long: `Fetch the chain dmsg discovery holds for a key: its first binding and
every rebind since. Check that the first binding hashes to the ID given by
--id, that each rebind is signed by the recovery key the binding before it
commits to, and that every binding is signed by that key. Print the ID and
the current binding.

Without --id the chain's own first binding gives the ID, which is then only
as good as discovery's word.

Fetches over dmsg through the visor RPC. --url takes a dmsg:// address or a
deployment URL that maps to one.`,
	Args: cobra.ExactArgs(1),
	Run: func(cmd *cobra.Command, args []string) {
		pk := internal.ParsePK(cmd.Flags(), "public-key", args[0])
		chain, id, err := pqChainFetch(cmd, pk)
		internal.Catch(cmd.Flags(), err)
		r := pqBindingReport{ID: id.Hex(), IDBase32: id.DNSLabel(), Rebinds: len(chain.Rebinds), Verified: true, Binding: chain.Current()}
		internal.PrintOutput(cmd.Flags(), r, pqBindingText(r))
	},
}

// pqHistoryReport is one checked rebind of a key's binding.
type pqHistoryReport struct {
	Replaced string `json:"replaced"`
	Binding  string `json:"binding"`
	Verified bool   `json:"verified"`
}

var pqHistoryCmd = &cobra.Command{
	Use:   "history <public-key>",
	Short: "Show and check the chain of rebinds dmsg discovery holds for a key",
	Long: `Fetch the chain dmsg discovery holds for a key and check it as pq check
does, against --id when given. Print the first binding and each rebind,
oldest first. Fetches over dmsg through the visor RPC.`,
	Args: cobra.ExactArgs(1),
	Run: func(cmd *cobra.Command, args []string) {
		pk := internal.ParsePK(cmd.Flags(), "public-key", args[0])
		chain, id, err := pqChainFetch(cmd, pk)
		internal.Catch(cmd.Flags(), err)
		out := make([]pqHistoryReport, 0, len(chain.Rebinds))
		var s strings.Builder
		fmt.Fprintf(&s, "id         %s\ninception  %s\n", id, chain.Inception.ContentHash())
		prev := chain.Inception
		for _, rb := range chain.Rebinds {
			r := pqHistoryReport{Replaced: prev.ContentHash().Hex(), Binding: rb.Binding.ContentHash().Hex(), Verified: true}
			out = append(out, r)
			fmt.Fprintf(&s, "rebind     %s -> %s\n", r.Replaced, r.Binding)
			prev = rb.Binding
		}
		if len(out) == 0 {
			s.WriteString("no rebinds recorded\n")
		}
		internal.PrintOutput(cmd.Flags(), out, s.String())
	},
}
