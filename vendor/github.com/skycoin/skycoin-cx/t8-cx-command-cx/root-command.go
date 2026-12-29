package cx

import (
	"flag"
	"fmt"
	"os"
	"runtime"
	"strings"

	cc "github.com/ivanpirog/coloredcobra"
	"github.com/skycoin/skycoin/src/util/calvin"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	assert "github.com/skycoin/skycoin-cx/t0-cx-core-assert"
	valuetypes "github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
	"github.com/skycoin/skycoin-cx/t0-cx-runtime-buildversion"
	"github.com/skycoin/skycoin-cx/t4-cx-library-compileropcodes"
	"github.com/skycoin/skycoin-cx/t6-cx-command-programrun"
	"github.com/skycoin/skycoin-cx/t7-cx-command-embedding"
)

// RootCommand returns the cx command tree, for another program to add under
// its own root. The commands parse their own arguments, so every flag
// spelling of cx, such as -ast, -Dp 5 and --heap-max=1G, keeps working.
func RootCommand() *cobra.Command {
	root := &cobra.Command{
		Use:   "cx [flags] [source-files] [++program-arguments]",
		Short: "Compile and run CX programs",
		Long:  calvin.AsciiFont("cx") + "\n" + commandVersionLine(),
		Example: `  cx hello.cx                        run a program
  cx --heap-max 128M prog.cx ++n=3   run with a larger heap and an argument
  cx -ast prog.cx                    every flag also takes one dash
  cx                                 start the REPL
  cx build -o hello hello.cx         build an executable`,
		DisableFlagParsing:    true,
		DisableFlagsInUseLine: true,
		DisableSuggestions:    true,
		SilenceErrors:         true,
		SilenceUsage:          true,
		Annotations:           map[string]string{commandRootAnnotation: "true"},
		Run:                   commandRootRun,
	}
	root.Flags().AddFlagSet(commandRootFlags())
	root.AddCommand(
		commandBuild(),
		commandCores(),
		commandShell(),
		commandRootAlias("env", "Print the CX environment (GOROOT, GOPATH, CX version, binary location)"),
		commandRootAlias("version", "Print the CX version"),
	)
	root.InitDefaultHelpCmd()
	cobra.AddTemplateFunc("cxFlagUsages", commandFlagUsages)
	root.SetUsageTemplate(commandUsageTemplate)
	cc.Init(&cc.Config{
		RootCmd:         root,
		Headings:        cc.HiBlue + cc.Bold,
		Commands:        cc.HiBlue + cc.Bold,
		CmdShortDescr:   cc.HiBlue,
		Example:         cc.HiBlue + cc.Italic,
		ExecName:        cc.HiBlue + cc.Bold,
		Flags:           cc.HiBlue + cc.Bold,
		FlagsDescr:      cc.HiBlue,
		NoExtraNewlines: true,
		NoBottomNewline: true,
	})
	return root
}

// commandUsageTemplate is the usage of cobra with the command names padded
// before coloredcobra colors them, so the columns line up with and without
// color, and the flags wrapped by commandFlagUsages.
const commandUsageTemplate = `Usage:{{if .Runnable}}
  {{.UseLine}}{{end}}{{if .HasAvailableSubCommands}}
  {{.CommandPath}} [command]{{end}}{{if .HasExample}}

Examples:
{{.Example}}{{end}}{{if .HasAvailableSubCommands}}

Available Commands:{{range .Commands}}{{if (or .IsAvailableCommand (eq .Name "help"))}}
  {{CommandStyle (rpad .Name .NamePadding)}} {{CmdShortStyle .Short}}{{end}}{{end}}{{end}}{{if .HasAvailableLocalFlags}}

Flags:
{{FlagStyle (cxFlagUsages .LocalFlags)}}{{end}}{{if .HasAvailableInheritedFlags}}

Global Flags:
{{FlagStyle (cxFlagUsages .InheritedFlags)}}{{end}}{{if .HasAvailableSubCommands}}

Use "{{.CommandPath}} [command] --help" for more information about a command.{{end}}
`

// commandFlagUsageWidth is the column the flag help wraps at.
const commandFlagUsageWidth = 80

// commandFlagUsages returns the help of flags wrapped at
// commandFlagUsageWidth.
func commandFlagUsages(flags *pflag.FlagSet) string {
	return strings.TrimRight(flags.FlagUsagesWrapped(commandFlagUsageWidth), " \n")
}

// commandRun runs the cx command tree with args, the arguments of cx. A first
// argument that names a command runs it, anything else runs the root, as cx
// did before the tree existed, so a flag value is never taken for a command.
func commandRun(root *cobra.Command, args []string) {
	if len(args) > 0 {
		for _, sub := range root.Commands() {
			if sub.Name() == args[0] {
				if sub.Run == nil {
					break
				}
				sub.Run(sub, args[1:])
				return
			}
		}
	}
	root.Run(root, args)
}

// commandRootAnnotation marks the root of the cx command tree, which another
// program may have added under its own root.
const commandRootAnnotation = "cx-root"

// commandRootRunning is the cx root of the command that runs, for the help
// that the flags of runStart print. Mounted, its path starts with the parent.
var commandRootRunning *cobra.Command

