//go:build !js

package logging

import (
	"io"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// A logger on Stderr is checked for a terminal on every line: a first line
// written to a plain pipe must not leave the later lines on a tab's pipe
// uncolored.
func TestTextFormatterStderrTerminalPerLine(t *testing.T) {
	plainR, plainW, err := os.Pipe()
	require.NoError(t, err)
	tabR, tabW, err := os.Pipe()
	require.NoError(t, err)
	t.Cleanup(func() {
		for _, f := range []*os.File{plainR, plainW, tabR, tabW} {
			_ = f.Close() //nolint:errcheck
		}
	})
	TerminalFileAdd(tabW)
	t.Cleanup(func() { TerminalFileRemove(tabW) })

	stderrPrevious := Stderr
	t.Cleanup(func() { Stderr = stderrPrevious })
	m := NewMasterLogger()
	log := m.PackageLogger("test")

	line := func(w, r *os.File, msg string) string {
		Stderr = func() io.Writer { return w }
		log.Info(msg)
		buf := make([]byte, 4096)
		n, err := r.Read(buf)
		require.NoError(t, err)
		return string(buf[:n])
	}

	require.NotContains(t, line(plainW, plainR, "first"), "\x1b[")
	tab := line(tabW, tabR, "second")
	require.Contains(t, tab, "\x1b[")
	require.True(t, strings.Contains(tab, "second"))
}

type writerWrapped struct{ w io.Writer }

func (w writerWrapped) Write(p []byte) (int, error) { return w.w.Write(p) }

func (w writerWrapped) Unwrap() io.Writer { return w.w }

// A logger whose output wraps a terminal, as a visor run in a shell tab has,
// colors its lines.
func TestTextFormatterWrappedTerminalColored(t *testing.T) {
	r, w, err := os.Pipe()
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = r.Close() //nolint:errcheck
		_ = w.Close() //nolint:errcheck
	})
	TerminalFileAdd(w)
	t.Cleanup(func() { TerminalFileRemove(w) })

	m := NewMasterLogger()
	m.SetOutput(writerWrapped{w})
	m.PackageLogger("test").Info("wrapped")
	buf := make([]byte, 4096)
	n, err := r.Read(buf)
	require.NoError(t, err)
	require.Contains(t, string(buf[:n]), "\x1b[")
}
