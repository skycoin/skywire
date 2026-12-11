package cxshell

import (
	"io"

	sandbox "github.com/skycoin/skycoin-cx/t0-cx-library-driver/t1-cx-runtime-sandbox"
)

// Options are the inputs of a run other than the script. The environment
// and the arguments stay []string, the type websh and interp take them as.
type Options struct {
	// OptionsFileSystem holds every file of the run. Required.
	OptionsFileSystem sandbox.FileSystem
	// OptionsStdin is the standard input, none when nil.
	OptionsStdin io.Reader
	// OptionsStdout and OptionsStderr take the output, dropped when nil.
	OptionsStdout io.Writer
	OptionsStderr io.Writer
	// OptionsEnvironment is NAME=VALUE pairs added to the fixed
	// environment. The host environment is never read.
	OptionsEnvironment []string
	// OptionsArguments are $1, $2 and on.
	OptionsArguments []string
	// OptionsClock is the time date prints, in seconds since 1970 UTC.
	// sleep moves it on instead of waiting.
	OptionsClock int64
	// OptionsCommandBudget and OptionsOutputLimit take their defaults when 0.
	OptionsCommandBudget int
	OptionsOutputLimit   int
}
