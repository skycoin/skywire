// Package clivisor cmd/skywire-cli/commands/visor/reward.go c4-vis-cli
package clivisor

import (
	"encoding/json"
	"fmt"
	"text/tabwriter"

	"github.com/skycoin/skywire/pkg/cmdutil"

	"github.com/spf13/cobra"

	clirpc "github.com/skycoin/skywire/cmd/skywire-cli/commands/rpc"
	"github.com/skycoin/skywire/deployment"
	"github.com/skycoin/skywire/pkg/cliout"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

func init() {
	rewardCmd.Flags().IntVarP(&rewardDays, "days", "d", 7, "number of days of history")
	rewardCmd.Flags().StringVarP(&rewardPK, "pk", "k", "", "visor public key (default: local visor)")
	rewardCmd.Flags().BoolVarP(&rewardAll, "all", "a", false, "show rewards for all visors connected to the hypervisor")
	RootCmd.AddCommand(rewardCmd)
}

var (
	rewardDays int
	rewardPK   string
	rewardAll  bool
)

// rewardHistory is the reward-system response for one visor: the daily
// payout history the command renders. Promoted from an anonymous struct
// so --json / --jq / --shape can route through the shared output layer.
type rewardHistory struct {
	PK      string             `json:"pk"`
	Days    int                `json:"days"`
	History []rewardHistoryDay `json:"history"`
}

// rewardHistoryDay is one day's payout row.
type rewardHistoryDay struct {
	Date   string  `json:"date"`
	Amount float64 `json:"amount"`
	Share  float64 `json:"share"`
	Sent   bool    `json:"sent"`
	Txid   string  `json:"txid,omitempty"`
}

var rewardCmd = &cobra.Command{
	Use:   "reward",
	Short: "Show reward history for a visor",
	Long:  "Fetches reward history from the reward system via the visor's DMSG connection.",
	Run: func(cmd *cobra.Command, args []string) {
		rpcClient, err := clirpc.Client(cmd.Flags())
		if err != nil {
			logger.Fatal("RPC connection failed: ", err)
		}

		rewardDmsg := deployment.Prod.RewardSystemDmsg
		if rewardDmsg == "" {
			logger.Fatal("No reward system DMSG address configured")
		}

		// Collect PKs to query
		var pks []string
		if rewardAll {
			// Include the local visor
			overview, err := rpcClient.Overview()
			if err == nil {
				pks = append(pks, overview.PubKey.Hex())
			}
			// Get all connected remote visors
			remoteVisors, err := rpcClient.RemoteVisors()
			if err == nil {
				pks = append(pks, remoteVisors...)
			}
			if len(pks) == 0 {
				logger.Fatal("No visors found")
			}
		} else if rewardPK != "" {
			pks = []string{rewardPK}
		} else {
			overview, err := rpcClient.Overview()
			if err != nil {
				logger.Fatal("Failed to get visor overview: ", err)
			}
			pks = []string{overview.PubKey.Hex()}
		}

		failed := false
		for i, pk := range pks {
			if i > 0 {
				cmdutil.Println()
			}
			if err := fetchAndDisplayReward(cmd, rpcClient, rewardDmsg, pk); err != nil {
				cmdutil.Eprintln(err)
				failed = true
			}
		}
		if failed {
			cmdutil.Exit(1)
		}
	},
}

func fetchAndDisplayReward(cmd *cobra.Command, rpcClient visorapi.API, rewardDmsg, pk string) error {
	url := fmt.Sprintf("%s/skycoin-rewards/visor/%s?days=%d", rewardDmsg, pk, rewardDays)

	resp, err := rpcClient.DmsgHTTP(visorapi.DmsgHTTPRequest{
		URL:    url,
		Method: "GET",
	})
	if err != nil {
		return fmt.Errorf("Failed to fetch reward data for %s: %w", pk, err) //nolint:staticcheck
	}
	if resp.StatusCode != 200 {
		return fmt.Errorf("Reward system returned status %d for %s", resp.StatusCode, pk) //nolint:staticcheck
	}

	var result rewardHistory
	if err := json.Unmarshal(resp.Body, &result); err != nil {
		// --json / --jq / --shape still get something structured: emit the
		// raw body as a string value so the pipe stays parseable; the human
		// path can't render an unparseable body, so report it.
		if cliout.MachineMode(cmd) {
			if pErr := cliout.Print(cmd, string(resp.Body)); pErr != nil {
				logger.Fatal(pErr)
			}
			return nil
		}
		return fmt.Errorf("Failed to parse reward data for %s: %w", pk, err) //nolint:staticcheck
	}

	// --json / --jq / --shape route through the shared output layer.
	if cliout.MachineMode(cmd) {
		if err := cliout.Print(cmd, result); err != nil {
			logger.Fatal(err)
		}
		return nil
	}

	w := tabwriter.NewWriter(cmdutil.Stdout(), 0, 0, 2, ' ', 0)
	fmt.Fprintf(w, "Reward history for %s (%d days)\n\n", pk, rewardDays) //nolint:errcheck,gosec
	fmt.Fprintf(w, "DATE\tAMOUNT (SKY)\tSHARE (%%)\tSTATUS\tTXID\n")      //nolint:errcheck,gosec
	fmt.Fprintf(w, "----\t------------\t---------\t------\t----\n")       //nolint:errcheck,gosec

	var total float64
	for _, day := range result.History {
		status := "-"
		if day.Amount > 0 {
			if day.Sent {
				status = "Sent"
			} else {
				status = "Pending"
			}
		}
		txid := "-"
		if day.Txid != "" && len(day.Txid) > 12 {
			txid = day.Txid[:12] + "..."
		} else if day.Txid != "" {
			txid = day.Txid
		}
		amountStr := "-"
		shareStr := "-"
		if day.Amount > 0 {
			amountStr = fmt.Sprintf("%.6f", day.Amount)
			shareStr = fmt.Sprintf("%.4f", day.Share)
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", day.Date, amountStr, shareStr, status, txid) //nolint:errcheck,gosec
		total += day.Amount
	}

	fmt.Fprintf(w, "\nTotal:\t%.6f SKY\n", total) //nolint:errcheck,gosec
	w.Flush()                                     //nolint:errcheck,gosec
	return nil
}
