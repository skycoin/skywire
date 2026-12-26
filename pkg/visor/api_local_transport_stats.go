// Package visor pkg/visor/api_local_transport_stats.go c3-vis-core
//
// Local transport bandwidth API from pkg/visor/stats, so the hvui need not go through TPD.
package visor

import (
	"errors"
	"sort"
	"time"

	"github.com/skycoin/skywire/pkg/visor/stats"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

// LocalTransportStats returns per-transport records, busiest first, or empty with no error
// if stats are not initialized.
func (v *Visor) LocalTransportStats() (*visorapi.LocalTransportStatsResponse, error) {
	if v.statsTracker == nil {
		return &visorapi.LocalTransportStatsResponse{
			Transports: []*stats.TransportRecord{},
			FetchedAt:  time.Now().UTC(),
		}, nil
	}
	store := v.statsTracker.Store()
	if store == nil {
		return nil, errors.New("stats store not available")
	}
	recs, err := store.AllTransportRecords()
	if err != nil {
		return nil, err
	}
	sort.Slice(recs, func(i, j int) bool {
		ti := totalBytes(recs[i])
		tj := totalBytes(recs[j])
		if ti != tj {
			return ti > tj
		}
		// Stable tie-break by ID so repeated calls return the
		// same order even when the data hasn't changed.
		return recs[i].ID.String() < recs[j].ID.String()
	})
	return &visorapi.LocalTransportStatsResponse{
		Transports: recs,
		FetchedAt:  time.Now().UTC(),
	}, nil
}

// totalBytes adds Current and all Daily rollups, so idle transports with history rank above
// cold ones.
func totalBytes(r *stats.TransportRecord) uint64 {
	if r == nil {
		return 0
	}
	var total uint64
	if r.Current != nil {
		total += r.Current.SentBytes + r.Current.RecvBytes
	}
	for _, d := range r.Daily {
		total += d.SentBytes + d.RecvBytes
	}
	return total
}