// commandRootOf returns the cx root of command.
func commandRootOf(command *cobra.Command) *cobra.Command {
	for command.Annotations[commandRootAnnotation] == "" && command.HasParent() {
		command = command.Parent()
	}
	return command
}

// commandRootRun compiles and runs the source files of args.
func commandRootRun(command *cobra.Command, args []string) {
	commandRootRunning = commandRootOf(command)
	// The graphics library runs GL and GLFW on the main thread.
	runtime.LockOSThread()
	runtime.GOMAXPROCS(2)
	compileropcodes.LibraryCompilerSet(embedding.Compiler{})
	if code := runMain(args, nil); code != valuetypes.CXSuccess {
		os.Exit(code)
	}
	operationCountPrint()
}

// commandRootAlias returns a command that runs the root with its own name
// put back in front of the arguments, for cx env and cx version, which the
// root reads as words.
func commandRootAlias(aliasName, short string) *cobra.Command {
	return &cobra.Command{
		Use:                aliasName,
		Short:              short,
		DisableFlagParsing: true,
		Run: func(command *cobra.Command, args []string) {
			commandRootRun(command, append([]string{aliasName}, args...))
		},
	}
}

// commandExitRun returns the Run of a command of cx that runs run and exits
// with the exit code it returns.
func commandExitRun(run func(*cobra.Command, []string) int) func(*cobra.Command, []string) {
	return func(command *cobra.Command, args []string) {
		commandRootRunning = commandRootOf(command)
		compileropcodes.LibraryCompilerSet(embedding.Compiler{})
		os.Exit(commandCodeOf(run, command, args))
	}
}

// commandHelpOf prints the help of command to stdout.
func commandHelpOf(command *cobra.Command) {
	if err := command.Help(); err != nil {
		fmt.Fprintln(os.Stderr, err)
	}
}

// commandUsageOf prints the usage of command to stderr, after a usage error.
func commandUsageOf(command *cobra.Command) {
	if err := command.Usage(); err != nil {
		fmt.Fprintln(os.Stderr, err)
	}
}

// commandRootPrinted returns the cx root whose help runStart prints, the
// running one, or a new one when no command of the tree runs.
func commandRootPrinted() *cobra.Command {
	if commandRootRunning != nil {
		return commandRootRunning
	}
	return RootCommand()
}

// commandHelpPrint prints the help of the cx root to stdout, for the help
// words and flags runStart reads.
func commandHelpPrint() {
	commandHelpOf(commandRootPrinted())
}

// commandUsagePrint prints the usage of the cx root to stderr, after a
// usage error of the flags runStart reads.
func commandUsagePrint() {
	commandUsageOf(commandRootPrinted())
}

// commandRootFlags returns the flags of cx for its help, made from the flag
// set runStart parses, with each one letter alias as the short form.
func commandRootFlags() *pflag.FlagSet {
	options := defaultCmdFlags()
	goFlags := flag.NewFlagSet("cx", flag.ContinueOnError)
	flagsDefine(goFlags, &options)
	aliases := map[string]string{}
	for _, alias := range flagAliases {
		aliases[alias.flagAliasTarget] = alias.flagAliasName
	}
	goFlags.Bool("help", false, "Print this help")
	aliases["help"] = "h"
	return commandFlagsFromGo(goFlags, aliases)
}

// commandFlagsFromGo returns the flags of goFlags for a help, without the
// aliases named in aliases, which maps a flag to its alias. An alias of one letter
// becomes the short form of its flag, a longer one is named in the usage.
func commandFlagsFromGo(goFlags *flag.FlagSet, aliases map[string]string) *pflag.FlagSet {
	aliasNames := map[string]bool{}
	for _, alias := range aliases {
		aliasNames[alias] = true
	}
	helpFlags := pflag.NewFlagSet(goFlags.Name(), pflag.ContinueOnError)
	goFlags.VisitAll(func(goFlag *flag.Flag) {
		flagName := goFlag.Name
		if aliasNames[flagName] {
			return
		}
		helpFlag := pflag.PFlagFromGoFlag(goFlag)
		alias := aliases[flagName]
		if len(alias) == 1 {
			helpFlag.Shorthand = alias
		} else if alias != "" {
			helpFlag.Usage = strings.TrimSuffix(helpFlag.Usage, ".") + ". Also -" + alias + "."
		}
		helpFlags.AddFlag(helpFlag)
	})
	return helpFlags
}

// commandVersionLine returns the version of cx, the Go version and the commit
// time, from runtime/debug.BuildInfo, as the skywire and skycoin help shows.
func commandVersionLine() string {
	line := string(buildversion.Version())
	if goVersion := buildversion.GoVersion(); goVersion != "" {
		line += " built with " + string(goVersion)
		if commitTime := buildversion.CommitTime(); commitTime != "" {
			line += " on " + string(commitTime)
		}
	}
	return line
}

// commandCodeOf runs run and returns its exit code. It is the edge of the
// compile that a command such as cx build makes.
func commandCodeOf(run func(*cobra.Command, []string) int, command *cobra.Command, args []string) (code int) {
	defer assert.RunInvariantCatch(func(failure *assert.RunInvariantFailure) {
		code = int(programrun.RunInvariantFailurePrint(os.Stderr, failure))
	})
	return run(command, args)
}
