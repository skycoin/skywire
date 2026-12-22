// Package cmdutil pkg/cmdutil/env_test.go c1-com-util
package cmdutil

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/skywireconfig/skyenvfile"
)

// envTree has two commands that print $CMDUTIL_ENV_TEST from their own
// goroutine and from one they start. "wait" first waits for release.
func envTree(started chan<- struct{}, release <-chan struct{}) *cobra.Command {
	root := &cobra.Command{Use: "t", SilenceUsage: true, SilenceErrors: true}
	show := func() {
		child := make(chan string)
		go func() { child <- Getenv("CMDUTIL_ENV_TEST") }()
		Printf("%s,%s,%s", Getenv("CMDUTIL_ENV_TEST"), <-child, skyenvfile.ResolvePath()) //nolint:errcheck,gosec
	}
	root.AddCommand(
		&cobra.Command{Use: "show", Run: func(*cobra.Command, []string) { show() }},
		&cobra.Command{Use: "wait", Run: func(*cobra.Command, []string) {
			close(started)
			<-release
			show()
		}},
	)
	return root
}

// Each run reads its own environment: the variable reaches neither the process,
// the next run, nor one going on at the same time.
func TestRunEnv(t *testing.T) {
	t.Setenv("CMDUTIL_ENV_TEST", "process")
	t.Setenv("SKYENV", "process.conf")
	started, release := make(chan struct{}), make(chan struct{})
	root := envTree(started, release)
	run := func(env []string, name string) string {
		var out bytes.Buffer
		if env == nil {
			require.Equal(t, 0, Run(context.Background(), root, []string{name}, nil, &out, &out))
		} else {
			require.Equal(t, 0, RunEnv(context.Background(), env, root, []string{name}, nil, &out, &out))
		}
		return out.String()
	}

	other := make(chan string)
	go func() { other <- run([]string{"CMDUTIL_ENV_TEST=other", "SKYENV=other.conf"}, "wait") }()
	<-started
	require.Equal(t, "mine,mine,my.conf", run([]string{"CMDUTIL_ENV_TEST=old", "CMDUTIL_ENV_TEST=mine", "SKYENV=my.conf"}, "show"))
	require.Equal(t, "process", os.Getenv("CMDUTIL_ENV_TEST"))
	close(release)
	require.Equal(t, "other,other,other.conf", <-other)

	require.Equal(t, "process,process,process.conf", run(nil, "show"))
	require.True(t, strings.HasPrefix(run([]string{"A=1"}, "show"), ",,"), "a variable the run was not given is unset")
}

// A run started by a run has its environment, and so do the programs it starts.
func TestRunEnvInherited(t *testing.T) {
	inner := &cobra.Command{Use: "t", SilenceUsage: true}
	inner.AddCommand(&cobra.Command{Use: "show", Run: func(*cobra.Command, []string) {
		cmd := exec.Command("sh", "-c", "echo $CMDUTIL_ENV_TEST")
		cmd.Env = Environ()
		out, err := cmd.Output()
		Print(Getenv("CMDUTIL_ENV_TEST"), " ", string(out), err) //nolint:errcheck,gosec
	}})
	outer := &cobra.Command{Use: "t", SilenceUsage: true}
	outer.AddCommand(&cobra.Command{Use: "outer", Run: func(c *cobra.Command, _ []string) {
		// inner has a tree of its own: a command does not overlap itself.
		Run(c.Context(), inner, []string{"show"}, nil, Stdout(), Stderr())
	}})
	var out bytes.Buffer
	require.Equal(t, 0, RunEnv(context.Background(), []string{"CMDUTIL_ENV_TEST=mine"}, outer, []string{"outer"}, nil, &out, &out))
	require.Equal(t, "mine mine\n<nil>", out.String())
}

func TestFlagGiven(t *testing.T) {
	var given bool
	root := &cobra.Command{Use: "t", SilenceUsage: true}
	c := &cobra.Command{Use: "c", Run: func(*cobra.Command, []string) { given = FlagGiven("rpc") }}
	c.Flags().String("rpc", "", "")
	root.AddCommand(c)
	for args, want := range map[string]bool{"c": false, "c --rpc x": true, "c --rpc=x": true, "c -- --rpc": false} {
		require.Equal(t, 0, Run(context.Background(), root, strings.Fields(args), nil, &bytes.Buffer{}, &bytes.Buffer{}))
		require.Equal(t, want, given, args)
	}
}
