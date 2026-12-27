// Package tui tests of the pure helpers, the argument splitter and tree walk. The draw
// loop needs a real terminal.
package tui

import (
	"strings"
	"testing"

	"github.com/rivo/uniseg"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"
)

func TestSplitArgs(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want []string
	}{
		{"empty", "", nil},
		{"plain", "cli visor ls", []string{"cli", "visor", "ls"}},
		{"extra spaces", "  cli   visor  ", []string{"cli", "visor"}},
		{"double quoted", `cli config gen -o "my path/out.json"`,
			[]string{"cli", "config", "gen", "-o", "my path/out.json"}},
		{"single quoted", `echo 'a b c'`, []string{"echo", "a b c"}},
		{"quote joins to word", `cli --name=foo" bar"`, []string{"cli", "--name=foo bar"}},
		{"empty quotes are an arg", `cli ""`, []string{"cli", ""}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := splitArgs(c.in)
			require.NoError(t, err)
			require.Equal(t, c.want, got)
		})
	}
}

func TestSplitArgsUnterminatedQuote(t *testing.T) {
	for _, in := range []string{`cli "oops`, `cli 'oops`, `"`} {
		_, err := splitArgs(in)
		require.Error(t, err, "unterminated quote in %q was not rejected", in)
	}
}

// TestEachDeepestFirstVisitsChildrenFirst checks the order, as parent-first would wrap a
// parent's help wrapper twice.
func TestEachDeepestFirstVisitsChildrenFirst(t *testing.T) {
	root := &cobra.Command{Use: "root"}
	cli := &cobra.Command{Use: "cli"}
	config := &cobra.Command{Use: "config"}
	cli.AddCommand(config)
	root.AddCommand(cli)

	var order []string
	eachDeepestFirst(root, func(c *cobra.Command) { order = append(order, c.CommandPath()) })

	pos := map[string]int{}
	for i, p := range order {
		pos[p] = i
	}
	require.Less(t, pos["root cli config"], pos["root cli"], "a child was visited after its parent")
	require.Less(t, pos["root cli"], pos["root"], "a child was visited after the root")
	require.Len(t, order, 3, "not every command was visited")
}

func TestWrapANSI(t *testing.T) {
	got := wrapANSI("\x1b[31mabcdef\x1b[0m gh\nij", 4)
	want := []string{"\x1b[31mabcd\x1b[0m", "\x1b[31mef\x1b[0m g\x1b[0m", "h", "ij"}
	require.Equal(t, want, got)
	for _, l := range got {
		require.LessOrEqual(t, uniseg.StringWidth(stripANSI(l)), 4)
	}
}

func stripANSI(s string) string {
	var b strings.Builder
	for len(s) > 0 {
		if s[0] == 0x1b {
			s = s[escapeLen(s):]
			continue
		}
		b.WriteByte(s[0])
		s = s[1:]
	}
	return b.String()
}
