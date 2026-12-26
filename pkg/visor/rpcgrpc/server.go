// Package rpcgrpc pkg/visor/rpcgrpc/server.go c3-vis-core
package rpcgrpc

import (
	"context"
	"fmt"
	"io"
	"net"
	"time"

	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	"github.com/skycoin/skywire/pkg/cipher"
	routeFinder "github.com/skycoin/skywire/pkg/deployment/rf/store"
	tpdstore "github.com/skycoin/skywire/pkg/deployment/tpd/store"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/routing"
	"github.com/skycoin/skywire/pkg/transport"
	tptypes "github.com/skycoin/skywire/pkg/transport/types"
)

// RouteHopInfo contains detailed information about a single hop in a route.
// Mirrors router.RouteHopInfo to avoid import cycles.
type RouteHopInfo struct {
	TpID   string
	From   string
	To     string
	TpType string
}

// PingRouteRef identifies one route in a mux set. It mirrors visor.PingRouteRef to avoid an
// import cycle.
type PingRouteRef struct {
	PK    cipher.PubKey
	Index int
}

// VisorAPI defines the interface for visor ping operations
type VisorAPI interface {
	DialPing(conf PingConf) error
	PingOnce(conf PingConf) (time.Duration, error)
	PingOnceWithEcho(conf PingConf, echoFull bool) (bytesSent, bytesReceived uint64, latency time.Duration, err error)
	StopPing(pk cipher.PubKey) error
	// StopPingRoute tears down one route of a mux set and leaves the others.
	StopPingRoute(ref PingRouteRef) error
	GetPingRoute(pk cipher.PubKey) []cipher.PubKey
	GetPingRouteDetails(pk cipher.PubKey) []RouteHopInfo
	// GetPingRouteDetailsAt returns the hops of one route, which the peer-keyed
	// GetPingRouteDetails cannot tell apart.
	GetPingRouteDetailsAt(ref PingRouteRef) []RouteHopInfo
	GetLastRouteCalcTime() time.Duration
	DialDmsgPing(pk cipher.PubKey) error
	DialDmsgPingViaServer(pk cipher.PubKey, serverPK cipher.PubKey) error
	DmsgPingOnce(conf PingConf) (time.Duration, error)
	DmsgPingOnceWithEcho(conf PingConf, echoFull bool) (bytesSent, bytesReceived uint64, latency time.Duration, err error)
	StopDmsgPing(pk cipher.PubKey) error
	GetDmsgPingServerPK(pk cipher.PubKey) (cipher.PubKey, error)
	GetRemoteDmsgServers(pk cipher.PubKey) ([]cipher.PubKey, error)
	// DialDmsgRPC dials a remote visor's gRPC/RPC port over DMSG and returns the connection
	DialDmsgRPC(pk cipher.PubKey) (net.Conn, error)
	// SubscribeLogs returns matching log entries, and cancel returns the drop count. Both may be
	// nil without a broadcaster.
	SubscribeLogs(f logging.Filter, capacity int) (<-chan *logging.Entry, func() uint64)
	// SubscribeGroupMessages returns inbound group messages, and cancel returns the drop count.
	// It returns nil and a no-op if grouping is not set up.
	SubscribeGroupMessages(capacity int) (<-chan GroupMessageData, func() uint64)
	// SnapshotGroupMessagesAfterNs returns inbox messages with TS > sinceNs for replay. The ring
	// is bounded, so a long disconnect recovers only the tail.
	SnapshotGroupMessagesAfterNs(sinceNs int64) []GroupMessageData
	// SnapshotGroupHistoryAfterNs returns persisted messages with TS > sinceNs, for gaps larger
	// than the inbox ring. It is empty without GroupHistoryDB.
	SnapshotGroupHistoryAfterNs(groupID string, sinceNs int64) []GroupMessageData
	// IncGroupStreamSend counts one data message sent by StreamGroupMessages, not the sentinel.
	// Both PingServers share the counter.
	IncGroupStreamSend()
	// LocalPK returns the visor's own public key. Used by route-calc
	// gRPC handlers that default the src PK to the local visor.
	LocalPK() cipher.PubKey
	// FetchAllTransportEntries returns every TPD entry, for the route-calc graph.
	FetchAllTransportEntries(ctx context.Context) ([]*transport.Entry, error)
	// GetTransportLatencyByRemotePK returns smoothed RTT in ms of the local transport to
	// remotePK, or 0 if there is none or no sample.
	GetTransportLatencyByRemotePK(remotePK cipher.PubKey) float64
	// RouteGroupMuxInfo returns per-leg counters of appName's route groups, or an empty slice
	// when there is none.
	RouteGroupMuxInfo(appName string) ([]RouteGroupMuxInfoData, error)
}

// RouteGroupMuxInfoData mirrors visor.MuxRouteGroupInfo so rpcgrpc need not import visor.
type RouteGroupMuxInfoData struct {
	MuxEnabled  bool
	SACKEnabled bool
	Legs        []RouteGroupMuxLegData
}

// RouteGroupMuxLegData mirrors visor.MuxLegInfo — one leg (route) within
// a mux'd route group.
type RouteGroupMuxLegData struct {
	Index       int
	TransportID string
	TpType      string
	RemotePK    string
	LatencyMS   float64
	SentBytes   uint64
	SentPackets uint64
	RecvBytes   uint64
	RecvPackets uint64
	Retransmits uint64
	Alive       bool
	Standby     bool
}

