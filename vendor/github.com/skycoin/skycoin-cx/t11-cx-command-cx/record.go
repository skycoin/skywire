package cx

import (
	"flag"
	"fmt"
	"os"

	"github.com/skycoin/skycoin/src/cipher"
	"github.com/spf13/cobra"

	valuetypes "github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
	hostrecord "github.com/skycoin/skycoin-cx/t1-cx-runtime-hostrecord"
)

// recordCommand is the first argument of cx that reads the records of the
// execution environment, docs/Sandbox.md section 4.
const recordCommand = "record"

// recordPublicKeyUsage is the help of the --public-key flag of cx record print.
const recordPublicKeyUsage = "Public key that must have signed the head. Without it any signature is accepted and its signer printed."

// commandRecord returns cx record, which parses its own arguments in
// recordRun. Its flags are only for the help.
func commandRecord() *cobra.Command {
	command := &cobra.Command{
		Use:   recordCommand + " print [--public-key hex] file",
		Short: "Check and print a host command record",
		Long: `cx record print checks the hash chain and the head signature of a host
command record and prints it as text. It exits 1 when a check fails. See
docs/Sandbox.md section 4.`,
		DisableFlagParsing:    true,
		DisableFlagsInUseLine: true,
		Run:                   commandExitRun(recordRun),
	}
	helpFlags := flag.NewFlagSet(command.Name(), flag.ContinueOnError)
	helpFlags.String("public-key", "", recordPublicKeyUsage)
	helpFlags.Bool("help", false, "Print this help")
	command.Flags().AddFlagSet(commandFlagsFromGo(helpFlags, map[string]string{"help": "h"}))
	return command
}

// recordRun runs cx record with args, the arguments after "record".
func recordRun(command *cobra.Command, args []string) int {
	if len(args) > 0 && (args[0] == "help" || args[0] == "-h" || args[0] == "--help" || args[0] == "-help") {
		commandHelpOf(command)
		return valuetypes.CXSuccess
	}
	if len(args) == 0 || args[0] != "print" {
		commandUsageOf(command)
		return valuetypes.CXCompilationError
	}
	commandLine := flag.NewFlagSet("cx record print", flag.ContinueOnError)
	commandLine.SetOutput(os.Stderr)
	publicKeyText := commandLine.String("public-key", "", recordPublicKeyUsage)
	commandLine.Usage = func() {}
	if err := commandLine.Parse(args[1:]); err != nil {
		if err == flag.ErrHelp {
			commandHelpOf(command)
			return valuetypes.CXSuccess
		}
		commandUsageOf(command)
		return valuetypes.CXCompilationError
	}
	if commandLine.NArg() != 1 {
		commandUsageOf(command)
		return valuetypes.CXCompilationError
	}
	var publicKey cipher.PubKey
	if *publicKeyText != "" {
		var err error
		if publicKey, err = cipher.PubKeyFromHex(*publicKeyText); err != nil {
			fmt.Fprintf(os.Stderr, "cx record print: --public-key: %v\n", err)
			return valuetypes.CXCompilationError
		}
	}
	content, err := os.ReadFile(commandLine.Arg(0))
	if err != nil {
		fmt.Fprintf(os.Stderr, "cx record print: %v\n", err)
		return valuetypes.CXCompilationError
	}
	record, problem := hostrecord.RecordRead(content)
	if problem == nil {
		problem = hostrecord.RecordVerify(record, publicKey)
	}
	if problem != nil {
		fmt.Fprintf(os.Stderr, "cx record print: %s: %s\n", commandLine.Arg(0), problem.RecordErrorMessage)
		return valuetypes.CXCompilationError
	}
	if _, err := os.Stdout.Write(hostrecord.RecordText(record)); err != nil {
		fmt.Fprintf(os.Stderr, "cx record print: %v\n", err)
		return valuetypes.CXCompilationError
	}
	if record.RecordSigned {
		signer, _ := hostrecord.RecordSigner(record)
		fmt.Printf("# signed by %s\n", signer.Hex())
	}
	return valuetypes.CXSuccess
}
