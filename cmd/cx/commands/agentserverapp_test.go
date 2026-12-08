//go:build !js && !tinygo

package commands

import (
	"compress/gzip"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	api "github.com/skycoin/skycoin-cx-agents/agent-server-api-go"

	"github.com/skycoin/skywire/pkg/app/appserver"
	"github.com/skycoin/skywire/pkg/app/launcher"
	"github.com/skycoin/skywire/pkg/logging"
)

// TestAgentServerAppTurn runs agent-server as a launcher app with no cx
// binary on PATH, reads its GUI with and without gzip, and runs one turn
// of the built in cx-agent on the stub model through its API.
func TestAgentServerAppTurn(t *testing.T) {
	AppRegister()
	t.Setenv("PATH", t.TempDir())
	dir := t.TempDir()
	addressFile := filepath.Join(dir, "address.txt")

	procM, err := appserver.NewProcManager(nil, nil, nil, nil, ":0", "")
	require.NoError(t, err)
	defer procM.Close() //nolint:errcheck

	ac := appserver.AppConfig{Name: "agents", Binary: AgentServerAppName, Args: []string{"-listen=127.0.0.1:0", "-address-file=" + addressFile}, Port: 79}
	conf := launcher.AppLauncherConfig{
		Apps:       []appserver.AppConfig{ac},
		ServerAddr: ":0",
		BinPath:    filepath.Join(dir, "bin"),
		LocalPath:  filepath.Join(dir, "local"),
	}
	l, err := launcher.NewLauncher(logging.MustGetLogger("agent_server_app_test"), conf, nil, nil, procM)
	require.NoError(t, err)

	require.NoError(t, l.StartApp("agents", nil, nil))
	defer l.StopApp("agents") //nolint:errcheck
	var token string
	require.Eventually(t, func() bool {
		state, ok := l.AppState("agents")
		if ok {
			token = state.OTP
		}
		return token != ""
	}, 30*time.Second, 20*time.Millisecond, "agent-server did not publish its token")
	address, err := os.ReadFile(addressFile) //nolint:gosec // the test's own temp file
	require.NoError(t, err)
	base := string(address)

	for _, acceptEncoding := range []string{"gzip", "identity"} {
		request, err := http.NewRequest(http.MethodGet, base+"/agent-server.wasm", nil)
		require.NoError(t, err)
		request.Header.Set("Accept-Encoding", acceptEncoding)
		response, err := http.DefaultClient.Do(request)
		require.NoError(t, err)
		var body io.Reader = response.Body
		if acceptEncoding == "gzip" {
			require.Equal(t, "gzip", response.Header.Get("Content-Encoding"))
			body, err = gzip.NewReader(response.Body)
			require.NoError(t, err)
		}
		head := make([]byte, 4)
		_, err = io.ReadFull(body, head)
		require.NoError(t, err)
		require.NoError(t, response.Body.Close())
		require.Equal(t, "\x00asm", string(head), "Accept-Encoding %s", acceptEncoding)
	}

	client := api.ClientMake(base, token)
	_, err = client.SandboxCreate(api.SandboxCreate{SandboxName: "visor"})
	require.NoError(t, err)
	maxCost := 0.0
	started, err := client.RunStart(api.RunStart{Sandbox: "visor", Agent: api.AgentNameDefault, UserRequestText: "Hi from the visor", Mode: api.ModeRecord, Backend: api.BackendStub, Cache: api.CacheOff, Executor: api.ExecutorAuto, MaxCostUSD: &maxCost})
	require.NoError(t, err)
	var ended api.Run
	require.Eventually(t, func() bool {
		ended, err = client.RunShow(started.Identifier)
		return err == nil && !api.RunActive(ended.State)
	}, 2*time.Minute, 50*time.Millisecond, "the turn did not end")
	require.Equal(t, api.RunStateIdle, ended.State)
	require.Len(t, ended.Turns, 1)
	require.Equal(t, 0, ended.Turns[0].ExitCode)
	require.Contains(t, ended.Turns[0].Answer, "Hi from the visor")

	proc, ok := procM.ProcByName("agents")
	require.True(t, ok)
	lines, err := proc.Logs().LogsSince(time.Time{})
	require.NoError(t, err)
	require.NotContains(t, strings.Join(lines, "\n"), token, "the token reached the app log")
}