// GroupMessageData mirrors visor.GroupMessage so rpcgrpc need not import visor.
type GroupMessageData struct {
	TimestampNs int64
	GroupID     string
	SenderPK    string
	Body        string
}

// PingConf mirrors visor.PingConfig to avoid import cycles
type PingConf struct {
	PK          cipher.PubKey
	Tries       int
	PcktSize    int
	LocalRoute  bool
	TransportID string         // Optional: use specific transport (skips route calculation)
	ForwardHops []RouteHopInfo // Optional: explicit forward route (skips route calculation)
	ReverseHops []RouteHopInfo // Optional: explicit reverse route (skips route calculation)
	// RouteIndex selects among parallel routes to a peer, 0 being primary.
	RouteIndex int
	// MinHops is the per-call route-finder minimum. 0 inherits routing.min_hops.
	MinHops int
	// SetupTimeoutNs caps dial setup in ns. 0 means DialPing's 30s default.
	SetupTimeoutNs int64
	// Timeout bounds one PingOnce round-trip. 0 means the visor's 10s default.
	Timeout time.Duration
}

// PingServer implements the gRPC PingService
type PingServer struct {
	UnimplementedPingServiceServer
	visor VisorAPI
	log   *logging.Logger
}

// NewPingServer creates a new gRPC ping server
func NewPingServer(visor VisorAPI, log *logging.Logger) *PingServer {
	return &PingServer{
		visor: visor,
		log:   log,
	}
}

// StreamPing performs multiple pings and streams results back
func (s *PingServer) StreamPing(req *PingRequest, stream PingService_StreamPingServer) error {
	var pk cipher.PubKey
	if err := pk.Set(req.PublicKey); err != nil {
		return fmt.Errorf("invalid public key: %w", err)
	}

	// Convert proto RouteHop to RouteHopInfo
	var forwardHops, reverseHops []RouteHopInfo
	for _, h := range req.ForwardHops {
		forwardHops = append(forwardHops, RouteHopInfo{
			TpID:   h.TpId,
			From:   h.From,
			To:     h.To,
			TpType: h.TpType,
		})
	}
	for _, h := range req.ReverseHops {
		reverseHops = append(reverseHops, RouteHopInfo{
			TpID:   h.TpId,
			From:   h.From,
			To:     h.To,
			TpType: h.TpType,
		})
	}

	conf := PingConf{
		PK:          pk,
		Tries:       int(req.Tries),
		PcktSize:    int(req.PacketSizeKb),
		LocalRoute:  req.LocalRoute,
		TransportID: req.TransportId,
		ForwardHops: forwardHops,
		ReverseHops: reverseHops,
	}

	// Dial first (with optional setup timeout)
	s.log.Debugf("gRPC StreamPing: dialing %s", pk)
	setupStart := time.Now()
	setupTimeout := time.Duration(req.SetupTimeoutNs)

	var dialErr error
	if setupTimeout > 0 {
		// Use timeout for route setup
		dialDone := make(chan error, 1)
		go func() {
			dialDone <- s.visor.DialPing(conf)
		}()

		select {
		case dialErr = <-dialDone:
			// Dial completed (success or failure)
		case <-time.After(setupTimeout):
			s.log.Warnf("gRPC StreamPing: route setup timeout after %v for %s", setupTimeout, pk)
			return fmt.Errorf("route setup timeout after %v", setupTimeout)
		case <-stream.Context().Done():
			return stream.Context().Err()
		}
	} else {
		dialErr = s.visor.DialPing(conf)
	}

	if dialErr != nil {
		return fmt.Errorf("dial ping failed: %w", dialErr)
	}
	setupTime := time.Since(setupStart)

	// Get route hops for the setup response (legacy)
	var routeHops []string
	if hops := s.visor.GetPingRoute(pk); hops != nil {
		routeHops = make([]string, len(hops))
		for i, hop := range hops {
			routeHops[i] = hop.String()
		}
	}

	// Get detailed route hop info
	var routeHopDetails []*RouteHop
	if details := s.visor.GetPingRouteDetails(pk); details != nil {
		routeHopDetails = make([]*RouteHop, len(details))
		for i, d := range details {
			routeHopDetails[i] = &RouteHop{
				TpId:   d.TpID,
				From:   d.From,
				To:     d.To,
				TpType: d.TpType,
			}
		}
	}

	// Get route calculation time (for local route mode)
	routeCalcTime := s.visor.GetLastRouteCalcTime()

	// Send setup time as first result
	if err := stream.Send(&PingResult{
		Sequence:        0,
		LatencyNs:       setupTime.Nanoseconds(),
		IsSetup:         true,
		RouteHops:       routeHops,
		RouteHopDetails: routeHopDetails,
		RouteCalcTimeNs: routeCalcTime.Nanoseconds(),
	}); err != nil {
		_ = s.visor.StopPing(pk) //nolint:errcheck
		return err
	}

	// Perform pings and stream each result
	pingTimeout := time.Duration(req.PingTimeoutNs)

	for i := 1; i <= conf.Tries; i++ {
		// Check for context cancellation before each ping
		select {
		case <-stream.Context().Done():
			_ = s.visor.StopPing(pk) //nolint:errcheck
			return stream.Context().Err()
		default:
		}

		// Execute ping with optional per-ping timeout
		var latency time.Duration
		var pingErr error

		if pingTimeout > 0 {
			// Run ping with timeout
			type pingResult struct {
				latency time.Duration
				err     error
			}
			resultCh := make(chan pingResult, 1)
			go func() {
				lat, err := s.visor.PingOnce(conf)
				resultCh <- pingResult{lat, err}
			}()

			select {
			case res := <-resultCh:
				latency = res.latency
				pingErr = res.err
			case <-time.After(pingTimeout):
				_ = s.visor.StopPing(pk) //nolint:errcheck
				return fmt.Errorf("ping %d timed out after %v", i, pingTimeout)
			case <-stream.Context().Done():
				_ = s.visor.StopPing(pk) //nolint:errcheck
				return stream.Context().Err()
			}
		} else {
			latency, pingErr = s.visor.PingOnce(conf)
		}

		result := &PingResult{
			Sequence:  int32(i), //nolint:gosec
			LatencyNs: latency.Nanoseconds(),
		}
		if pingErr != nil {
			result.Error = pingErr.Error()
		}

		if err := stream.Send(result); err != nil {
			_ = s.visor.StopPing(pk) //nolint:errcheck
			return err
		}
	}

	// Cleanup
	return s.visor.StopPing(pk)
}

