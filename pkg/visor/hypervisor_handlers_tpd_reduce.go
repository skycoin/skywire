// Package visor pkg/visor/hypervisor_handlers_tpd_reduce.go c3-vis-core
// Folds TPD's /metrics, over 60 MB, into capped rows with the full total. Proxied
// verbatim it was truncated, hit WriteTimeout and froze the browser.
package visor

import (
	"bytes"
	"encoding/json"
	"errors"
	"sort"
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
	if limit <= 0 {
		limit = defaultMetricsLimit
	}
	if limit > maxMetricsLimit {
		limit = maxMetricsLimit
	}

	out := compactTransportMetrics{Metrics: []compactTransportRow{}}

	dec := json.NewDecoder(bytes.NewReader(body))

	// Opening '['. A body that is not an array at all is a real error — most
	// likely TPD returned an error object — and the caller should say so.
	tok, err := dec.Token()
	if err != nil {
		return out, err
	}
	if d, ok := tok.(json.Delim); !ok || d != '[' {
		return out, errNotAnArray
	}

	rows := make([]compactTransportRow, 0, 1024)
	for dec.More() {
		var m tpdTransportMetric
		if err := dec.Decode(&m); err != nil {
			// Truncated mid-record: keep what we have.
			out.Partial = true
			break
		}
		out.Total++
		if m.Live {
			out.Live++
		}

		if len(m.Edges) < 2 {
			continue
		}
		// Filter for live before the cap, because dead transports vastly outnumber live ones and
		// would fill the page.
		if liveOnly && !m.Live {
			continue
		}
		sent, recv := foldDailyBandwidth(m.Daily)
		out.NetworkBandwidth += sent + recv
		if sent+recv == 0 && m.Latency == nil {
			// Same drop the client applied: a transport with neither traffic
			// nor a latency sample has nothing to show in any column.
			continue
		}

		rows = append(rows, compactTransportRow{
			ID:      m.ID,
			Type:    m.Type,
			Live:    m.Live,
			Edges:   []string{m.Edges[0], m.Edges[1]},
			Latency: m.Latency,
			Sent:    sent,
			Recv:    recv,
		})
	}

	// Sort by total bandwidth, the table's order, with ID as the tie break for stable output.
	sort.Slice(rows, func(i, j int) bool {
		bi, bj := rows[i].Sent+rows[i].Recv, rows[j].Sent+rows[j].Recv
		if bi != bj {
			return bi > bj
		}

		return rows[i].ID < rows[j].ID
	})

	if len(rows) > limit {
		rows = rows[:limit]
	}
	out.Metrics = rows
	out.Returned = len(rows)

	return out, nil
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
