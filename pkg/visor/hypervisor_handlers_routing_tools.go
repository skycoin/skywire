// Package visor pkg/visor/hypervisor_handlers_routing_tools.go c3-vis-core
//
// HTTP handlers for the Routing tab's Find and Calculate forms.
package visor

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/google/uuid"

	"github.com/skycoin/skywire/pkg/cipher"
	routeFinder "github.com/skycoin/skywire/pkg/deployment/rf/store"
	tpdstore "github.com/skycoin/skywire/pkg/deployment/tpd/store"
	"github.com/skycoin/skywire/pkg/httputil"
	"github.com/skycoin/skywire/pkg/rfclient"
	"github.com/skycoin/skywire/pkg/routing"
	"github.com/skycoin/skywire/pkg/transport"
	tptypes "github.com/skycoin/skywire/pkg/transport/types"
)

// routeFindReq is the body of POST /visors/{pk}/route-find.
// SrcPK defaults to the visor's own PK.
type routeFindReq struct {
	SrcPK   string `json:"src_pk"`
	DstPK   string `json:"dst_pk"`
	MinHops uint16 `json:"min_hops"`
	MaxHops uint16 `json:"max_hops"`
}

// routeFindResp is the route-finder result, with Edges flattened because PathEdges cannot
// be a JSON map key.
type routeFindResp struct {
	Routes []routeFindEntry `json:"routes"`
}
type routeFindEntry struct {
	SrcPK string         `json:"src_pk"`
	DstPK string         `json:"dst_pk"`
	Hops  []routeFindHop `json:"hops"`
}
type routeFindHop struct {
	TpID string `json:"tp_id"`
	From string `json:"from"`
	To   string `json:"to"`
}

// postRouteFind handles POST /visors/{pk}/route-find.
func (hv *Hypervisor) postRouteFind() http.HandlerFunc {
	return hv.withCtx(hv.visorCtx, func(w http.ResponseWriter, r *http.Request, ctx *httpCtx) {
		var req routeFindReq
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			httputil.WriteJSON(w, r, http.StatusBadRequest,
				map[string]string{"error": "bad json: " + err.Error()})
			return
		}
		if hv.visor == nil || hv.visor.rfClient == nil {
			httputil.WriteJSON(w, r, http.StatusServiceUnavailable,
				map[string]string{"error": "route-finder client not initialized"})
			return
		}
		var dstPK cipher.PubKey
		if err := dstPK.Set(req.DstPK); err != nil {
			httputil.WriteJSON(w, r, http.StatusBadRequest,
				map[string]string{"error": "bad dst_pk: " + err.Error()})
			return
		}
		var srcPK cipher.PubKey
		if req.SrcPK != "" {
			if err := srcPK.Set(req.SrcPK); err != nil {
				httputil.WriteJSON(w, r, http.StatusBadRequest,
					map[string]string{"error": "bad src_pk: " + err.Error()})
				return
			}
		} else {
			srcPK = hv.visor.conf.PK
		}
		if req.MaxHops == 0 {
			req.MaxHops = 5
		}
		if req.MinHops == 0 {
			req.MinHops = 1
		}
		opts := &rfclient.RouteOptions{MinHops: req.MinHops, MaxHops: req.MaxHops}
		edges := []routing.PathEdges{{srcPK, dstPK}}
		findCtx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		defer cancel()
		results, err := hv.visor.rfClient.FindRoutes(findCtx, edges, opts)
		if err != nil {
			httputil.WriteJSON(w, r, http.StatusBadGateway,
				map[string]string{"error": "FindRoutes: " + err.Error()})
			return
		}
		out := routeFindResp{Routes: []routeFindEntry{}}
		for edge, paths := range results {
			for _, hops := range paths {
				entry := routeFindEntry{
					SrcPK: edge[0].Hex(),
					DstPK: edge[1].Hex(),
					Hops:  make([]routeFindHop, 0, len(hops)),
				}
				for _, h := range hops {
					entry.Hops = append(entry.Hops, routeFindHop{
						TpID: h.TpID.String(),
						From: h.From.String(),
						To:   h.To.String(),
					})
				}
				out.Routes = append(out.Routes, entry)
			}
		}
		httputil.WriteJSON(w, r, http.StatusOK, out)
	})
}

// routeCalcReq is the body of POST /visors/{pk}/route-calc.
// Count 0 means the server default, 200.
type routeCalcReq struct {
	SrcPK    string `json:"src_pk"`
	DstPK    string `json:"dst_pk"`
	MinHops  int    `json:"min_hops"`
	MaxHops  int    `json:"max_hops"`
	Count    int    `json:"count"`
	QueueCap int    `json:"queue_cap"`
}

