package console

import (
	"os"
	"path/filepath"
)

// HistorySizeDefault is how many lines a history file keeps when
// Options.HistorySize is 0, as bash's HISTFILESIZE.
const HistorySizeDefault = 1000

// HistoryFileName is the history file in $HOME when $HISTFILE is not set.
const HistoryFileName = ".websh_history"

// HistoryFileDefault is $HISTFILE, else ~/.websh_history, else empty when
// there is no home directory.
func HistoryFileDefault() string {
	if f := os.Getenv("HISTFILE"); f != "" {
		return f
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, HistoryFileName)
}