// StreamDmsgPing performs multiple pings over dmsg and streams results
func (s *PingServer) StreamDmsgPing(req *PingRequest, stream PingService_StreamDmsgPingServer) error {
	var pk cipher.PubKey
	if err := pk.Set(req.PublicKey); err != nil {
		return fmt.Errorf("invalid public key: %w", err)
	}

	conf := PingConf{
		PK:       pk,
		Tries:    int(req.Tries),
		PcktSize: int(req.PacketSizeKb),
	}

	// Dial first - optionally via specific server
	s.log.Debugf("gRPC StreamDmsgPing: dialing %s", pk)
	setupStart := time.Now()

	if req.DmsgServerPk != "" {
		// Dial via specific server
		var serverPK cipher.PubKey
		if err := serverPK.Set(req.DmsgServerPk); err != nil {
			return fmt.Errorf("invalid dmsg server public key: %w", err)
		}
		if err := s.visor.DialDmsgPingViaServer(pk, serverPK); err != nil {
			return fmt.Errorf("dial dmsg ping via server %s failed: %w", serverPK, err)
		}
	} else {
		if err := s.visor.DialDmsgPing(pk); err != nil {
			return fmt.Errorf("dial dmsg ping failed: %w", err)
		}
	}
	setupTime := time.Since(setupStart)

	// Get the server PK used for this connection
	serverPK, _ := s.visor.GetDmsgPingServerPK(pk) //nolint:errcheck
	serverPKStr := ""
	if !serverPK.Null() {
		serverPKStr = serverPK.String()
	}

	// Send setup time as first result with server PK
	if err := stream.Send(&PingResult{
		Sequence:     0,
		LatencyNs:    setupTime.Nanoseconds(),
		IsSetup:      true,
		DmsgServerPk: serverPKStr,
	}); err != nil {
		_ = s.visor.StopDmsgPing(pk) //nolint:errcheck
		return err
	}

	// Perform pings and stream each result
	pingTimeout := time.Duration(req.PingTimeoutNs)

	for i := 1; i <= conf.Tries; i++ {
		// Check for context cancellation before each ping
		select {
		case <-stream.Context().Done():
			_ = s.visor.StopDmsgPing(pk) //nolint:errcheck
			return stream.Context().Err()
		default:
		}

		// Execute ping with optional per-ping timeout
		var latency time.Duration
		var pingErr error

		if pingTimeout > 0 {
			// Run ping with timeout
			type pingResult struct {
				latency time.Duration
				err     error
			}
			resultCh := make(chan pingResult, 1)
			go func() {
				lat, err := s.visor.DmsgPingOnce(conf)
				resultCh <- pingResult{lat, err}
			}()

			select {
			case res := <-resultCh:
				latency = res.latency
				pingErr = res.err
			case <-time.After(pingTimeout):
				_ = s.visor.StopDmsgPing(pk) //nolint:errcheck
				return fmt.Errorf("dmsg ping %d timed out after %v", i, pingTimeout)
			case <-stream.Context().Done():
				_ = s.visor.StopDmsgPing(pk) //nolint:errcheck
				return stream.Context().Err()
			}
		} else {
			latency, pingErr = s.visor.DmsgPingOnce(conf)
		}

		result := &PingResult{
			Sequence:  int32(i), //nolint:gosec
			LatencyNs: latency.Nanoseconds(),
		}
		if pingErr != nil {
			result.Error = pingErr.Error()
		}

		if err := stream.Send(result); err != nil {
			_ = s.visor.StopDmsgPing(pk) //nolint:errcheck
			return err
		}
	}

	// Cleanup
	return s.visor.StopDmsgPing(pk)
}