// postRouteCalc enumerates routes over the TPD graph in one response, with the same
// defaults as the gRPC StreamCalcRoutes.
func (hv *Hypervisor) postRouteCalc() http.HandlerFunc {
	return hv.withCtx(hv.visorCtx, func(w http.ResponseWriter, r *http.Request, ctx *httpCtx) {
		var req routeCalcReq
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			httputil.WriteJSON(w, r, http.StatusBadRequest,
				map[string]string{"error": "bad json: " + err.Error()})
			return
		}
		if hv.visor == nil {
			httputil.WriteJSON(w, r, http.StatusServiceUnavailable,
				map[string]string{"error": "visor unavailable"})
			return
		}
		var dstPK cipher.PubKey
		if err := dstPK.Set(req.DstPK); err != nil {
			httputil.WriteJSON(w, r, http.StatusBadRequest,
				map[string]string{"error": "bad dst_pk: " + err.Error()})
			return
		}
		srcPK := hv.visor.conf.PK
		if req.SrcPK != "" {
			if err := srcPK.Set(req.SrcPK); err != nil {
				httputil.WriteJSON(w, r, http.StatusBadRequest,
					map[string]string{"error": "bad src_pk: " + err.Error()})
				return
			}
		}
		if req.MaxHops <= 0 {
			req.MaxHops = 5
		}
		if req.MinHops < 0 {
			req.MinHops = 0
		}
		// 200 default cap matches operator expectation: a useful set
		// of distinct paths without OOMing on dense graphs.
		if req.Count <= 0 {
			req.Count = 200
		}
		if req.QueueCap == 0 {
			req.QueueCap = routeFinder.DefaultMaxBFSQueue
		}
		calcCtx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
		defer cancel()
		entries, err := hv.visor.FetchAllTransportEntries(calcCtx)
		if err != nil {
			httputil.WriteJSON(w, r, http.StatusBadGateway,
				map[string]string{"error": fmt.Sprintf("fetch transports: %v", err)})
			return
		}
		if len(entries) == 0 {
			httputil.WriteJSON(w, r, http.StatusOK, routeFindResp{Routes: []routeFindEntry{}})
			return
		}
		memStore := newCalcMemStore(entries)
		graph, err := routeFinder.NewGraphWithDepth(calcCtx, memStore, srcPK, req.MaxHops)
		if err != nil {
			httputil.WriteJSON(w, r, http.StatusInternalServerError,
				map[string]string{"error": fmt.Sprintf("build graph: %v", err)})
			return
		}
		out := routeFindResp{Routes: []routeFindEntry{}}
		streamErr := graph.StreamRoutesWithCap(calcCtx, srcPK, dstPK, req.MinHops, req.MaxHops, req.QueueCap, func(rt routing.Route) bool {
			entry := routeFindEntry{
				SrcPK: srcPK.Hex(),
				DstPK: dstPK.Hex(),
				Hops:  make([]routeFindHop, 0, len(rt.Hops)),
			}
			for _, h := range rt.Hops {
				entry.Hops = append(entry.Hops, routeFindHop{
					TpID: h.TpID.String(),
					From: h.From.String(),
					To:   h.To.String(),
				})
			}
			out.Routes = append(out.Routes, entry)
			return len(out.Routes) < req.Count
		})
		if streamErr != nil && len(out.Routes) == 0 && streamErr != routeFinder.ErrRouteNotFound {
			httputil.WriteJSON(w, r, http.StatusBadGateway,
				map[string]string{"error": fmt.Sprintf("calc: %v", streamErr)})
			return
		}
		httputil.WriteJSON(w, r, http.StatusOK, out)
	})
}

// hvCalcStore is an in-memory route-finder store that only implements by-edge lookups. It
// avoids importing the rpcgrpc subpackage.
type hvCalcStore struct {
	byEdge map[cipher.PubKey][]*transport.Entry
}

func newCalcMemStore(entries []*transport.Entry) *hvCalcStore {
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
	return &hvCalcStore{byEdge: byEdge}
}

// Used by the BFS walker.
func (s *hvCalcStore) GetTransportsByEdgeNoLatency(ctx context.Context, pk cipher.PubKey) ([]*transport.Entry, error) {
	return s.GetTransportsByEdge(ctx, pk)
}

