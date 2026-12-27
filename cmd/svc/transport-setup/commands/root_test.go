// Package commands tests the transport-setup command tree. The RootCmd.Run closure boots
// a dmsg-serving node and is not unit-tested.
package commands

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/skycoin/skywire/pkg/cmdutil"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
)

// TestMain swaps in an http.DefaultClient without keep-alives, because under -count a
// pooled connection to a closed test server fails with "connection refused".
func TestMain(m *testing.M) {
	orig := http.DefaultClient
	http.DefaultClient = &http.Client{Transport: &http.Transport{DisableKeepAlives: true}}
	code := m.Run()
	http.DefaultClient = orig
	os.Exit(code)
}

func TestExampleJSON(t *testing.T) {
	out := cmdutil.ExampleJSON(map[string]string{"k": "v"})
	require.Contains(t, out, "\"k\"")

	// Unmarshalable value (channel) → json.MarshalIndent fails → "".
	require.Equal(t, "", cmdutil.ExampleJSON(make(chan int)))
}

func TestGenerateExamples(t *testing.T) {
	out := generateExamples()
	require.NotEmpty(t, out)
	require.Contains(t, out, "Request/Response Examples:")
	require.Contains(t, out, "POST /add")
	require.Contains(t, out, "POST /remove")
	require.Contains(t, out, "GET /{pk}/transports")
}

func TestRootCmd_Metadata(t *testing.T) {
	require.Equal(t, "Transport setup server for skywire", RootCmd.Short)
	require.NotNil(t, RootCmd.Run)
	require.NotNil(t, RootCmd.Flags().Lookup("config"))
	require.NotNil(t, RootCmd.Flags().Lookup("loglvl"))

	// add/rm/list subcommands registered in init().
	names := map[string]bool{}
	for _, c := range RootCmd.Commands() {
		names[c.Name()] = true
	}
	require.True(t, names["add"])
	require.True(t, names["rm"])
	require.True(t, names["list"])
}

func TestExecute_Help(t *testing.T) {
	defer RootCmd.SetArgs(nil)
	RootCmd.SetArgs([]string{"--help"})
	RootCmd.SetOut(os.NewFile(0, os.DevNull))
	RootCmd.SetErr(os.NewFile(0, os.DevNull))
	require.NotPanics(t, Execute)
}

// newServer starts an httptest server with keep-alives off and idle connections evicted,
// so bitfield/script's shared http.DefaultClient never reuses a stale connection.
func newServer(t *testing.T, h http.HandlerFunc) *httptest.Server {
	t.Helper()
	closeIdle()
	srv := httptest.NewUnstartedServer(h)
	srv.Config.SetKeepAlivesEnabled(false)
	srv.Start()
	t.Cleanup(func() {
		srv.Close()
		closeIdle()
	})
	return srv
}

func closeIdle() {
	if tr, ok := http.DefaultTransport.(*http.Transport); ok {
		tr.CloseIdleConnections()
	}
}

// silenceStdout points os.Stdout at /dev/null for the test. It is a file, not an os.Pipe,
// because pipe churn races with the HTTP transport's file descriptors.
func silenceStdout(t *testing.T) {
	t.Helper()
	orig := os.Stdout
	devnull, err := os.Open(os.DevNull)
	require.NoError(t, err)
	os.Stdout = devnull
	t.Cleanup(func() {
		os.Stdout = orig
		_ = devnull.Close() //nolint
	})
}

// restoreGlobals snapshots the subcommand flag globals and returns a restore.
func restoreGlobals() func() {
	sFrom, sTo, sID, sType, sAddr, sNice := fromPK, toPK, tpID, tpType, tpsnAddr, nice
	return func() {
		fromPK, toPK, tpID, tpType, tpsnAddr, nice = sFrom, sTo, sID, sType, sAddr, sNice
	}
}

func TestAddTPCmd_Run(t *testing.T) {
	defer restoreGlobals()()

	var hit bool
	srv := newServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Connection", "close")
		require.Equal(t, "/add", r.URL.Path)
		hit = true
		_, _ = io.WriteString(w, `{"id":"e7a7f1b3-c040-47f8-9e12-a0a1459b3456","type":"stcpr"}`) //nolint
	})

	from, _ := cipher.GenerateKeyPair()
	to, _ := cipher.GenerateKeyPair()
	fromPK = from.Hex()
	toPK = to.Hex()
	tpType = "stcpr"
	tpsnAddr = srv.URL
	silenceStdout(t)

	nice = false
	require.NotPanics(t, func() { addTPCmd.Run(addTPCmd, nil) })
	require.True(t, hit)

	// Pretty-print branch.
	nice = true
	require.NotPanics(t, func() { addTPCmd.Run(addTPCmd, nil) })
}

func TestRmTPCmd_Run(t *testing.T) {
	defer restoreGlobals()()

	var hit bool
	srv := newServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Connection", "close")
		require.Equal(t, "/remove", r.URL.Path)
		hit = true
		_, _ = io.WriteString(w, `{"success":true}`) //nolint
	})

	from, _ := cipher.GenerateKeyPair()
	fromPK = from.Hex()
	tpID = uuid.New().String()
	tpsnAddr = srv.URL
	nice = false
	silenceStdout(t)

	require.NotPanics(t, func() { rmTPCmd.Run(rmTPCmd, nil) })
	require.True(t, hit)
}

func TestListTPCmd_Run(t *testing.T) {
	defer restoreGlobals()()

	from, _ := cipher.GenerateKeyPair()
	var hit bool
	srv := newServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Connection", "close")
		require.Equal(t, "/"+from.Hex()+"/transports", r.URL.Path)
		hit = true
		_, _ = io.WriteString(w, `[{"id":"e7a7f1b3-c040-47f8-9e12-a0a1459b3456","type":"stcpr"}]`) //nolint
	})

	fromPK = from.Hex()
	tpsnAddr = srv.URL
	nice = false
	silenceStdout(t)

	require.NotPanics(t, func() { listTPCmd.Run(listTPCmd, nil) })
	require.True(t, hit)
}
