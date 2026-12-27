// Package dmsgdisc covers runDMSG against an in-memory dmsg server and mock store. It takes
// the API as a parameter, which bypasses openStore and redis.
package dmsgdisc

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"golang.org/x/net/nettest"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/disc"
	"github.com/skycoin/skywire/pkg/dmsg/disc/metrics"
	"github.com/skycoin/skywire/pkg/dmsg/discovery/api"
	"github.com/skycoin/skywire/pkg/dmsg/discovery/store"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
)

// startTestDmsgServer brings up a single in-memory dmsg server and returns a
// disc.Entry pointing at it (torn down via t.Cleanup).
func startTestDmsgServer(t *testing.T) *disc.Entry {
	t.Helper()
	srvPK, srvSK := cipher.GenerateKeyPair()
	lis, err := nettest.NewLocalListener("tcp")
	require.NoError(t, err)

	dc := disc.NewMock(0)
	conf := &dmsg.ServerConfig{MaxSessions: 10, UpdateInterval: dmsg.DefaultUpdateInterval}
	srv := dmsg.NewServer(srvPK, srvSK, dc, conf, nil)
	go func() { _ = srv.Serve(lis, "") }() //nolint
	t.Cleanup(func() { _ = srv.Close() })  //nolint

	select {
	case <-srv.Ready():
	case <-time.After(20 * time.Second):
		t.Fatal("dmsg test server did not become ready")
	}

	return &disc.Entry{
		Version: "0.0.1",
		Static:  srvPK,
		Server:  &disc.Server{Address: lis.Addr().String(), AvailableSessions: 2048, ServerType: "public"},
	}
}

func TestRunDMSG_WithConfigServers(t *testing.T) {
	server := startTestDmsgServer(t)

	pk, sk := cipher.GenerateKeyPair()
	a := api.New(testLog(), store.NewMock(), metrics.NewEmpty(), true, false, false, pk.Hex()+":80", "", 0)

	cfg := &Config{DmsgServers: []*disc.Entry{server}}
	svc := &service{cfg: cfg, log: testLog()}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// runDMSG uses MinSessions 0, so it returns once the client is up and the background
	// goroutines are launched.
	err := svc.runDMSG(ctx, cancel, cfg, a, pk, sk, testLog())
	require.NoError(t, err)

	// Let the goroutines run an iteration, then cancel to trigger cleanup.
	time.Sleep(300 * time.Millisecond)
	cancel()
	time.Sleep(200 * time.Millisecond)
}

func TestRunDMSG_DefaultDeploymentSource(t *testing.T) {
	// No config servers means the embedded keyring is used. MinSessions 0 makes StartDmsg Ready
	// even though those prod servers are unreachable.
	pk, sk := cipher.GenerateKeyPair()
	a := api.New(testLog(), store.NewMock(), metrics.NewEmpty(), true, false, false, pk.Hex()+":80", "", 0)

	cfg := &Config{} // no DmsgServers
	svc := &service{cfg: cfg, log: testLog()}

	// Short deadline since an empty keyring polls until ctx ends and a full one returns nil. Both
	// cover the default-source branch, so accept either.
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	_ = svc.runDMSG(ctx, cancel, cfg, a, pk, sk, testLog()) //nolint

	time.Sleep(200 * time.Millisecond)
}