// StreamBandwidthTest performs a bandwidth test over skywire route and streams progress
func (s *PingServer) StreamBandwidthTest(req *BandwidthRequest, stream PingService_StreamBandwidthTestServer) error {
	var pk cipher.PubKey
	if err := pk.Set(req.PublicKey); err != nil {
		return fmt.Errorf("invalid public key: %w", err)
	}

	packetSize := int(req.PacketSizeKb)
	if packetSize <= 0 {
		packetSize = 32 // Default 32KB
	}

	conf := PingConf{
		PK:         pk,
		Tries:      1,
		PcktSize:   packetSize,
		LocalRoute: req.LocalRoute,
	}

	// Dial first
	s.log.Debugf("gRPC StreamBandwidthTest: dialing %s", pk)
	if err := s.visor.DialPing(conf); err != nil {
		return fmt.Errorf("dial ping failed: %w", err)
	}

	duration := time.Duration(req.DurationNs)
	if duration <= 0 {
		duration = 10 * time.Second // Default 10 seconds
	}

	var totalSent, totalReceived uint64
	start := time.Now()
	deadline := start.Add(duration)
	lastUpdate := start

	for time.Now().Before(deadline) {
		select {
		case <-stream.Context().Done():
			_ = s.visor.StopPing(pk) //nolint:errcheck
			return stream.Context().Err()
		default:
		}

		bytesSent, bytesReceived, _, err := s.visor.PingOnceWithEcho(conf, true)
		if err != nil {
			_ = s.visor.StopPing(pk) //nolint:errcheck
			return fmt.Errorf("bandwidth test failed: %w", err)
		}

		totalSent += bytesSent
		totalReceived += bytesReceived

		// Send progress update every 500ms
		if time.Since(lastUpdate) >= 500*time.Millisecond {
			elapsed := time.Since(start)
			elapsedSec := elapsed.Seconds()

			if err := stream.Send(&BandwidthProgress{
				BytesSent:     totalSent,
				BytesReceived: totalReceived,
				ElapsedNs:     elapsed.Nanoseconds(),
				UploadSpeed:   float64(totalSent) / 1024 / elapsedSec,
				DownloadSpeed: float64(totalReceived) / 1024 / elapsedSec,
				IsFinal:       false,
			}); err != nil {
				_ = s.visor.StopPing(pk) //nolint:errcheck
				return err
			}
			lastUpdate = time.Now()
		}
	}

	// Send final result
	elapsed := time.Since(start)
	elapsedSec := elapsed.Seconds()

	if err := stream.Send(&BandwidthProgress{
		BytesSent:     totalSent,
		BytesReceived: totalReceived,
		ElapsedNs:     elapsed.Nanoseconds(),
		UploadSpeed:   float64(totalSent) / 1024 / elapsedSec,
		DownloadSpeed: float64(totalReceived) / 1024 / elapsedSec,
		IsFinal:       true,
	}); err != nil {
		_ = s.visor.StopPing(pk) //nolint:errcheck
		return err
	}

	return s.visor.StopPing(pk)
}

// StreamDmsgBandwidthTest performs a bandwidth test over dmsg and streams progress
func (s *PingServer) StreamDmsgBandwidthTest(req *BandwidthRequest, stream PingService_StreamDmsgBandwidthTestServer) error {
	var pk cipher.PubKey
	if err := pk.Set(req.PublicKey); err != nil {
		return fmt.Errorf("invalid public key: %w", err)
	}

	packetSize := int(req.PacketSizeKb)
	if packetSize <= 0 {
		packetSize = 32 // Default 32KB
	}

	conf := PingConf{
		PK:       pk,
		Tries:    1,
		PcktSize: packetSize,
	}

	// Dial first
	s.log.Debugf("gRPC StreamDmsgBandwidthTest: dialing %s", pk)
	if err := s.visor.DialDmsgPing(pk); err != nil {
		return fmt.Errorf("dial dmsg ping failed: %w", err)
	}

	duration := time.Duration(req.DurationNs)
	if duration <= 0 {
		duration = 10 * time.Second // Default 10 seconds
	}

	var totalSent, totalReceived uint64
	start := time.Now()
	deadline := start.Add(duration)
	lastUpdate := start

	for time.Now().Before(deadline) {
		select {
		case <-stream.Context().Done():
			_ = s.visor.StopDmsgPing(pk) //nolint:errcheck
			return stream.Context().Err()
		default:
		}

		bytesSent, bytesReceived, _, err := s.visor.DmsgPingOnceWithEcho(conf, true)
		if err != nil {
			_ = s.visor.StopDmsgPing(pk) //nolint:errcheck
			return fmt.Errorf("dmsg bandwidth test failed: %w", err)
		}

		totalSent += bytesSent
		totalReceived += bytesReceived

		// Send progress update every 500ms
		if time.Since(lastUpdate) >= 500*time.Millisecond {
			elapsed := time.Since(start)
			elapsedSec := elapsed.Seconds()

			if err := stream.Send(&BandwidthProgress{
				BytesSent:     totalSent,
				BytesReceived: totalReceived,
				ElapsedNs:     elapsed.Nanoseconds(),
				UploadSpeed:   float64(totalSent) / 1024 / elapsedSec,
				DownloadSpeed: float64(totalReceived) / 1024 / elapsedSec,
				IsFinal:       false,
			}); err != nil {
				_ = s.visor.StopDmsgPing(pk) //nolint:errcheck
				return err
			}
			lastUpdate = time.Now()
		}
	}

	// Send final result
	elapsed := time.Since(start)
	elapsedSec := elapsed.Seconds()

	if err := stream.Send(&BandwidthProgress{
		BytesSent:     totalSent,
		BytesReceived: totalReceived,
		ElapsedNs:     elapsed.Nanoseconds(),
		UploadSpeed:   float64(totalSent) / 1024 / elapsedSec,
		DownloadSpeed: float64(totalReceived) / 1024 / elapsedSec,
		IsFinal:       true,
	}); err != nil {
		_ = s.visor.StopDmsgPing(pk) //nolint:errcheck
		return err
	}

	return s.visor.StopDmsgPing(pk)
}

