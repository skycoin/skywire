package cliroute

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cmdutil"
	"github.com/skycoin/skywire/pkg/routing"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

type visorWithRules struct {
	visorapi.API
	rules []routing.Rule
}

func (v visorWithRules) RoutingRules() ([]routing.Rule, error) { return v.rules, nil }

// The first column is what `route rm` and `route -i` take, not the ID the
// packet gets for the next visor.
func TestRulesAreListedByTheirOwnID(t *testing.T) {
	local, remote := mustPK(t), mustPK(t)
	rules := []routing.Rule{
		routing.ForwardRule(time.Minute, 11, 22, uuid.New(), local, remote, 1, 2),
		routing.IntermediaryForwardRule(time.Minute, 33, 44, uuid.New()),
	}
	ids := func(table string) (got []string) {
		for line := range strings.SplitSeq(table, "\n") {
			if f := strings.Fields(line); len(f) > 6 && f[0] != "id" {
				got = append(got, f[0])
			}
		}
		return got
	}
	live, err := renderRoutingRulesLive(visorWithRules{rules: rules})
	require.NoError(t, err)
	require.Equal(t, []string{"11", "33"}, ids(live))

	var out bytes.Buffer
	list := lsRuleCmd
	run := list.Run
	defer func() { list.Run = run }()
	list.Run = func(cmd *cobra.Command, _ []string) { printRoutingRules(cmd.Flags(), rules...) }
	require.Zero(t, cmdutil.Run(context.Background(), RootCmd, []string{"ls"}, nil, &out, &out))
	require.Equal(t, []string{"11", "33"}, ids(out.String()))
}

func TestFlagBoolRefusesAnythingButABoolean(t *testing.T) {
	read := settingsCmd.Run
	defer func() { settingsCmd.Run = read }()
	var on bool
	settingsCmd.Run = func(cmd *cobra.Command, _ []string) { on = flagBool(cmd, "force-local") }
	for value, want := range map[string]bool{"true": true, "TRUE": true, "1": true, "false": false} {
		var out bytes.Buffer
		require.Zero(t, cmdutil.Run(context.Background(), RootCmd, []string{"settings", "--force-local", value}, nil, &out, &out), value)
		require.Equal(t, want, on, value)
	}
	var out bytes.Buffer
	require.NotZero(t, cmdutil.Run(context.Background(), RootCmd, []string{"settings", "--force-local", "yes"}, nil, &out, &out))
	require.Contains(t, out.String(), "true or false")
}

func TestPolicyBenchNeedsOneIteration(t *testing.T) {
	defer func(n int) { policyBenchIter = n }(policyBenchIter)
	policyBenchIter = 0
	require.ErrorContains(t, policyBenchCmd.RunE(policyBenchCmd, nil), "--iter must be at least 1")
}
