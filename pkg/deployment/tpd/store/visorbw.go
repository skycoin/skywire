// Package store pkg/deployment/tpd/store/visorbw.go c3-net-discovery
//
// Per-visor daily bandwidth for reward pool 2. Traffic on one network or public IP is left
// out, so operators cannot pay themselves for moving bytes between their own visors.
package store

// VisorBWDayPrefix is the per-visor bandwidth feed's sub-tree; a settled day
// is at VisorBWDayPath(date).
const VisorBWDayPrefix = "visorbw/day/"

// VisorBWDayPath is the leaf for one settled day.
func VisorBWDayPath(date string) string { return VisorBWDayPrefix + date }

// VisorBWDay is one settled day of per-visor bandwidth.
type VisorBWDay struct {
	Version int    `json:"version"`
	Date    string `json:"date"`
	// Transports is how many moved bytes that day, and SameNetworkExcluded how many were left out
	// for being marked same-network or sharing a public IP.
	Transports          int `json:"transports"`
	SameNetworkExcluded int `json:"same_network_excluded"`
	// Unverified is how many transports only one edge reported that day. Their
	// bytes are not paid, since the other edge does not confirm them.
	Unverified int `json:"unverified"`
	// Visors maps a visor's public key (hex) to the bytes it sent that day,
	// by transport type.
	Visors map[string]map[string]uint64 `json:"visors"`
}

// VisorBWVersion is the VisorBWDay version. It continues the reward system's bandwidth-file
// versions (1 and 2), so a leaf body is a hist/<date>_bandwidth.json.
const VisorBWVersion = 3

// SenderBytes is the lesser of what an edge reports sending and the other receiving. One
// reporter pays neither, and shared checkpoints cap it further.
func SenderBytes(d DailyEdgeBandwidth) (sentA, sentB uint64) {
	if !BothReported(d) {
		return 0, 0
	}
	return checkpointCap(min(d.A.Sent, d.B.Recv), d.A), checkpointCap(min(d.B.Sent, d.A.Recv), d.B)
}

// checkpointSlack is what a sender may be paid beyond its verified bytes, for those since the
// last shared checkpoint and those that crossed the day boundary.
func checkpointSlack(n uint64) uint64 { return max(256<<20, n/20) }

// checkpointCap caps n, the bytes an edge sent by the counters, by what its
// stream checkpoints verify, once the two edges reported the same conn.
func checkpointCap(n uint64, sender *EdgeBandwidth) uint64 {
	if !sender.Checked {
		return n
	}
	return min(n, sender.Verified+checkpointSlack(n))
}

// BothReported is whether both edges of a transport reported bytes for the day.
func BothReported(d DailyEdgeBandwidth) bool { return Reported(d.A) && Reported(d.B) }

// Reported is whether an edge has a record with any bytes in it. An all zero
// record has not reported yet.
func Reported(e *EdgeBandwidth) bool { return e != nil && (e.Sent > 0 || e.Recv > 0) }

// ComputeVisorBW reduces a day to per-visor sent bytes by type, leaving out same-network
// transports and, if samePublicIP is not nil, those sharing an IP.
func ComputeVisorBW(records []TransportMetric, date string, samePublicIP func(a, b string) bool) VisorBWDay {
	out := VisorBWDay{Version: VisorBWVersion, Date: date, Visors: map[string]map[string]uint64{}}
	add := func(pk, typ string, n uint64) {
		if n == 0 {
			return
		}
		m := out.Visors[pk]
		if m == nil {
			m = map[string]uint64{}
			out.Visors[pk] = m
		}
		m[typ] += n
	}
	for _, tp := range records {
		if len(tp.Edges) != 2 || tp.Edges[0] == tp.Edges[1] {
			continue
		}
		var sentA, sentB uint64
		sameNetwork, oneSided := false, false
		for _, d := range tp.Daily {
			if d.Date != date {
				continue
			}
			a, b := SenderBytes(d)
			sentA += a
			sentB += b
			sameNetwork = sameNetwork || d.SameNetwork
			oneSided = oneSided || Reported(d.A) != Reported(d.B)
		}
		if sentA == 0 && sentB == 0 {
			if oneSided && !sameNetwork {
				out.Unverified++
			}
			continue
		}
		out.Transports++
		if sameNetwork || (samePublicIP != nil && samePublicIP(tp.Edges[0], tp.Edges[1])) {
			out.SameNetworkExcluded++
			continue
		}
		add(tp.Edges[0], tp.Type, sentA)
		add(tp.Edges[1], tp.Type, sentB)
	}
	return out
}
