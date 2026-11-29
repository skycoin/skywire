package clivisor

import (
	"reflect"
	"testing"

	"github.com/spf13/cobra"
)

// An args string that starts with -- reaches the app, not cobra.
func TestAppArgsSplitFlagsKeepsDashedAppArgs(t *testing.T) {
	cases := []struct {
		raw  []string
		want []string
	}{
		{[]string{"skychat", "--pair-enable --persist"}, []string{"skychat", "--pair-enable --persist"}},
		{[]string{"skychat", "--pair-enable", "--persist"}, []string{"skychat", "--pair-enable --persist"}},
		{[]string{"skychat", "--", "--persist"}, []string{"skychat", "--persist"}},
		{[]string{"--rpc", "host:1", "skychat", "--persist"}, []string{"skychat", "--persist"}},
		{[]string{"--rpc=host:1", "skychat", "--persist"}, []string{"skychat", "--persist"}},
	}
	for _, c := range cases {
		cmd := &cobra.Command{Use: "args"}
		var rpc string
		cmd.Flags().StringVar(&rpc, "rpc", "", "")
		got, err := appArgsSplitFlags(cmd, c.raw)
		if err != nil {
			t.Fatalf("%q: %v", c.raw, err)
		}
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("%q: got %q, want %q", c.raw, got, c.want)
		}
		if c.raw[0] != "skychat" && rpc != "host:1" {
			t.Errorf("%q: rpc flag not parsed, got %q", c.raw, rpc)
		}
	}
	for _, raw := range [][]string{{"skychat"}, {"--rpc", "host:1"}} {
		cmd := &cobra.Command{Use: "args"}
		cmd.Flags().String("rpc", "", "")
		if _, err := appArgsSplitFlags(cmd, raw); err == nil {
			t.Errorf("%q: want a usage error", raw)
		}
	}
}
