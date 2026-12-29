package cx

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
	"github.com/skycoin/skycoin-cx/t0-cx-library-driver/t0-cx-core-hostpath"
	sandbox "github.com/skycoin/skycoin-cx/t0-cx-library-driver/t1-cx-core-sandbox"
	"github.com/skycoin/skycoin-cx/t0-cx-library-driver/t2-cx-host-sandboxfiles"
	"github.com/skycoin/skycoin-cx/t2-cx-library-cxshell"
)

// shellCommand is the first argument of cx that runs cxshell, the shell
// inside the executor, decision D172.
const shellCommand = "shell"

// shellOptions holds the flags of cx shell.
type shellOptions struct {
	shellOptionsFileSystem *string
	shellOptionsSandbox    *string
	shellOptionsScript     *string
	shellOptionsClock      *int64
	shellOptionsBuiltins   *bool
}

// shellFlagsDefine registers the flags of cx shell on commandLine.
func shellFlagsDefine(commandLine *flag.FlagSet) shellOptions {
	return shellOptions{
		shellOptionsFileSystem: commandLine.String("file-system", "", "Backing of the files: os, the host directory --sandbox names, or memory, a ram disk that starts empty. Defaults to os, and to memory under js/wasm."),
		shellOptionsSandbox:    commandLine.String("sandbox", "", "Directory the files of the os backing are confined to. Defaults to the working directory."),
		shellOptionsScript:     commandLine.String("c", "", "Script to run. Without -c the script is the file named by the first argument, or standard input."),
		shellOptionsClock:      commandLine.Int64("clock", 0, "Time date prints, in seconds since 1970 UTC. The host clock is never read."),
		shellOptionsBuiltins:   commandLine.Bool("builtins", false, "Print the names of the cxshell builtins and exit."),
	}
}

// commandShell returns cx shell, which parses its own arguments with the
// flag set of shellFlagsDefine. Its flags are only for the help.
func commandShell() *cobra.Command {
	command := &cobra.Command{
		Use:   shellCommand + " [flags] [-c script | file] [arguments]",
		Short: "Run a shell script with the in-process builtins of cxshell",
		Long: `cxshell runs a shell script with in-process builtins on a file backing. It
runs no host program and reads no host path, environment, network or clock.
The same script gives the same output and file tree on every backing and
host.`,
		DisableFlagParsing:    true,
		DisableFlagsInUseLine: true,
		Run:                   commandExitRun(shellRun),
	}
	goFlags := flag.NewFlagSet("cx shell", flag.ContinueOnError)
	shellFlagsDefine(goFlags)
	goFlags.Bool("help", false, "Print this help")
	command.Flags().AddFlagSet(commandFlagsFromGo(goFlags, map[string]string{"help": "h"}))
	return command
}

// shellRun runs cx shell with args, the arguments after "shell", and
// returns the exit code of the script.
func shellRun(command *cobra.Command, args []string) int {
	commandLine := flag.NewFlagSet("cx shell", flag.ContinueOnError)
	commandLine.SetOutput(os.Stderr)
	options := shellFlagsDefine(commandLine)
	fileSystemName, directory, script := options.shellOptionsFileSystem, options.shellOptionsSandbox, options.shellOptionsScript
	clock, builtins := options.shellOptionsClock, options.shellOptionsBuiltins
	commandLine.Usage = func() {}
	if err := commandLine.Parse(args); err != nil {
		if err == flag.ErrHelp {
			commandHelpOf(command)
			return valuetypes.CXSuccess
		}
		commandUsageOf(command)
		return valuetypes.CXCompilationError
	}
	if *builtins {
		for i, commandName := range cxshell.CommandNames() {
			if i > 0 {
				fmt.Print(" ")
			}
			fmt.Print(commandName)
		}
		fmt.Println()
		return valuetypes.CXSuccess
	}
	arguments := commandLine.Args()
	text := cxshell.ScriptText(*script)
	var stdin io.Reader = os.Stdin
	scriptGiven := false
	commandLine.Visit(func(given *flag.Flag) { scriptGiven = scriptGiven || given.Name == "c" })
	switch {
	case scriptGiven:
	case len(arguments) > 0:
		scriptFile, err := hostpath.ShellScriptFileNew(arguments[0])
		if err != nil {
			fmt.Fprintf(os.Stderr, "cx shell: script: %v\n", err)
			return valuetypes.CXCompilationError
		}
		content, err := os.ReadFile(scriptFile.Text())
		if err != nil {
			fmt.Fprintf(os.Stderr, "cx shell: %v\n", err)
			return valuetypes.CXCompilationError
		}
		text, arguments = cxshell.ScriptText(content), arguments[1:]
	default:
		content, err := io.ReadAll(os.Stdin)
		if err != nil {
			fmt.Fprintf(os.Stderr, "cx shell: %v\n", err)
			return valuetypes.CXCompilationError
		}
		text, stdin = cxshell.ScriptText(content), strings.NewReader("")
	}
	sandboxRoot, err := hostpath.SandboxRootNew(*directory)
	if err != nil {
		fmt.Fprintf(os.Stderr, "cx shell: cannot open the sandbox: %v\n", err)
		return valuetypes.CXCompilationError
	}
	fileSystem, fileError := sandboxfiles.FileSystemOpen(sandbox.FileSystemBackingName(*fileSystemName), sandboxRoot)
	if fileError != nil {
		fmt.Fprintf(os.Stderr, "cx shell: cannot open the sandbox: %s\n", fileError.FileErrorText)
		return valuetypes.CXCompilationError
	}
	defer func() {
		if err := sandboxfiles.FileSystemClose(fileSystem); err != nil {
			fmt.Fprintf(os.Stderr, "cx shell: %v\n", err)
		}
	}()
	return cxshell.Run(context.Background(), text, cxshell.Options{
		OptionsFileSystem: fileSystem,
		OptionsStdin:      stdin,
		OptionsStdout:     os.Stdout,
		OptionsStderr:     os.Stderr,
		OptionsArguments:  arguments,
		OptionsClock:      *clock,
	})
}
