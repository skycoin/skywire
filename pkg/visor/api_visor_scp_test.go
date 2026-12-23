package visor

import (
	"bufio"
	"context"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	rpc "github.com/0magnet/gobrpc"
	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/dmsg/dmsgscp"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

// A peer that stalls after part of the payload must not hold a canceled copy.
func TestVisorSCPCancel(t *testing.T) {
	for _, dir := range []string{visorapi.VisorSCPDownload, visorapi.VisorSCPUpload} {
		t.Run(dir, func(t *testing.T) {
			local := filepath.Join(t.TempDir(), "f")
			if dir == visorapi.VisorSCPUpload {
				require.NoError(t, os.WriteFile(local, make([]byte, 1<<20), 0o600))
			}
			ours, peer := net.Pipe()
			defer peer.Close() //nolint:errcheck
			started := make(chan struct{})
			go func() {
				r := bufio.NewReader(peer)
				_, _ = r.ReadString('\n') //nolint:errcheck
				if dir == visorapi.VisorSCPDownload {
					_ = dmsgscp.WriteFileHeader(peer, 0o600, 1<<20, "f") //nolint:errcheck
					_, _ = dmsgscp.ReadAck(r)                            //nolint:errcheck
					_, _ = peer.Write(make([]byte, 1000))                //nolint:errcheck
				} else {
					_ = dmsgscp.WriteAck(peer)                //nolint:errcheck
					_, _ = dmsgscp.ReadHeader(r)              //nolint:errcheck
					_ = dmsgscp.WriteAck(peer)                //nolint:errcheck
					_, _ = io.ReadFull(r, make([]byte, 1000)) //nolint:errcheck
				}
				close(started)
			}()

			v := &Visor{}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			transfer := &scpTransfer{cancel: cancel}
			forget, err := v.scpTransfers.add("id", transfer)
			require.NoError(t, err)
			_, err = v.scpTransfers.add("id", transfer)
			require.Error(t, err)

			done := make(chan error, 1)
			go func() {
				done <- scpTransferRun(ctx, transfer, ours, visorapi.VisorSCPRequest{Direction: dir, LocalPath: local, RemotePath: "f"}, time.Minute)
			}()
			<-started
			p, err := v.VisorSCPProgress("id")
			require.NoError(t, err)
			require.EqualValues(t, 1<<20, p.Size)
			require.Less(t, p.Copied, p.Size)
			require.NoError(t, v.VisorSCPCancel("id"))
			select {
			case err := <-done:
				require.ErrorIs(t, err, errVisorSCPCanceled)
			case <-time.After(5 * time.Second):
				t.Fatal("copy still running after cancel")
			}
			_, serr := os.Stat(local)
			require.Equal(t, dir == visorapi.VisorSCPDownload, os.IsNotExist(serr))
			forget()
			require.Error(t, v.VisorSCPCancel("id"))
			_, err = v.VisorSCPProgress("id")
			require.Error(t, err)
		})
	}
}

type visorSCPBlocking struct {
	visorapi.API
	started, canceled chan struct{}
}

func (b *visorSCPBlocking) VisorSCP(visorapi.VisorSCPRequest) error {
	close(b.started)
	<-b.canceled
	return errVisorSCPCanceled
}

func (b *visorSCPBlocking) VisorSCPCancel(string) error {
	close(b.canceled)
	return nil
}

func (b *visorSCPBlocking) VisorSCPProgress(string) (*visorapi.VisorSCPTransferred, error) {
	return &visorapi.VisorSCPTransferred{Copied: 5, Size: 9}, nil
}

// The CLI cancels over the connection its copy is still waiting on.
func TestVisorSCPCancelSameRPCConn(t *testing.T) {
	api := &visorSCPBlocking{started: make(chan struct{}), canceled: make(chan struct{})}
	srv := rpc.NewServer()
	require.NoError(t, registerVisorRPC(srv, visorapi.RPCPrefix, &RPC{visor: api, log: logging.MustGetLogger("test")}))
	a, b := net.Pipe()
	go srv.ServeConn(a)
	rc := visorapi.NewRPCClient(nil, b, visorapi.RPCPrefix, 0)
	done := make(chan error, 1)
	go func() { done <- rc.VisorSCP(visorapi.VisorSCPRequest{ID: "id"}) }()
	<-api.started
	p, err := rc.VisorSCPProgress("id")
	require.NoError(t, err)
	require.Equal(t, visorapi.VisorSCPTransferred{Copied: 5, Size: 9}, *p)
	require.NoError(t, rc.VisorSCPCancel("id"))
	select {
	case err := <-done:
		require.ErrorContains(t, err, "canceled")
	case <-time.After(5 * time.Second):
		t.Fatal("VisorSCP did not return")
	}
}