// GetRemoteDmsgServers returns the DMSG servers a remote visor is connected to
func (s *PingServer) GetRemoteDmsgServers(_ context.Context, req *DmsgServersRequest) (*DmsgServersResponse, error) {
	var pk cipher.PubKey
	if err := pk.Set(req.PublicKey); err != nil {
		return nil, fmt.Errorf("invalid public key: %w", err)
	}

	servers, err := s.visor.GetRemoteDmsgServers(pk)
	if err != nil {
		return nil, fmt.Errorf("failed to get remote dmsg servers: %w", err)
	}

	serverPKs := make([]string, len(servers))
	for i, srv := range servers {
		serverPKs[i] = srv.String()
	}

	return &DmsgServersResponse{
		ServerPks: serverPKs,
	}, nil
}

// statsCollector is used for system stats collection
var statsCollector = NewSystemStatsCollector()

// StreamSystemStats streams system stats for gotop-style monitoring
func (s *PingServer) StreamSystemStats(req *SystemStatsRequest, stream PingService_StreamSystemStatsServer) error {
	// Default update interval is 1 second
	updateInterval := time.Duration(req.UpdateIntervalNs)
	if updateInterval <= 0 {
		updateInterval = time.Second
	}

	// Default process limit
	processLimit := int(req.ProcessLimit)
	if processLimit <= 0 {
		processLimit = 10
	}

	s.log.Debugf("gRPC StreamSystemStats: starting with interval=%v, processes=%v, limit=%d",
		updateInterval, req.IncludeProcesses, processLimit)

	ticker := time.NewTicker(updateInterval)
	defer ticker.Stop()

	// Send initial stats immediately
	stats, err := statsCollector.Collect(stream.Context(), req.IncludeProcesses, processLimit)
	if err != nil {
		stats = &SystemStats{Error: err.Error()}
	}
	if err := stream.Send(stats); err != nil {
		return err
	}

	// Stream updates
	for {
		select {
		case <-stream.Context().Done():
			s.log.Debug("gRPC StreamSystemStats: client disconnected")
			return stream.Context().Err()
		case <-ticker.C:
			stats, err := statsCollector.Collect(stream.Context(), req.IncludeProcesses, processLimit)
			if err != nil {
				stats = &SystemStats{Error: err.Error()}
			}
			if err := stream.Send(stats); err != nil {
				return err
			}
		}
	}
}

// GetSystemStats returns a single snapshot of system stats
func (s *PingServer) GetSystemStats(ctx context.Context, req *SystemStatsRequest) (*SystemStats, error) {
	processLimit := int(req.ProcessLimit)
	if processLimit <= 0 {
		processLimit = 10
	}

	s.log.Debugf("gRPC GetSystemStats: processes=%v, limit=%d", req.IncludeProcesses, processLimit)

	stats, err := statsCollector.Collect(ctx, req.IncludeProcesses, processLimit)
	if err != nil {
		return &SystemStats{Error: err.Error()}, nil
	}

	return stats, nil
}

// StreamAppLogs streams logs matching AppName ("*" for all) or a Modules prefix.
// IncludeRouter is ignored, and bursts past the buffer are dropped and counted.
func (s *PingServer) StreamAppLogs(req *AppLogStreamRequest, stream PingService_StreamAppLogsServer) error {
	if req.AppName == "" && len(req.Modules) == 0 {
		return fmt.Errorf("app_name or modules required")
	}

	level, err := logging.LevelFromString(req.MinLevel)
	if err != nil {
		// Default to debug — verbose mode is the use case.
		level = logging.DebugLevel
	}

	filter := logging.Filter{
		AppName:  req.AppName,
		Modules:  req.Modules,
		MinLevel: level,
	}
	// Wildcard: AppName "*" disables app-scoping for diagnostic
	// purposes — useful for verifying the stream pipe itself.
	if req.AppName == "*" {
		filter.AppName = ""
	}

	const subBuffer = 512
	ch, cancel := s.visor.SubscribeLogs(filter, subBuffer)
	if ch == nil {
		return fmt.Errorf("log broadcaster not available on this visor")
	}
	defer cancel()

	s.log.Debugf("gRPC StreamAppLogs: subscribed app=%s include_router=%v min_level=%s",
		req.AppName, req.IncludeRouter, level)

	// Sentinel sent before dispatch, so the client can safely start RPCs it wants logs from.
	if err := stream.Send(&AppLogEntry{
		TimestampNs: time.Now().UnixNano(),
		Subscribed:  true,
	}); err != nil {
		return err
	}

	for {
		select {
		case <-stream.Context().Done():
			return stream.Context().Err()
		case e, ok := <-ch:
			if !ok {
				return nil
			}
			if err := stream.Send(toAppLogEntry(e)); err != nil {
				return err
			}
		}
	}
}

