// Package visor pkg/visor/hypervisor_handlers_tpd_reduce.go c3-vis-core
// Folds TPD's /metrics, over 60 MB, into capped rows with the full total. Proxied
// verbatim it was truncated, hit WriteTimeout and froze the browser.
package visor

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"io"
	"sort"
	"time"
)

// tpdEdgeBandwidth and the types after it mirror the tpd store's metrics, keeping only the
// fields the tab reads so new TPD fields do not break decoding.
type tpdEdgeBandwidth struct {
	Sent uint64 `json:"sent"`
	Recv uint64 `json:"recv"`
}

type tpdDailyBandwidth struct {
	Date string            `json:"date"`
	A    *tpdEdgeBandwidth `json:"a"`
	B    *tpdEdgeBandwidth `json:"b"`
}

type tpdTransportLatency struct {
	Min int64 `json:"min"`
	Max int64 `json:"max"`
	Avg int64 `json:"avg"`
}

type tpdTransportMetric struct {
	ID      string               `json:"id"`
	Type    string               `json:"type"`
	Live    bool                 `json:"live"`
	Edges   []string             `json:"edges"`
	Latency *tpdTransportLatency `json:"latency"`
	Daily   []tpdDailyBandwidth  `json:"daily"`
}

// compactTransportRow is one transport with its daily array already folded.
type compactTransportRow struct {
	ID      string               `json:"id"`
	Type    string               `json:"type"`
	Live    bool                 `json:"live"`
	Edges   []string             `json:"edges"`
	Latency *tpdTransportLatency `json:"latency,omitempty"`
	Sent    uint64               `json:"sent"`
	Recv    uint64               `json:"recv"`
}

// compactTransportMetrics is the Transports tab response. Partial means the upstream body
// was truncated, so Total is only a floor.
type compactTransportMetrics struct {
	Metrics          []compactTransportRow `json:"metrics"`
	Total            int                   `json:"total"`
	Live             int                   `json:"live"`
	Returned         int                   `json:"returned"`
	NetworkBandwidth uint64                `json:"network_bandwidth"`
	Partial          bool                  `json:"partial"`
}

// defaultMetricsLimit caps the rows sent to the browser. A visor's own tab is known to
// render about 2500 rows in a few seconds.
const defaultMetricsLimit = 2000

// maxMetricsLimit bounds ?limit=, so a caller cannot make the browser render an unbounded
// table.
const maxMetricsLimit = 10000

// reduceTransportMetrics folds a /metrics body element by element, so a truncated body,
// common on large meshes, still yields records with Partial set.
func reduceTransportMetrics(body []byte, limit int, liveOnly bool) (compactTransportMetrics, error) {
	fold := newTransportMetricsFold()
	if err := fold.bodyAdd(bytes.NewReader(body)); err != nil {
		return compactTransportMetrics{Metrics: []compactTransportRow{}}, err
	}
	return fold.reduced(limit, liveOnly), nil
}

// reduceTransportMetricDays folds the newest days of a snapshot without holding a decoded
// day, since one is over 100 MB of JSON.
func reduceTransportMetricDays(mgr metricsSnapshot, days, limit int, liveOnly bool) (compactTransportMetrics, time.Time, error) {
	dates := transportMetricDates(mgr)
	if len(dates) == 0 {
		body, ts, err := fetchLegacyMetricsWindow(mgr, days)
		if err != nil {
			return compactTransportMetrics{}, time.Time{}, err
		}
		out, err := reduceTransportMetrics(body, limit, liveOnly)
		return out, ts, err
	}
	fold := newTransportMetricsFold()
	var newest time.Time
	read := 0
	for _, date := range dates[:min(days, len(dates))] {
		bodies, ts := dayLeafParts(mgr, date)
		if ts.After(newest) {
			newest = ts
		}
		for _, body := range bodies {
			reader, err := gunzipReader(body)
			if err != nil {
				fold.partial = true
				continue
			}
			if err := fold.bodyAdd(reader); err != nil {
				return compactTransportMetrics{}, time.Time{}, err
			}
			read++
		}
	}
	if read == 0 {
		return compactTransportMetrics{}, time.Time{}, ErrTPDMetricsNotReady
	}
	return fold.reduced(limit, liveOnly), newest, nil
}

// gunzipReader reads a leaf that is gzipped, or raw as older publishers wrote it.
func gunzipReader(body []byte) (io.Reader, error) {
	if len(body) < 2 || body[0] != 0x1f || body[1] != 0x8b {
		return bytes.NewReader(body), nil
	}
	return gzip.NewReader(bytes.NewReader(body))
}