func (s *hvCalcStore) GetTransportsByEdge(_ context.Context, pk cipher.PubKey) ([]*transport.Entry, error) {
	if tps, ok := s.byEdge[pk]; ok {
		return tps, nil
	}
	return nil, tpdstore.ErrTransportNotFound
}

// RegisterTransport and the other stubs are never called. They only satisfy
// tpdstore.Store.
func (s *hvCalcStore) RegisterTransport(context.Context, cipher.PubKey, *transport.SignedEntry) error {
	return nil
}
func (s *hvCalcStore) RegisterTransportsBatch(context.Context, cipher.PubKey, []*transport.SignedEntry) error {
	return nil
}
func (s *hvCalcStore) DeregisterTransport(context.Context, uuid.UUID) error { return nil }
func (s *hvCalcStore) GetTransportByID(context.Context, uuid.UUID) (*transport.Entry, error) {
	return nil, tpdstore.ErrTransportNotFound
}
func (s *hvCalcStore) GetNumberOfTransports(context.Context) (map[tptypes.Type]int, error) {
	return nil, nil
}
func (s *hvCalcStore) GetTransportSummary(context.Context, bool) (*tpdstore.TransportSummary, error) {
	return &tpdstore.TransportSummary{ByType: map[string]int{}}, nil
}
func (s *hvCalcStore) GetAllTransports(context.Context, bool) ([]*transport.Entry, error) {
	return nil, nil
}
func (s *hvCalcStore) UpdateBandwidth(context.Context, string, cipher.PubKey, uint64, uint64, string) error {
	return nil
}
func (s *hvCalcStore) UpdateLatency(context.Context, string, float64, float64, float64, string) error {
	return nil
}

func (s *hvCalcStore) UpdateThroughput(context.Context, string, cipher.PubKey, float64) error {
	return nil
}
func (s *hvCalcStore) GetTransportBandwidth(context.Context, uuid.UUID, string, int) ([]tpdstore.BandwidthAggregation, error) {
	return nil, nil
}
func (s *hvCalcStore) GetVisorBandwidth(context.Context, cipher.PubKey, string, int) ([]tpdstore.BandwidthAggregation, error) {
	return nil, nil
}
func (s *hvCalcStore) GetAllVisorSummaries(context.Context, bool, bool) ([]tpdstore.VisorSummary, error) {
	return nil, nil
}
func (s *hvCalcStore) RecordHeartbeat(context.Context, cipher.PubKey, string) error { return nil }
func (s *hvCalcStore) GetDailyTimeline(context.Context, string, time.Time) map[string]string {
	return nil
}
func (s *hvCalcStore) RecordTransportHeartbeat(context.Context, uuid.UUID, string, time.Time) error {
	return nil
}
func (s *hvCalcStore) IngestTransportTimeline(context.Context, uuid.UUID, string, []byte) error {
	return nil
}
func (s *hvCalcStore) GetTransportUptimeSummaries(context.Context, []uuid.UUID, bool, bool) ([]tpdstore.TransportUptimeSummary, error) {
	return nil, nil
}
func (s *hvCalcStore) GetTransportUptimeByVisor(context.Context, cipher.PubKey, bool, bool) ([]tpdstore.TransportUptimeSummary, error) {
	return nil, nil
}
func (s *hvCalcStore) GetTransportDailyTimeline(context.Context, string, time.Time) map[string]string {
	return nil
}
func (s *hvCalcStore) BackupAndCleanOldBandwidth(context.Context, string) error { return nil }
func (s *hvCalcStore) GetNetworkMetrics(context.Context, tpdstore.MetricsQuery) (*tpdstore.NetworkMetricResponse, error) {
	return nil, nil
}
func (s *hvCalcStore) GetVisorAggregateMetrics(context.Context, []cipher.PubKey, tpdstore.MetricsQuery) (map[string]*tpdstore.VisorMetricResponse, error) {
	return nil, nil
}
func (s *hvCalcStore) GetAllTransportMetrics(context.Context, tpdstore.MetricsQuery) ([]tpdstore.TransportMetric, error) {
	return nil, nil
}
func (s *hvCalcStore) GetTransportMetricsByIDs(context.Context, []uuid.UUID, tpdstore.MetricsQuery) ([]tpdstore.TransportMetric, error) {
	return nil, nil
}
func (s *hvCalcStore) GetTransportMetricsByVisors(context.Context, []cipher.PubKey, tpdstore.MetricsQuery) ([]tpdstore.TransportMetric, error) {
	return nil, nil
}
func (s *hvCalcStore) Close() {}