// toAppLogEntry converts a log entry to wire form, with _module as Module and other fields
// as strings.
func toAppLogEntry(e *logging.Entry) *AppLogEntry {
	module := ""
	fields := make(map[string]string, len(e.Data))
	for k, v := range e.Data {
		if k == "_module" {
			if m, ok := v.(string); ok {
				module = m
				continue
			}
		}
		fields[k] = fmt.Sprintf("%v", v)
	}
	return &AppLogEntry{
		TimestampNs: e.Time.UnixNano(),
		Level:       e.Level.String(),
		Module:      module,
		Message:     e.Message,
		Fields:      fields,
	}
}

// StreamCalcRoutes streams each path of a server-side BFS as found. Source defaults to this
// visor, max hops to 5, and count 0 is until exhausted.
func (s *PingServer) StreamCalcRoutes(req *CalcRoutesRequest, stream PingService_StreamCalcRoutesServer) error {
	var dstPK cipher.PubKey
	if err := dstPK.Set(req.DstPk); err != nil {
		return fmt.Errorf("invalid dst_pk: %w", err)
	}
	srcPK := s.visor.LocalPK()
	if req.SrcPk != "" {
		if err := srcPK.Set(req.SrcPk); err != nil {
			return fmt.Errorf("invalid src_pk: %w", err)
		}
	}

	maxHops := int(req.MaxHops)
	if maxHops <= 0 {
		maxHops = 5
	}
	minHops := max(int(req.MinHops), 0)

	// Only TPD is wired here. The DHT source is only in the CLI's local fallback.
	entries, err := s.visor.FetchAllTransportEntries(stream.Context())
	if err != nil {
		return fmt.Errorf("fetch transports: %w", err)
	}
	if len(entries) == 0 {
		return fmt.Errorf("no transport entries available")
	}

	memStore := newCalcMemStore(entries)
	graph, err := routeFinder.NewGraphWithDepth(stream.Context(), memStore, srcPK, maxHops)
	if err != nil {
		return fmt.Errorf("build graph: %w", err)
	}

	queueCap := int(req.QueueCap)
	if queueCap == 0 {
		queueCap = routeFinder.DefaultMaxBFSQueue
	}
	sent := int32(0)
	streamErr := graph.StreamRoutesWithCap(stream.Context(), srcPK, dstPK, minHops, maxHops, queueCap, func(r routing.Route) bool {
		out := &CalcRoute{Hops: make([]*CalcHop, 0, len(r.Hops))}
		for _, h := range r.Hops {
			out.Hops = append(out.Hops, &CalcHop{
				TpId: h.TpID.String(),
				From: h.From.String(),
				To:   h.To.String(),
			})
		}
		if err := stream.Send(out); err != nil {
			s.log.WithError(err).Debug("StreamCalcRoutes: send failed; aborting search")
			return false
		}
		sent++
		if req.Count > 0 && sent >= req.Count {
			return false
		}
		return true
	})
	// ErrRouteNotFound after routes were sent is not a failure.
	if streamErr != nil && (sent == 0 || streamErr != routeFinder.ErrRouteNotFound) {
		return streamErr
	}
	return nil
}

// calcMemStore is an in-memory store.Store for the route finder. Only GetTransportsByEdge
// works and the rest are stubs.
type calcMemStore struct {
	byEdge map[cipher.PubKey][]*transport.Entry
}

func newCalcMemStore(entries []*transport.Entry) *calcMemStore {
	byEdge := make(map[cipher.PubKey][]*transport.Entry)
	for _, e := range entries {
		if e == nil {
			continue
		}
		byEdge[e.Edges[0]] = append(byEdge[e.Edges[0]], e)
		if e.Edges[0] != e.Edges[1] {
			byEdge[e.Edges[1]] = append(byEdge[e.Edges[1]], e)
		}
	}
	return &calcMemStore{byEdge: byEdge}
}

func (s *calcMemStore) GetTransportsByEdgeNoLatency(ctx context.Context, pk cipher.PubKey) ([]*transport.Entry, error) {
	return s.GetTransportsByEdge(ctx, pk)
}

func (s *calcMemStore) GetTransportsByEdge(_ context.Context, pk cipher.PubKey) ([]*transport.Entry, error) {
	if tps, ok := s.byEdge[pk]; ok {
		return tps, nil
	}
	return nil, tpdstore.ErrTransportNotFound
}

// Unused store.Store stubs.
func (s *calcMemStore) RegisterTransport(context.Context, cipher.PubKey, *transport.SignedEntry) error {
	return nil
}
func (s *calcMemStore) RegisterTransportsBatch(context.Context, cipher.PubKey, []*transport.SignedEntry) error {
	return nil
}
func (s *calcMemStore) DeregisterTransport(context.Context, uuid.UUID) error { return nil }
func (s *calcMemStore) GetTransportByID(context.Context, uuid.UUID) (*transport.Entry, error) {
	return nil, tpdstore.ErrTransportNotFound
}
func (s *calcMemStore) GetNumberOfTransports(context.Context) (map[tptypes.Type]int, error) {
	return nil, nil
}
func (s *calcMemStore) GetTransportSummary(context.Context, bool) (*tpdstore.TransportSummary, error) {
	return &tpdstore.TransportSummary{ByType: map[string]int{}}, nil
}
func (s *calcMemStore) GetAllTransports(context.Context, bool) ([]*transport.Entry, error) {
	return nil, nil
}
func (s *calcMemStore) UpdateBandwidth(context.Context, string, cipher.PubKey, uint64, uint64, string) error {
	return nil
}
func (s *calcMemStore) UpdateLatency(context.Context, string, float64, float64, float64, string) error {
	return nil
}

