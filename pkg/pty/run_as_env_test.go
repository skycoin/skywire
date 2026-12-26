//go:build !windows && !js

package pty

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestRunAsEnvBase(t *testing.T) {
	env := []string{"PATH=/bin", "LC_ALL=C", "SECRET_TOKEN=x", "HOME=/root"}
	var own *runAs
	require.Equal(t, env, own.envBase(env))
	require.Equal(t, []string{"PATH=/bin", "LC_ALL=C"}, (&runAs{uid: 1000}).envBase(env))
}

func TestRunAsSame(t *testing.T) {
	var own *runAs
	alice := &runAs{uid: 1000}
	require.True(t, own.same(nil))
	require.False(t, own.same(alice))
	require.False(t, alice.same(nil))
	require.True(t, alice.same(&runAs{uid: 1000}))
	require.False(t, alice.same(&runAs{uid: 1001}))
}