// transportMetricsFold sums records into one row per transport. Bodies are added newest
// day first, because only the newest day carries the live flag and the latency.
type transportMetricsFold struct {
	rows    map[string]*compactTransportRow
	keys    map[string]string // one copy of each edge key
	partial bool
}

func newTransportMetricsFold() *transportMetricsFold {
	return &transportMetricsFold{rows: make(map[string]*compactTransportRow), keys: make(map[string]string)}
}

func (f *transportMetricsFold) bodyAdd(r io.Reader) error {
	dec := json.NewDecoder(r)
	// A body that is not an array at all is a real error, most likely an error object from TPD.
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	if tok == nil {
		return nil // a null part holds no records
	}
	if d, ok := tok.(json.Delim); !ok || d != '[' {
		return errNotAnArray
	}
	for dec.More() {
		var m tpdTransportMetric
		if err := dec.Decode(&m); err != nil {
			f.partial = true // truncated mid-record: keep what we have
			return nil
		}
		f.recordAdd(&m)
	}
	return nil
}

func (f *transportMetricsFold) recordAdd(m *tpdTransportMetric) {
	row, seen := f.rows[m.ID]
	if !seen {
		row = &compactTransportRow{ID: m.ID, Type: m.Type, Live: m.Live}
		f.rows[m.ID] = row
	}
	if row.Type == "" {
		row.Type = m.Type
	}
	if row.Latency == nil {
		row.Latency = m.Latency
	}
	if len(row.Edges) == 0 && len(m.Edges) >= 2 {
		row.Edges = []string{f.key(m.Edges[0]), f.key(m.Edges[1])}
	}
	sent, recv := foldDailyBandwidth(m.Daily)
	row.Sent += sent
	row.Recv += recv
}

func (f *transportMetricsFold) key(pk string) string {
	if held, ok := f.keys[pk]; ok {
		return held
	}
	f.keys[pk] = pk
	return pk
}

// reduced returns the rows with the most bandwidth, and totals over all of them.
func (f *transportMetricsFold) reduced(limit int, liveOnly bool) compactTransportMetrics {
	if limit <= 0 {
		limit = defaultMetricsLimit
	}
	limit = min(limit, maxMetricsLimit)

	out := compactTransportMetrics{Total: len(f.rows), Partial: f.partial}
	rows := make([]compactTransportRow, 0, min(len(f.rows), 1024))
	for _, row := range f.rows {
		if row.Live {
			out.Live++
		}
		// Filter for live before the cap, because dead transports vastly outnumber live ones and
		// would fill the page.
		if len(row.Edges) < 2 || (liveOnly && !row.Live) {
			continue
		}
		out.NetworkBandwidth += row.Sent + row.Recv
		if row.Sent+row.Recv == 0 && row.Latency == nil {
			continue // nothing to show in any column
		}
		rows = append(rows, *row)
	}

	// Sort by total bandwidth, the table's order, with ID as the tie break for stable output.
	sort.Slice(rows, func(i, j int) bool {
		bi, bj := rows[i].Sent+rows[i].Recv, rows[j].Sent+rows[j].Recv
		if bi != bj {
			return bi > bj
		}

		return rows[i].ID < rows[j].ID
	})
	out.Metrics = rows[:min(len(rows), limit)]
	out.Returned = len(out.Metrics)

	return out
}

// foldDailyBandwidth mirrors verifiedBandwidth() in tp-metrics.go. It takes the smaller
// of the two edges' figures, since an edge can only overstate.
func foldDailyBandwidth(daily []tpdDailyBandwidth) (aToB, bToA uint64) {
	for _, d := range daily {
		aRep := d.A != nil && (d.A.Sent > 0 || d.A.Recv > 0)
		bRep := d.B != nil && (d.B.Sent > 0 || d.B.Recv > 0)
		switch {
		case aRep && bRep:
			aToB += minU64(d.A.Sent, d.B.Recv)
			bToA += minU64(d.A.Recv, d.B.Sent)
		case aRep:
			aToB += d.A.Sent
			bToA += d.A.Recv
		case bRep:
			aToB += d.B.Recv
			bToA += d.B.Sent
		}
	}

	return aToB, bToA
}

func minU64(a, b uint64) uint64 {
	if a < b {
		return a
	}

	return b
}

// errNotAnArray means TPD sent something other than the array, likely an error object, so
// it is not reported as an empty mesh.
var errNotAnArray = errors.New("tpd metrics: response is not a JSON array")