func (s *calcMemStore) UpdateThroughput(context.Context, string, cipher.PubKey, float64) error {
	return nil
}
func (s *calcMemStore) GetTransportBandwidth(context.Context, uuid.UUID, string, int) ([]tpdstore.BandwidthAggregation, error) {
	return nil, nil
}
func (s *calcMemStore) GetVisorBandwidth(context.Context, cipher.PubKey, string, int) ([]tpdstore.BandwidthAggregation, error) {
	return nil, nil
}
func (s *calcMemStore) GetAllVisorSummaries(context.Context, bool, bool) ([]tpdstore.VisorSummary, error) {
	return nil, nil
}
func (s *calcMemStore) RecordHeartbeat(context.Context, cipher.PubKey, string) error { return nil }
func (s *calcMemStore) GetDailyTimeline(context.Context, string, time.Time) map[string]string {
	return nil
}
func (s *calcMemStore) RecordTransportHeartbeat(context.Context, uuid.UUID, string, time.Time) error {
	return nil
}
func (s *calcMemStore) IngestTransportTimeline(context.Context, uuid.UUID, string, []byte) error {
	return nil
}
func (s *calcMemStore) GetTransportUptimeSummaries(context.Context, []uuid.UUID, bool, bool) ([]tpdstore.TransportUptimeSummary, error) {
	return nil, nil
}
func (s *calcMemStore) GetTransportUptimeByVisor(context.Context, cipher.PubKey, bool, bool) ([]tpdstore.TransportUptimeSummary, error) {
	return nil, nil
}
func (s *calcMemStore) GetTransportDailyTimeline(context.Context, string, time.Time) map[string]string {
	return nil
}
func (s *calcMemStore) BackupAndCleanOldBandwidth(context.Context, string) error { return nil }
func (s *calcMemStore) GetNetworkMetrics(context.Context, tpdstore.MetricsQuery) (*tpdstore.NetworkMetricResponse, error) {
	return nil, nil
}
func (s *calcMemStore) GetVisorAggregateMetrics(context.Context, []cipher.PubKey, tpdstore.MetricsQuery) (map[string]*tpdstore.VisorMetricResponse, error) {
	return nil, nil
}
func (s *calcMemStore) GetAllTransportMetrics(context.Context, tpdstore.MetricsQuery) ([]tpdstore.TransportMetric, error) {
	return nil, nil
}
func (s *calcMemStore) GetTransportMetricsByIDs(context.Context, []uuid.UUID, tpdstore.MetricsQuery) ([]tpdstore.TransportMetric, error) {
	return nil, nil
}
func (s *calcMemStore) GetTransportMetricsByVisors(context.Context, []cipher.PubKey, tpdstore.MetricsQuery) ([]tpdstore.TransportMetric, error) {
	return nil, nil
}
func (s *calcMemStore) Close() {}

// StreamRemoteSystemStats proxies system stats from a remote visor via DMSG.
// The local visor dials the remote visor over DMSG and forwards the stats stream.
func (s *PingServer) StreamRemoteSystemStats(req *RemoteSystemStatsRequest, stream PingService_StreamRemoteSystemStatsServer) error {
	var remotePK cipher.PubKey
	if err := remotePK.Set(req.RemotePk); err != nil {
		return fmt.Errorf("invalid remote public key: %w", err)
	}

	s.log.Debugf("gRPC StreamRemoteSystemStats: dialing remote visor %s over DMSG", remotePK)

	// Dial remote visor over DMSG using the local visor's DMSG client
	conn, err := s.visor.DialDmsgRPC(remotePK)
	if err != nil {
		return fmt.Errorf("failed to dial remote visor over DMSG: %w", err)
	}
	defer conn.Close() //nolint:errcheck

	// Create gRPC client over the DMSG connection
	grpcConn, err := grpc.NewClient("passthrough:///dmsg",
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(_ context.Context, _ string) (net.Conn, error) {
			return conn, nil
		}),
	)
	if err != nil {
		return fmt.Errorf("failed to create gRPC client: %w", err)
	}
	defer grpcConn.Close() //nolint:errcheck

	// Create the service client
	remoteClient := NewPingServiceClient(grpcConn)

	// Forward the request to the remote visor
	remoteReq := &SystemStatsRequest{
		UpdateIntervalNs: req.UpdateIntervalNs,
		IncludeProcesses: req.IncludeProcesses,
		ProcessLimit:     req.ProcessLimit,
	}

	remoteStream, err := remoteClient.StreamSystemStats(stream.Context(), remoteReq)
	if err != nil {
		return fmt.Errorf("failed to start remote stats stream: %w", err)
	}

	s.log.Debugf("gRPC StreamRemoteSystemStats: connected to remote visor %s, proxying stream", remotePK)

	// Proxy the stream
	for {
		stats, err := remoteStream.Recv()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return fmt.Errorf("remote stream error: %w", err)
		}

		if err := stream.Send(stats); err != nil {
			return err
		}
	}
}

