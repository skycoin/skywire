package console

import (
	"bufio"
	"os"
	"path/filepath"
	"strings"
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

// historyFile keeps a console's history in a file: the last size lines are
// read at the start, and each line entered is appended as it is run, so tabs
// sharing the file each add their own.
type historyFile struct {
	path string
	size int
}

// load reads the last size lines of the file, and cuts the file to them when
// it has grown past twice that.
func (h historyFile) load() []string {
	f, err := os.Open(h.path)
	if err != nil {
		return nil
	}
	var lines []string
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		if l := sc.Text(); l != "" {
			lines = append(lines, l)
		}
	}
	f.Close() //nolint:errcheck,gosec // read-only
	if len(lines) > h.size {
		if len(lines) > 2*h.size {
			h.rewrite(lines[len(lines)-h.size:])
		}
		lines = lines[len(lines)-h.size:]
	}
	return lines
}

// rewrite replaces the file with lines, through a new file renamed over it.
func (h historyFile) rewrite(lines []string) {
	tmp := h.path + ".tmp"
	if err := os.WriteFile(tmp, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		return
	}
	if err := os.Rename(tmp, h.path); err != nil {
		os.Remove(tmp) //nolint:errcheck,gosec // nothing more to do
	}
}

// add appends line to the file.
func (h historyFile) add(line string) {
	if line == "" || strings.ContainsAny(line, "\n\r") {
		return
	}
	f, err := os.OpenFile(h.path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return
	}
	f.WriteString(line + "\n") //nolint:errcheck,gosec // history is best effort
	f.Close()                  //nolint:errcheck,gosec // as above
}
