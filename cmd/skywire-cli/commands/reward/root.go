// Package clireward cmd/skywire-cli/commands/reward/root.go c4-vis-cli
package clireward

import (
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/skycoin/skywire/pkg/cmdutil"

	"github.com/0magnet/bottle/vnet"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	internal "github.com/skycoin/skywire/cmd/skywire-cli/cliutil"
	clirpc "github.com/skycoin/skywire/cmd/skywire-cli/commands/rpc"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/skyenv"
	"github.com/skycoin/skywire/pkg/visor/rewardconfig"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

var (
	rewardFile           string = visorconfig.PackageConfig().LocalPath + "/" + skyenv.RewardFile
	rewardAddress        string
	defaultRewardAddress string
	output               string
	read                 bool
	rewarded             bool
	deleteFile           bool
	all                  bool
	bulkPKsCSV           string
	bulkAllVisors        bool
	acceptRisk           bool
	readFlagTxt          string
	cHiddenFlags         []string
)

func init() {
	rewardCmd.Flags().SortFlags = false
	if defaultRewardAddress == "" {
		//default is genesis address for skycoin blockchain ; for testing
		defaultRewardAddress = "2jBbGxZRGoQG1mqhPBnXnLTxK6oxsTf8os6"
	}
	defaultRewardAddress = strings.TrimSuffix(defaultRewardAddress, "\n")
	rewardCmd.Flags().StringVarP(&rewardAddress, "address", "a", "", "reward address\ndefault: "+defaultRewardAddress)
	cHiddenFlags = append(cHiddenFlags, "address")
	rewardCmd.Flags().StringVarP(&output, "out", "o", "", "write reward address to: "+rewardFile)
	cHiddenFlags = append(cHiddenFlags, "out")
	if rewarded {
		readFlagTxt = "\n" + defaultRewardAddress
	}
	rewardCmd.Flags().BoolVarP(&read, "read", "r", false, "print the skycoin reward address & exit"+readFlagTxt)
	cHiddenFlags = append(cHiddenFlags, "read")
	rewardCmd.Flags().BoolVarP(&deleteFile, "delete", "d", false, "delete reward address file - opt out of rewards")
	cHiddenFlags = append(cHiddenFlags, "delete")
	rewardCmd.Flags().StringVar(&bulkPKsCSV, "pks", "",
		"comma-separated visor PKs (via hypervisor) to set reward address on")
	rewardCmd.Flags().BoolVar(&bulkAllVisors, "all-visors", false,
		"apply reward address to every visor connected to this hypervisor (requires running hypervisor)")
	rewardCmd.Flags().BoolVar(&acceptRisk, "accept-risk", false,
		"set a single address instead of an xpub. It stops earning rewards once it sends coins")
	rewardCmd.Flags().BoolVar(&all, "all", false, "show all flags")
	for _, j := range cHiddenFlags {
		rewardCmd.Flags().MarkHidden(j) //nolint:errcheck,gosec
	}

	// Compute the dynamic Long text (which dials the visor RPC to show the
	// currently-set reward address) lazily — only when help for this command
	// is actually requested. Evaluating it in the command literal ran the RPC
	// dial on every single skywire-cli invocation, unrelated commands included.
	defaultHelpFunc := rewardCmd.HelpFunc()
	rewardCmd.SetHelpFunc(func(c *cobra.Command, a []string) {
		// The help func is inherited by subcommands; only recompute the
		// dynamic Long for the reward command itself, or we'd clobber the
		// Long of 'reward lookup' / 'reward rules' with the address string.
		if c == rewardCmd {
			c.Long = longText()
		}
		defaultHelpFunc(c, a)
	})
}

// RootCmd is rewardCmd
var RootCmd = rewardCmd

const longtext = `
	reward address setting

	This is the node-operator command: it manages THIS visor's reward
	address and looks up reward history. It is distinct from the plural
	'skywire cli rewards' command, which is the reward-system operator
	toolchain (calculate/distribute rewards, collect data, serve the UI).

	Subcommands:
	  reward            set / read this visor's skycoin reward address
	  reward lookup     query the reward server for a PK's payout history
	  reward rules      display the mainnet reward eligibility rules

	Sets the reward account xpub for the visor: a BIP44 account-level
	xpub, so each reward goes to a fresh address.

	A single skycoin address is accepted only with --accept-risk, and is
	refused if it has already sent coins. It stops earning rewards from
	the first reward day after it sends coins, so send from it only after
	switching to an xpub. This opt-in is temporary, until hardware wallets
	can export an account xpub.

	The address is written to the root of the default 'local' directory
	specified in the visor's config.

	This file is parsed by the visor at runtime, and the reward address
	is included in the survey which is served via dmsghttp along with
	transport logs and the system hardware survey for automating reward
	distribution.

	By setting a reward address, you consent to collection of the survey
	from the visors where the reward address is set.
	The survey is ONLY for verification of reward eligibility. We respect
	your privacy.

	XPUB KEY SETUP (BIP44 wallets)

	When using an xpub key, you must provide the account-level xpub
	(BIP44 path: m/44'/coin'/account', depth 3), the parent of both the
	external and change chains. A chain xpub (path 0/0 or 0/1, depth 4)
	is not accepted.

	The desktop wallet and skycoin-web show it for each bip44 wallet
	account as "Account xPub", next to the two chain xpubs. Copy it and
	set it with:

	  skywire cli reward ACCOUNT_XPUB

	Without the GUI, export it from a bip44 wallet with the CLI:

	  1. Start a skycoin node with seed API enabled:
	     skywire skycoin daemon --enable-api-sets="INSECURE_WALLET_SEED"

	  2. Export the account-level xpub (path 0):
	     skywire skycoin cli walletKeyExport WALLET_FILE -k xpub --path=0

	     The default --path=0/0 gives the external chain xpub (WRONG).
	     You must use --path=0 for the account-level xpub (CORRECT).

	  3. Set the reward address:
	     skywire cli reward ACCOUNT_XPUB

	BIP44 key hierarchy:

	  m/44'/coin'/0'            <-- account xpub (depth 3) USE THIS
	    ├── 0/                  <-- external chain (depth 4, receiving)
	    │   ├── 0  address 1
	    │   ├── 1  address 2
	    │   └── ...
	    └── 1/                  <-- change chain (depth 4, login)
	        ├── 0  login address
	        └── ...

	The login system derives verification addresses from the change
	chain (m/44'/coin'/0'/1/i) so they do not collide with receiving
	addresses on the external chain.`

func longText() string {
	//show configured reward address if valid configuration exists
	// try RPC first to get the visor's actual reward address
	const rpcDialTimeout = time.Second * 2
	conn, dialErr := vnet.DialTimeout("tcp", clirpc.AddrOfRun(), rpcDialTimeout)
	if dialErr == nil {
		rpcLogger := logging.MustGetLogger("rpc-reward")
		client := visorapi.NewRPCClient(rpcLogger, conn, visorapi.RPCPrefix, 0)
		rwdAdd, err := client.GetRewardAddress()
		if err == nil && strings.TrimSpace(rwdAdd) != "" {
			_, _, err = rewardconfig.ValidateRewardAddress(strings.TrimSpace(rwdAdd))
			if err == nil {
				rewarded = true
				defaultRewardAddress = fmt.Sprintf("%s\n", rwdAdd)
				return "\n    skycoin reward address set to:\n    " + strings.TrimSpace(rwdAdd) + "\n" + rewardAddressesText(rwdAdd)
			}
		}
	}
	// fallback to local file
	if _, err := os.Stat(rewardFile); err == nil {
		//nolint:gosec
		reward, err := os.ReadFile(rewardFile)
		if err != nil {
			cmdutil.Printf("    reward settings misconfigured!")
		}
		_, _, err = rewardconfig.ValidateRewardAddress(strings.TrimSpace(string(reward)))
		if err != nil {
			cmdutil.Printf("    invalid address in reward config %v", err)
		}
		rewarded = true
		defaultRewardAddress = fmt.Sprintf("%s\n", reward)
		return "\n    skycoin reward address set to:\n    " + fmt.Sprintf("%s\n", reward) //+longtext
	}
	return longtext
}

var rewardCmd = &cobra.Command{
	Use:                   "reward <address | xpub> || [flags]",
	DisableFlagsInUseLine: true,
	Short:                 "set or read this visor's skycoin reward address",
	// Long is set lazily by the SetHelpFunc registered in init() so the
	// visor-RPC lookup of the current address only runs when help is shown.
	Long: longtext,
	PreRun: func(cmd *cobra.Command, _ []string) {
		//--all unhides flags, prints help menu, and exits
		if all {
			for _, j := range cHiddenFlags {
				f := cmd.Flags().Lookup(j)
				f.Hidden = false
			}
			cmd.Flags().MarkHidden("all") //nolint:errcheck,gosec
			internal.Catch(cmd.Flags(), cmd.Help())
			cmdutil.Exit(0)
		}
	},
	Run: func(cmd *cobra.Command, args []string) {
		//set default output file
		if output == "" {
			output = visorconfig.PackageConfig().LocalPath + "/" + skyenv.RewardFile
		}
		//using the rpc of the running visor avoids needing sudo permissions
		client, clienterr := clirpc.Client(cmd.Flags())
		if clienterr != nil {
			internal.PrintError(cmd.Flags(), clienterr)
		}

		if deleteFile {
			var visor rewardAddressDeleter
			if clienterr == nil {
				visor = client
			}
			set, err := rewardAddressDelete(visor, output)
			if err != nil {
				internal.PrintFatalError(cmd.Flags(), err)
			}
			if !set {
				out := "reward address not set\n"
				internal.PrintOutput(cmd.Flags(), out, out)
			}
			return
		}
		//print reward address and exit
		if read {
			// prefer RPC to get the visor's actual reward address
			if clienterr == nil {
				rwdAdd, err := client.GetRewardAddress()
				if err == nil && rwdAdd != "" {
					out := fmt.Sprintf("%s\n", rwdAdd)
					internal.PrintOutput(cmd.Flags(), out, out+rewardAddressesText(rwdAdd))
					warnIfExposed(client, rwdAdd)
					cmdutil.Exit(0)
				}
			}
			// fallback to local file
			//nolint:gosec
			dat, err := os.ReadFile(output)
			if err != nil {
				internal.PrintFatalError(cmd.Flags(), fmt.Errorf("Error reading file. err=%v", err))
			}
			out := fmt.Sprintf("%s\n", dat)
			internal.PrintOutput(cmd.Flags(), out, out+rewardAddressesText(string(dat)))
			cmdutil.Exit(0)
		}
		//set reward address from first argument
		if len(args) > 0 {
			if args[0] == "" {
				internal.PrintFatalError(cmd.Flags(), errors.New("the reward address is empty"))
			}
			rewardAddress = args[0]
		}
		// If no address provided and no -a flag, print current address and exit
		if rewardAddress == "" {
			// Try RPC first
			if clienterr == nil {
				rwdAdd, err := client.GetRewardAddress()
				if err == nil && rwdAdd != "" {
					out := fmt.Sprintf("%s\n", rwdAdd)
					internal.PrintOutput(cmd.Flags(), out, out+rewardAddressesText(rwdAdd))
					warnIfExposed(client, rwdAdd)
					cmdutil.Exit(0)
				}
			}
			// Fallback to file
			if dat, err := os.ReadFile(output); err == nil { //nolint:gosec
				out := fmt.Sprintf("%s\n", dat)
				internal.PrintOutput(cmd.Flags(), out, out+rewardAddressesText(string(dat)))
				cmdutil.Exit(0)
			}
			cmdutil.Println("No reward address set. Use: skywire cli reward <address|xpub>")
			cmdutil.Exit(0)
		}
		//remove any newline from rewardAddress string
		rewardAddress = strings.TrimSuffix(rewardAddress, "\n")
		//validate the skycoin address or xpub key
		canonical, xpub, err := rewardconfig.ValidateRewardSetting(rewardAddress, acceptRisk)
		if err != nil {
			internal.PrintFatalError(cmd.Flags(), err)
		}
		single := !xpub

		// Bulk path: apply this address to multiple visors via the
		// hypervisor's HVSetRewardAddress RPC. Triggered by --pks
		// pk1,pk2 (explicit list) or --all-visors (every hypervisor-
		// managed visor). Both require a running hypervisor — without
		// RPC we have no way to reach remote visors.
		if bulkPKsCSV != "" || bulkAllVisors {
			if clienterr != nil {
				internal.PrintFatalError(cmd.Flags(),
					fmt.Errorf("bulk reward requires hypervisor RPC (RPC unreachable: %v)", clienterr))
			}
			pks, err := collectBulkPKs(client, bulkPKsCSV, bulkAllVisors)
			if err != nil {
				internal.PrintFatalError(cmd.Flags(), err)
			}
			if len(pks) == 0 {
				internal.PrintFatalError(cmd.Flags(),
					fmt.Errorf("bulk reward: no target PKs (check --pks list / --all-visors hypervisor state)"))
			}
			applyBulkRewardAddress(cmd.Flags(), client, pks, canonical, single)
			return
		}

		//using the rpc of the running visor avoids needing sudo permissions
		if clienterr != nil {
			if single {
				internal.Catch(cmd.Flags(), checkUnspentOffline(canonical))
			}
			internal.Catch(cmd.Flags(), os.WriteFile(output, []byte(canonical), 0600))
			readRewardFile(cmd.Flags())
			return
		}

		if clienterr == nil {
			set := client.SetRewardAddress
			if single {
				set = client.SetSingleRewardAddress
			}
			rwdAdd, err := set(canonical)
			if err != nil {
				internal.PrintFatalError(cmd.Flags(), err)
			}
			// also write to the local file so -r works without visor running
			os.WriteFile(output, []byte(rwdAdd), 0600) //nolint:errcheck,gosec
			out := fmt.Sprintf("Reward address:\n  %s\n", rwdAdd)
			internal.PrintOutput(cmd.Flags(), out, out+rewardAddressesText(rwdAdd))
			warnIfExposed(client, rwdAdd)
		} else {
			internal.Catch(cmd.Flags(), os.WriteFile(output, []byte(canonical), 0600))
			readRewardFile(cmd.Flags())
		}
	},
}

// rewardAddressDeleter is the part of the visor RPC that rewardAddressDelete uses.
type rewardAddressDeleter interface {
	GetRewardAddress() (string, error)
	DeleteRewardAddress() error
}

// rewardAddressDelete removes the address from the visor, or without one (nil)
// from file. set is false when there was none.
func rewardAddressDelete(visor rewardAddressDeleter, file string) (set bool, err error) {
	if visor != nil {
		addr, err := visor.GetRewardAddress()
		if err == nil && addr == "" {
			return false, nil
		}
		return true, visor.DeleteRewardAddress()
	}
	err = os.Remove(file)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return true, err
}

// collectBulkPKs resolves the target set for a bulk reward operation.
// Explicit --pks wins; --all-visors falls through to HVListVisors.
func collectBulkPKs(client visorapi.API, csv string, allVisors bool) ([]string, error) {
	var pks []string
	seen := make(map[string]bool)
	add := func(s string) {
		s = strings.TrimSpace(s)
		if s == "" || seen[s] {
			return
		}
		seen[s] = true
		pks = append(pks, s)
	}
	if csv != "" {
		for p := range strings.SplitSeq(csv, ",") {
			add(p)
		}
	}
	if allVisors {
		summaries, err := client.HVListVisors()
		if err != nil {
			return nil, fmt.Errorf("HVListVisors: %w", err)
		}
		for _, s := range summaries {
			add(s.PK.String())
		}
	}
	return pks, nil
}

// applyBulkRewardAddress sets `addr` on each PK via HVSetRewardAddress.
// Per-visor result is printed (PK + outcome) and failures are recorded
// but don't abort the loop — operators usually want the rest of the
// fleet updated even if one visor is unreachable.
func applyBulkRewardAddress(flags *pflag.FlagSet, client visorapi.API, pks []string, addr string, single bool) {
	setFn := client.HVSetRewardAddress
	if single {
		setFn = client.HVSetSingleRewardAddress
	}
	type result struct {
		PK  string `json:"pk"`
		Set string `json:"set,omitempty"`
		Err string `json:"error,omitempty"`
	}
	results := make([]result, 0, len(pks))
	failures := 0
	for _, pkStr := range pks {
		var pk cipher.PubKey
		if err := pk.Set(pkStr); err != nil {
			results = append(results, result{PK: pkStr, Err: "invalid PK: " + err.Error()})
			failures++
			continue
		}
		set, err := setFn(pk, addr)
		if err != nil {
			results = append(results, result{PK: pkStr, Err: err.Error()})
			failures++
			continue
		}
		results = append(results, result{PK: pkStr, Set: set})
	}
	humanLines := make([]string, 0, len(results)+2)
	humanLines = append(humanLines, fmt.Sprintf("Bulk reward address: %s", addr))
	humanLines = append(humanLines, fmt.Sprintf("Targets: %d   Succeeded: %d   Failed: %d",
		len(results), len(results)-failures, failures))
	for _, r := range results {
		if r.Err != "" {
			humanLines = append(humanLines, fmt.Sprintf("  %s  FAIL  %s", r.PK, r.Err))
		} else {
			humanLines = append(humanLines, fmt.Sprintf("  %s  OK    %s", r.PK, r.Set))
		}
	}
	humanOut := strings.Join(humanLines, "\n") + "\n" + rewardAddressesText(addr)
	internal.PrintOutput(flags, results, humanOut)
	if failures > 0 {
		cmdutil.Exit(1)
	}
}

func readRewardFile(cmdFlags *pflag.FlagSet) {
	//read the file which was written
	//nolint:gosec
	dat, err := os.ReadFile(output)
	if err != nil {
		internal.PrintFatalError(cmdFlags, fmt.Errorf("Error reading file. err=%v", err))
	}
	output := fmt.Sprintf("Reward address file:\n  %s\nreward address:\n  %s\n", output, dat)
	internal.PrintOutput(cmdFlags, output, output+rewardAddressesText(string(dat)))
}

// warnIfExposed prints a warning when the single address addr has sent coins,
// which stops it earning rewards and put its public key on chain.
func warnIfExposed(client visorapi.API, addr string) {
	addr = strings.TrimSpace(addr)
	if _, xpub, err := rewardconfig.ValidateRewardAddress(addr); err != nil || xpub {
		return
	}
	e, err := client.RewardAddressExposure(addr)
	if err != nil {
		// A remote visor on an older build lacks the call. The chain is the same from here, so ask the local visor.
		if conn, dialErr := vnet.DialTimeout("tcp", clirpc.AddrOfRun(), 2*time.Second); dialErr == nil {
			defer conn.Close() //nolint:errcheck
			e, err = visorapi.NewRPCClient(logging.MustGetLogger("rpc-reward"), conn, visorapi.RPCPrefix, 0).RewardAddressExposure(addr)
		}
	}
	if err != nil {
		cmdutil.Eprintf("could not check whether the reward address has sent coins: %v\n", err)
		return
	}
	if w := e.Warning(); w != "" {
		cmdutil.Eprintf("\n%s\n\n", w)
	}
}

// checkUnspentOffline refuses a single address that has sent coins when no
// visor is running to check it, asking the skycoin node directly.
func checkUnspentOffline(addr string) error {
	node := strings.TrimSpace(cmdutil.Getenv("SKYCOINNODE"))
	if node == "" {
		node = "https://node.skycoin.com"
	}
	e, err := rewardconfig.FetchAddressExposure(&http.Client{Timeout: 30 * time.Second}, node, addr)
	if err != nil {
		return fmt.Errorf("could not check whether %s has sent coins, so it was not set: %w", addr, err)
	}
	if e.Spent {
		return fmt.Errorf("%s: %w", addr, rewardconfig.ErrAddressSpent)
	}
	return nil
}

// shownRewardAddresses is how many derived addresses are listed under an xpub.
const shownRewardAddresses = 5

// rewardAddressesText lists the first addresses an xpub derives, so they can be
// matched against the wallet's own address list. For a single address it is the risk of one.
func rewardAddressesText(addr string) string {
	addr = strings.TrimSpace(addr)
	_, xpub, err := rewardconfig.ValidateRewardAddress(addr)
	if err != nil {
		return ""
	}
	if !xpub {
		return "\n" + rewardconfig.SingleAddressRisk + "\n"
	}
	addrs, err := rewardconfig.RewardAddresses(addr, shownRewardAddresses)
	if err != nil {
		return fmt.Sprintf("\nWARNING: %v\n", err)
	}
	return "\nRewards go to these addresses of the xpub, each day to the next one not used yet.\n" +
		"They should match the first addresses of your wallet:\n  " + strings.Join(addrs, "\n  ") + "\n  ...\n"
}
