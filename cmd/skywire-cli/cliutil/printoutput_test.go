package cliutil

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/skycoin/skywire/pkg/cliout"
	"github.com/skycoin/skywire/pkg/cmdutil"
)

func TestPrintOutputExitsOnFailure(t *testing.T) {
	for _, tc := range []struct {
		filter string
		value  any
		code   int
	}{
		{".", 1, 0}, {".[", 1, 1}, {".a", []int{1}, 1}, {".", make(chan int), 1},
	} {
		c := &cobra.Command{Use: "x", Run: func(cmd *cobra.Command, _ []string) { PrintOutput(cmd.Flags(), tc.value, "") }}
		c.Flags().String(cliout.JQFlag, "", "")
		var out bytes.Buffer
		if code := cmdutil.Run(context.Background(), c, []string{"--" + cliout.JQFlag, tc.filter}, strings.NewReader(""), &out, &out); code != tc.code {
			t.Errorf("%q over %T: exit %d, want %d (%s)", tc.filter, tc.value, code, tc.code, out.String())
		}
	}
}
