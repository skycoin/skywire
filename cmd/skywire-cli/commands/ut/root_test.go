// Package cliut cmd/skywire-cli/commands/ut/root_test.go c4-vis-cli
package cliut

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/bitfield/script"
	"github.com/spf13/pflag"
	"github.com/stretchr/testify/require"
)

func TestKeysWithin(t *testing.T) {
	uts := `[{"pk":"a","version":"v1"},{"pk":"b","version":"v2"},{"pk":"c"}]`
	got, err := keysWithin(uts, map[string]int{"a": 5, "b": 2}, 2)
	require.NoError(t, err)
	require.JSONEq(t, `[{"pk":"b","version":"v2"},{"pk":"c"}]`, got)
	_, err = keysWithin("", nil, 2)
	require.Error(t, err)
}

func TestDayReachedJQ(t *testing.T) {
	days := `{"d1":"75","d2":"74.99","d3":"0"}`
	reached := func(minimum int) string {
		out, err := script.Echo(days).JQ("[to_entries[] | select(" + dayReachedJQ(minimum) + ") | .key]").String()
		require.NoError(t, err)
		return out
	}
	require.JSONEq(t, `["d1"]`, reached(75))
	require.JSONEq(t, `["d1","d2"]`, reached(0))
}

func TestWriteCacheJSON(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "uptimes.json")
	writeCacheJSON(path, "[1]")
	writeCacheJSON(path, "[2]")
	got, err := os.ReadFile(path) //nolint:gosec
	require.NoError(t, err)
	require.Equal(t, "[2]", string(got))
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.Len(t, entries, 1, "no temporary file may stay")
}

func TestCacheDirChosen(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	var dir string
	flags := pflag.NewFlagSet("ut", pflag.ContinueOnError)
	flags.StringVar(&dir, "cdu", cacheDirPath("dmsg://one:80"), "")
	one, two := cacheDirChosen(flags, "cdu", dir, "dmsg://one:80"), cacheDirChosen(flags, "cdu", dir, "dmsg://two:80")
	require.NotEqual(t, one, two, "each server has its own file")
	require.NoError(t, flags.Set("cdu", ""))
	require.Empty(t, cacheDirChosen(flags, "cdu", dir, "dmsg://two:80"), "an empty directory turns the cache off")
}
