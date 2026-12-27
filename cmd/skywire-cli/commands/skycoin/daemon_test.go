// Package cliskycoin cmd/skywire-cli/commands/skycoin/daemon_test.go c4-vis-cli
package cliskycoin

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/app/appserver"
)

func TestDaemonPortFree(t *testing.T) {
	daemon := func(name string, args ...string) *appserver.AppState {
		return &appserver.AppState{AppConfig: appserver.AppConfig{Name: name, Args: args}}
	}
	require.Equal(t, 6420, daemonPortFree(nil))
	require.Equal(t, 6422, daemonPortFree([]*appserver.AppState{daemon("skycoin-daemon")}))
	require.Equal(t, 6422, daemonPortFree([]*appserver.AppState{
		daemon("skycoin-daemon"),
		daemon("skycoin-daemon-b", "skycoin", "daemon", "--web-interface-port", "6424"),
		daemon("skychat", "--web-interface-port", "6422"),
	}))
}