// mergeGroupBacklog merges history and inbox, each ascending by TimestampNs, into one
// ascending list deduped on (GroupID, TimestampNs, SenderPK).
func mergeGroupBacklog(history, inbox []GroupMessageData) []GroupMessageData {
	if len(history) == 0 {
		return inbox
	}
	if len(inbox) == 0 {
		return history
	}
	out := make([]GroupMessageData, 0, len(history)+len(inbox))
	seen := make(map[backlogKey]struct{}, len(history)+len(inbox))
	emit := func(m GroupMessageData) {
		k := backlogKey{group: m.GroupID, ts: m.TimestampNs, sender: m.SenderPK}
		if _, dup := seen[k]; dup {
			return
		}
		seen[k] = struct{}{}
		out = append(out, m)
	}
	i, j := 0, 0
	for i < len(history) && j < len(inbox) {
		if history[i].TimestampNs <= inbox[j].TimestampNs {
			emit(history[i])
			i++
		} else {
			emit(inbox[j])
			j++
		}
	}
	for ; i < len(history); i++ {
		emit(history[i])
	}
	for ; j < len(inbox); j++ {
		emit(inbox[j])
	}
	return out
}

type backlogKey struct {
	group  string
	ts     int64
	sender string
}

func (s *PingServer) StreamGroupMessages(req *GroupMessagesRequest, stream PingService_StreamGroupMessagesServer) error {
	if req == nil {
		return fmt.Errorf("nil request")
	}

	const subBuffer = 256
	ch, cancel := s.visor.SubscribeGroupMessages(subBuffer)
	if ch == nil {
		return fmt.Errorf("group inbox not available on this visor")
	}
	// Warn on this stream's drop count, or a listener missing messages looks healthy.
	defer func() {
		dropped := cancel()
		if dropped > 0 {
			s.log.Warnf("gRPC StreamGroupMessages: subscriber teardown drop_count=%d group_id=%q (inbox→stream channel was full during fan-out; messages survive in the inbox ring + history sink, reconnect with SinceTimestampNs replays them)",
				dropped, req.GroupId)
		}
	}()

	s.log.Debugf("gRPC StreamGroupMessages: subscribed group_id=%q since_ns=%d", req.GroupId, req.SinceTimestampNs)

	// Sentinel sent before dispatch, so the client knows the subscription is live.
	if err := stream.Send(&GroupMessageEvent{
		TimestampNs: time.Now().UnixNano(),
		Subscribed:  true,
	}); err != nil {
		return err
	}

	// replayed dedups backlog against live. Do not filter live by timestamp, since TS is the
	// sender's clock and a lagging one would lose messages.
	replayed := make(map[backlogKey]struct{})

	// Backlog replay. Skips when client didn't pass a since (fresh
	// listen — current behavior, only live messages).
	if req.SinceTimestampNs > 0 {
		// Merge the bounded inbox ring with on-disk history, which covers longer gaps. History is
		// read only for a single group, to keep the cost bounded.
		var history []GroupMessageData
		if req.GroupId != "" {
			history = s.visor.SnapshotGroupHistoryAfterNs(req.GroupId, req.SinceTimestampNs)
		}
		backlog := s.visor.SnapshotGroupMessagesAfterNs(req.SinceTimestampNs)
		merged := mergeGroupBacklog(history, backlog)
		// Log each source's count so operators can see whether history fired.
		s.log.Debugf("gRPC StreamGroupMessages: replay since_ns=%d group=%q inbox=%d history=%d merged=%d",
			req.SinceTimestampNs, req.GroupId, len(backlog), len(history), len(merged))
		for _, m := range merged {
			if req.GroupId != "" && m.GroupID != req.GroupId {
				continue
			}
			if m.TimestampNs <= req.SinceTimestampNs {
				continue
			}
			if err := stream.Send(&GroupMessageEvent{
				TimestampNs: m.TimestampNs,
				GroupId:     m.GroupID,
				SenderPk:    m.SenderPK,
				Body:        m.Body,
			}); err != nil {
				return err
			}
			s.visor.IncGroupStreamSend()
			replayed[backlogKey{group: m.GroupID, ts: m.TimestampNs, sender: m.SenderPK}] = struct{}{}
		}
	}

	for {
		select {
		case <-stream.Context().Done():
			return stream.Context().Err()
		case m, ok := <-ch:
			if !ok {
				return nil
			}
			// Filter by group here, since the inbox sends every message to every subscriber.
			if req.GroupId != "" && m.GroupID != req.GroupId {
				continue
			}
			// A message that landed while the backlog was read is on
			// the live channel and in the snapshot. Send it once.
			k := backlogKey{group: m.GroupID, ts: m.TimestampNs, sender: m.SenderPK}
			if _, dup := replayed[k]; dup {
				delete(replayed, k)
				continue
			}
			if err := stream.Send(&GroupMessageEvent{
				TimestampNs: m.TimestampNs,
				GroupId:     m.GroupID,
				SenderPk:    m.SenderPK,
				Body:        m.Body,
			}); err != nil {
				return err
			}
			s.visor.IncGroupStreamSend()
		}
	}
}
