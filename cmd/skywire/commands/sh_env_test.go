//go:build unix

// Package commands cmd/skywire/commands/sh_env_test.go c4-vis-cli
package commands

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"mvdan.cc/sh/v3/expand"
	"mvdan.cc/sh/v3/interp"
	"mvdan.cc/sh/v3/syntax"
)

// skywire in the shell sees the variables the shell gives a command, and they
// end with it.
func TestShellVariablesReachSkywire(t *testing.T) {
	t.Setenv("SKYENV", "") // restores it after the test
	require.NoError(t, os.Unsetenv("SKYENV"))
	conf := filepath.Join(t.TempDir(), "my.conf")
	require.NoError(t, os.WriteFile(conf, []byte("STCPRPORT=45678\n"), 0o600))
	const gen = "skywire cli config gen -n --nofetch"
	sh := func(line string) int {
		file, err := syntax.NewParser().Parse(strings.NewReader(line), "")
		require.NoError(t, err)
		var out, errb bytes.Buffer
		r, err := interp.New(interp.StdIO(nil, &out, &errb), interp.Env(expand.ListEnviron(append(os.Environ(), "CONF="+conf)...)),
			interp.ExecHandlers(func(interp.ExecHandlerFunc) interp.ExecHandlerFunc {
				return func(ctx context.Context, args []string) error {
					code, ok := execSkywire(ctx, args)
					require.True(t, ok)
					require.Zero(t, code, errb.String())
					return nil
				}
			}))
		require.NoError(t, err)
		require.NoError(t, r.Run(context.Background(), file))
		return strings.Count(out.String(), ` 45678`) // as a number, since a random key can hold the digits
	}
	require.Zero(t, sh(gen))
	require.Equal(t, 1, sh("SKYENV=$CONF "+gen))
	require.Equal(t, 1, sh("export SKYENV=$CONF; "+gen))
	require.Equal(t, 1, sh("SKYENV=$CONF "+gen+"; "+gen), "a prefix assignment ends with its command")
	require.Zero(t, sh("export SKYENV=$CONF; unset SKYENV; "+gen))
	require.Zero(t, sh("SKYENV=$CONF; "+gen), "a variable that is not exported stays in the shell")
	require.Empty(t, os.Getenv("SKYENV"))
}
