// Package visor pkg/visor/transport_rpc.go c3-vis-core
// TransportRPC serves the visor RPC over transports (VisorRPCPacket, route ID 0), no DMSG.
// Only PKs in the `hypervisors` config field or the dmsgpty whitelist may open streams.
package visor

import (
	"sync"

	rpc "github.com/0magnet/gobrpc"

	"github.com/skycoin/skywire/pkg/cipher"

	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/pty"
	"github.com/skycoin/skywire/pkg/transport"
)

// TransportRPCServer serves the visor's RPC over transport virtual streams.
type TransportRPCServer struct {
	log       *logging.Logger
	rpcServer *rpc.Server
	whitelist pty.Whitelist
	sessions  *pty.PeerSessions
	// onRejected, when set, is told about each peer refused for not being
	// whitelisted — the pairing list feeds on it.
	onRejected func(cipher.PubKey)
	mux        *transport.VStreamMux
	done       chan struct{}
	once       sync.Once
}

// NewTransportRPCServer creates the server with the live-consulted whitelist. mux MUST be
// the one registered via tm.SetVisorRPCHandler and used to dial, or responses hang.
func NewTransportRPCServer(
	log *logging.Logger,
	rpcServer *rpc.Server,
	whitelist pty.Whitelist,
	mux *transport.VStreamMux,
) *TransportRPCServer {
	srv := &TransportRPCServer{
		log:       log,
		rpcServer: rpcServer,
		whitelist: whitelist,
		mux:       mux,
		done:      make(chan struct{}),
	}

	return srv
}

// Serve starts accepting and serving RPC connections. Blocks until Close.
func (s *TransportRPCServer) Serve() {
	s.log.Info("Transport RPC server started (accepting VisorRPCPacket streams)")
	for {
		stream, err := s.mux.Accept()
		if err != nil {
			select {
			case <-s.done:
				return
			default:
			}
			s.log.WithError(err).Warn("Transport RPC accept failed")
			return
		}

		remotePK := stream.RemotePK()

		// Check whitelist.
		forget := s.sessions.Add(remotePK, func() { stream.Close() }) //nolint:errcheck,gosec
		if ok, err := s.whitelist.Get(remotePK); err != nil || !ok {
			s.log.WithField("remote_pk", remotePK.String()).
				Warn("Transport RPC rejected: PK not in whitelist")
			forget()
			if s.onRejected != nil {
				s.onRejected(remotePK)
			}
			stream.Close() //nolint:errcheck,gosec
			continue
		}

		s.log.WithField("remote_pk", remotePK.String()).
			Debug("Transport RPC connection accepted")

		go func() {
			defer forget()
			s.rpcServer.ServeConn(stream)
			stream.Close() //nolint:errcheck,gosec
		}()
	}
}

// SetRejectedHook installs the callback run for each refused peer.
func (s *TransportRPCServer) SetRejectedHook(f func(cipher.PubKey)) { s.onRejected = f }

// Close stops the server.
func (s *TransportRPCServer) Close() error {
	s.once.Do(func() {
		close(s.done)
		s.mux.Close() //nolint:errcheck,gosec
	})
	return nil
}
