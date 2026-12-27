// Package skysocks pkg/skysocks/spread_test.go c4-app-proxy — the spread policy's tables
// and its two end-to-end share bounds.
package skysocks

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/0magnet/yamux"
	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/skysocks/skysettings"
)

// planChunk is the size of every chunk the tables below place.
const planChunk = int64(1 << 20)

// runPlan plays equal chunks through spreadChoose and returns the bytes per tunnel, with
// no network and no priors.
func runPlan(capsBps []float64, chunks int, p spreadPolicy) []int64 {
	return runPlanWithPriors(capsBps, make([]float64, len(capsBps)), chunks, p)
}

// runPlanWithPriors is runPlan where some tunnels are unmeasured and known only by their
// transports' prior.
func runPlanWithPriors(capsBps, priorBps []float64, chunks int, p spreadPolicy) []int64 {
	carried := make([]int64, len(capsBps))
	for range chunks {
		idx := spreadChoose(capsBps, priorBps, carried, 0, p)
		if idx < 0 {
			break
		}
		carried[idx] += planChunk
	}
	return carried
}

// mustRatio parses a knob value the way the CLI does, so a test sets 0.4 by
// typing 0.4 rather than by pasting its IEEE-754 bit pattern.
func mustRatio(t *testing.T) int64 {
	t.Helper()
	v, err := skysettings.Parse(skysettings.SpreadMaxShare, "0.4")
	require.NoError(t, err)
	return v
}

func shareOf(carried []int64, i int) float64 {
	var total int64
	for _, n := range carried {
		total += n
	}
	if total == 0 {
		return 0
	}
	return float64(carried[i]) / float64(total)
}

// The default weighting follows capacity: 8 MB/s beside 3 MB/s takes 8/11 of the object,
// so the slow tunnel gets fewer chunks.
func TestSpreadChooseIsCapacityProportional(t *testing.T) {
	caps := []float64{8 << 20, 3 << 20}
	carried := runPlan(caps, 110, spreadPolicy{maxShare: 1})

	require.InDelta(t, 0.727, shareOf(carried, 0), 0.02, "the 8 MB/s tunnel takes 8/11")
	require.InDelta(t, 0.273, shareOf(carried, 1), 0.02, "the 3 MB/s tunnel takes 3/11")
}

// weight=even gives equal shares whatever the measured capacity, so bytes say nothing
// about which route is fastest.
func TestSpreadChooseEvenIgnoresCapacity(t *testing.T) {
	caps := []float64{8 << 20, 3 << 20, 1 << 20}
	carried := runPlan(caps, 99, spreadPolicy{maxShare: 1, even: true})

	for i := range caps {
		require.InDelta(t, 1.0/3, shareOf(carried, i), 0.02, "tunnel %d", i)
	}
}

// An unmeasured tunnel without a prior takes exactly one chunk, enough to measure it and
// never enough to decide when the object finishes.
func TestSpreadChooseGivesAnUnmeasuredRouteWithoutAPriorOneProbeChunk(t *testing.T) {
	const chunks = 20
	carried := runPlan([]float64{8 << 20, 0}, chunks, spreadPolicy{maxShare: 1})

	require.Equal(t, planChunk, carried[1], "exactly one probe chunk, not a share")
	require.InDelta(t, 1.0/chunks, shareOf(carried, 1), 0.001)
	require.Equal(t, int64(chunks-1)*planChunk, carried[0], "the measured route carries the rest")
}

// With a prior, an unmeasured route is weighed by it, so one a third as fast takes a third
// of the shares.
func TestSpreadChooseWeighsAnUnmeasuredRouteByItsPrior(t *testing.T) {
	carried := runPlanWithPriors(
		[]float64{9 << 20, 0}, // one measured at 9 MB/s, one never measured
		[]float64{0, 3 << 20}, // ...whose transports say 3 MB/s
		120, spreadPolicy{maxShare: 1})

	require.InDelta(t, 0.75, shareOf(carried, 0), 0.02, "9/(9+3)")
	require.InDelta(t, 0.25, shareOf(carried, 1), 0.02, "3/(9+3) — its prior, not the best weight present")
}

// A measured route wins every tie at equal numbers, keeping the opening chunks off a route
// that has only been described.
func TestSpreadChooseBreaksTiesTowardTheMeasuredRoute(t *testing.T) {
	require.Equal(t, 0, spreadChoose(
		[]float64{4 << 20, 0}, []float64{0, 4 << 20}, []int64{0, 0}, 0,
		spreadPolicy{maxShare: 1}), "same weight, but only one of them is evidence")
}

// max_share 0.4 over three unequal tunnels keeps each near 40 percent, give or take one
// chunk handed while still under the cap.
func TestSpreadChooseHoldsTheCap(t *testing.T) {
	caps := []float64{9 << 20, 3 << 20, 1 << 20}
	const chunks = 100
	carried := runPlan(caps, chunks, spreadPolicy{maxShare: 0.4})

	slack := 1.0 / float64(chunks) // one chunk
	for i := range caps {
		require.LessOrEqualf(t, shareOf(carried, i), 0.4+slack, "tunnel %d is over its cap", i)
	}
	require.Greater(t, shareOf(carried, 0), 0.3, "the fastest tunnel still takes the most it may")
}

// A cap must never be a reason to stall an object: with every tunnel at or over
// its share the cap is ignored and the chunk is still placed.
func TestSpreadChooseNeverStallsOnTheCap(t *testing.T) {
	// One tunnel cannot be under a 0.4 cap of itself, ever.
	require.Equal(t, 0, spreadChoose([]float64{1 << 20}, []float64{0}, []int64{1 << 30}, 0, spreadPolicy{maxShare: 0.4}))
	require.Equal(t, -1, spreadChoose(nil, nil, nil, 0, spreadPolicy{maxShare: 0.4}), "nothing to place it on")
	// The probe bound must not stall an object either. A lone unknown tunnel with its probe
	// spent still gets the next chunk.
	require.Equal(t, 0, spreadChoose([]float64{0}, []float64{0}, []int64{planChunk}, 0, spreadPolicy{maxShare: 1, minRoutes: 2}),
		"a spent probe must not stall an object either")
}

// With cap and floor off the planner defers to pickSessionFor, placing chunks as that does.
func TestSpreadOffLeavesThePickOrderAlone(t *testing.T) {
	t.Cleanup(func() { skysettings.Reset() })
	spreadOff(t)
	require.False(t, spreadPolicyNow().steers())

	c := &Client{}
	pl := c.newSpreadPlanner(spreadDown)
	require.Nil(t, pl.pick(planChunk), "off, the planner defers to the picker")

	require.True(t, skysettings.Apply(map[string]int64{skysettings.SpreadMinRoutes: 3}))
	require.True(t, spreadPolicyNow().steers())
}

// The endgame duplicates only the tail, as earlier duplicates would take a tunnel from a
// chunk not yet fetched.
func TestSpreadDuplicatesOnlyTheTail(t *testing.T) {
	on := spreadPolicy{maxShare: 1, endgame: true}
	off := spreadPolicy{maxShare: 1}

	require.False(t, spreadDuplicates(10, 3, on), "10 chunks left over 3 tunnels: no tail yet")
	require.False(t, spreadDuplicates(3, 3, on), "exactly one chunk each is not a tail")
	require.True(t, spreadDuplicates(2, 3, on))
	require.True(t, spreadDuplicates(1, 3, on))
	require.False(t, spreadDuplicates(0, 3, on))
	require.False(t, spreadDuplicates(1, 1, on), "one tunnel cannot duplicate onto itself")
	require.False(t, spreadDuplicates(1, 3, off), "off by default")
}

// The endgame arms at most one duplicate per tail chunk, on an idle tunnel only, and the
// first answer wins with the object unchanged.
func TestSpreadEndgameDuplicatesTheTailChunksOnly(t *testing.T) {
	synctest.Test(t, spreadEndgameDuplicatesTheTailChunksOnly)
}

func spreadEndgameDuplicatesTheTailChunksOnly(t *testing.T) {
	t.Cleanup(func() { skysettings.Reset() })
	var sessions []*yamux.Session
	stamps := map[*yamux.Session]*tunnelMeter{}
	for range 3 {
		s, done := newTestSession(t)
		defer done() //nolint:gocritic // one deferred close per session is the point
		sessions = append(sessions, s)
		stamps[s] = new(tunnelMeter)
	}
	c := &Client{sessions: sessions, recvStamp: stamps, closeC: make(chan struct{})}
	c.rs = rangeSplitConfig{enabled: true, concurrency: 2, chunkSize: 1 << 10}
	require.True(t, skysettings.Apply(map[string]int64{skysettings.SpreadEndgame: 1}))
	pl := c.newSpreadPlanner(spreadDown)
	require.True(t, pl.pol.endgame)

	const chunkSize, total = int64(1 << 10), int64(8 << 10) // 8 chunks
	var mu sync.Mutex
	attempts := map[int64]int{}
	pinned := map[int64]int{}
	isTail := func(start int64) bool { return total-start < int64(len(sessions))*chunkSize }
	// A tail chunk's first attempt waits for its duplicate to start, or an instant first
	// attempt could finish before the duplicate runs.
	dupStarted := map[int64]chan struct{}{}
	for start := int64(0); start < total; start += chunkSize {
		dupStarted[start] = make(chan struct{})
	}
	f := c.startChunkFetchesPlanned(0, total, chunkSize, pl, func(start, end int64, _ rsProgress, p chunkPlacement) ([]byte, error) {
		mu.Lock()
		attempts[start]++
		if p.pin != nil {
			if pinned[start]++; pinned[start] == 1 {
				close(dupStarted[start])
			}
		}
		mu.Unlock()
		if p.pin == nil && isTail(start) {
			select {
			case <-dupStarted[start]:
			case <-time.After(5 * time.Second):
			}
		}
		return bytes.Repeat([]byte{'x'}, int(end-start+1)), nil
	})

	cli, srv := net.Pipe()
	got := make(chan []byte, 1)
	go func() {
		b, _ := io.ReadAll(srv) //nolint:errcheck
		got <- b
	}()
	f.writeInOrder(cli, nil)
	cli.Close() //nolint:errcheck,gosec
	body := <-got
	require.Len(t, body, int(total), "the duplicate must not add a byte to the object")

	mu.Lock()
	defer mu.Unlock()
	for start := int64(0); start < total; start += chunkSize {
		tail := isTail(start)
		require.LessOrEqual(t, attempts[start], 2, "at most one duplicate per chunk")
		if tail {
			require.LessOrEqual(t, pinned[start], 1, "chunk %d: at most one duplicate", start)
		} else {
			require.Zero(t, pinned[start], "chunk %d is not in the tail and must not be duplicated", start)
		}
	}
	require.Positive(t, pinned[total-chunkSize]+pinned[total-2*chunkSize], "the tail was never duplicated at all")
}

// The ledger is kept whatever the knobs say, since it feeds the `shares=` log line, and
// settle corrects a reservation to what was carried.
func TestSpreadPlannerLedgerAndShares(t *testing.T) {
	t.Cleanup(func() { skysettings.Reset() })
	s0, c0 := newTestSession(t)
	defer c0()
	s1, c1 := newTestSession(t)
	defer c1()

	c := &Client{}
	pl := c.newSpreadPlanner(spreadDown)
	pl.charge(s0, 6<<20)
	pl.charge(s1, 4<<20)
	require.InDelta(t, 0.6, pl.topShare(), 1e-9)

	// The attempt on s0 delivered nothing: the reservation goes back.
	pl.settle(s0, 6<<20, 0)
	require.InDelta(t, 1.0, pl.topShare(), 1e-9, "s1 is now the whole object")
	require.Equal(t, "shares=0:100%,0:0%", pl.sharesLine(), "ports are 0 on a test conn")

	pl.charge(s0, 4<<20)
	require.InDelta(t, 0.5, pl.topShare(), 1e-9)
}

// min_routes is met by promoting pooled standbys, never by dialing, and otherwise runs on
// the routes there are.
func TestEnsureMinRoutesPromotesStandbysAndNeverDials(t *testing.T) {
	t.Cleanup(func() { skysettings.Reset() })
	active, closeA := newTestSession(t)
	defer closeA()
	sb1, close1 := newTestSession(t)
	defer close1()
	sb2, close2 := newTestSession(t)
	defer close2()

	mA, m1, m2 := new(tunnelMeter), new(tunnelMeter), new(tunnelMeter)
	mA.rttMs, m1.rttMs, m2.rttMs = 40, 20, 60
	c := &Client{
		sessions:  []*yamux.Session{active, sb1, sb2},
		recvStamp: map[*yamux.Session]*tunnelMeter{active: mA, sb1: m1, sb2: m2},
		standby:   map[*yamux.Session]bool{sb1: true, sb2: true},
		closeC:    make(chan struct{}),
	}
	require.Equal(t, 1, c.activeLiveCount())

	require.Equal(t, 3, c.ensureMinRoutes(3, spreadDown, "test"), "both standbys promoted")
	require.False(t, c.Standby(sb1))
	require.False(t, c.Standby(sb2))

	// Asking for more than the pool holds is not an error and dials nothing:
	// the object runs on the width that exists.
	require.Equal(t, 3, c.ensureMinRoutes(8, spreadDown, "test"))
	require.Len(t, c.sessions, 3, "ensureMinRoutes must never add a tunnel")
}

// The planner applies min_routes before the first chunk goes out, through the
// same promote path.
func TestSpreadPlannerEnsureRoutesUsesThePool(t *testing.T) {
	t.Cleanup(func() { skysettings.Reset() })
	spreadOff(t)
	active, closeA := newTestSession(t)
	defer closeA()
	sb, closeS := newTestSession(t)
	defer closeS()

	c := &Client{
		sessions:  []*yamux.Session{active, sb},
		recvStamp: map[*yamux.Session]*tunnelMeter{active: new(tunnelMeter), sb: new(tunnelMeter)},
		standby:   map[*yamux.Session]bool{sb: true},
		closeC:    make(chan struct{}),
	}
	require.Zero(t, c.newSpreadPlanner(spreadDown).ensureRoutes(), "set off, nothing is promoted")
	require.True(t, c.Standby(sb))

	require.True(t, skysettings.Apply(map[string]int64{skysettings.SpreadMinRoutes: 2}))
	require.Equal(t, 2, c.newSpreadPlanner(spreadDown).ensureRoutes())
	require.False(t, c.Standby(sb))
}

// newSpreadTestClient builds a client with active and standby tunnels, each a real yamux
// session to a fake exit. It returns the proxy address and client.
func newSpreadTestClient(t *testing.T, backendAddr string, tunnels, standby int, conc int, chunk int64) (string, *Client) {
	t.Helper()
	pair := func() net.Conn {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		require.NoError(t, err)
		defer ln.Close() //nolint:errcheck
		dialed := make(chan net.Conn, 1)
		go func() {
			c, _ := ln.Accept() //nolint:errcheck
			dialed <- c
		}()
		cli, err := net.Dial("tcp", ln.Addr().String())
		require.NoError(t, err)
		go rsFakeExit(t, <-dialed, backendAddr)
		return cli
	}

	client, err := NewClient(pair(), nil)
	require.NoError(t, err)
	for i := 1; i < tunnels; i++ {
		require.NoError(t, client.AddTunnel(pair()))
	}
	for range standby {
		require.NoError(t, client.AddStandbyTunnel(pair()))
	}
	client.SetRangeSplit(true, conc, chunk)
	t.Cleanup(func() { _ = client.Close() }) //nolint:errcheck

	probe, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	proxyAddr := probe.Addr().String()
	probe.Close()                                        //nolint:errcheck,gosec
	go func() { _ = client.ListenAndServe(proxyAddr) }() //nolint:errcheck
	for range 200 {
		if cc, err := net.Dial("tcp", proxyAddr); err == nil {
			cc.Close() //nolint:errcheck,gosec
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	return proxyAddr, client
}

// spreadShares reads the ledger of the most recently completed object off the
// client, the way the completion log line does.
func spreadTopShare(t *testing.T, pl *spreadPlanner, want float64, slack float64, what string) {
	t.Helper()
	require.NotNil(t, pl, "%s: no ledger was kept", what)
	sh := pl.shares()
	var total int64
	seen := map[*yamux.Session]bool{}
	for _, s := range sh {
		require.NotNil(t, s.sess)
		require.Falsef(t, seen[s.sess], "%s: a tunnel appears twice in the ledger", what)
		seen[s.sess] = true
		total += s.bytes
	}
	t.Logf("%s: %s over %d tunnels (%d bytes booked), top=%.1f%%", what, pl.sharesLine(), len(sh), total, 100*pl.topShare())
	require.GreaterOrEqual(t, len(sh), 3, "%s: the object must be spread over at least min_routes tunnels", what)
	require.LessOrEqual(t, pl.topShare(), want+slack, "%s: a tunnel carried more than its cap", what)
}

// End to end, a 50 MB download at max_share 0.4 and min_routes 3 spreads over three
// tunnels, the third promoted from the standby pool, each at most about 40 percent.
func TestSpreadBoundsTheShareOfA50MBDownload(t *testing.T) {
	t.Cleanup(func() { skysettings.Reset() })
	const blobSize = 50 << 20
	blob := make([]byte, blobSize)
	for i := range blob {
		blob[i] = byte(i*31 + 7)
	}
	want := sha256.Sum256(blob)

	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Etag", "\"spreadv1\"")
		http.ServeContent(w, r, "blob.bin", time.Unix(0, 0), bytes.NewReader(blob))
	}))
	defer backend.Close()

	const chunk = int64(1 << 20)
	proxy, client := newSpreadTestClient(t, backend.Listener.Addr().String(), 2, 2, 6, chunk)

	require.True(t, skysettings.Apply(map[string]int64{
		skysettings.SpreadMaxShare:  mustRatio(t),
		skysettings.SpreadMinRoutes: 3,
		skysettings.ChunkMaxBytes:   chunk,
		skysettings.ChunkProbeBytes: chunk,
	}))
	require.InDelta(t, 0.4, setSpreadMaxShare(), 1e-9)

	resp := socks5Get(t, proxy, "/blob.bin")
	defer resp.Body.Close() //nolint:errcheck
	require.Equal(t, 200, resp.StatusCode)
	got, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.Len(t, got, blobSize)
	require.Equal(t, want, sha256.Sum256(got), "the spread object must still be byte-identical")

	// One chunk of a 50 MB object is 2 %.
	spreadTopShare(t, client.lastSpread(), 0.4, float64(chunk)/blobSize, "50 MB download")
}

// The same bound on a 50 MB striped POST, with shares planned on the upload capacity
// estimate.
func TestSpreadBoundsTheShareOfA50MBUpload(t *testing.T) {
	t.Cleanup(func() { skysettings.Reset() })
	defer restoreUploadTunables(uploadChunkBytes, uploadMemBytes, uploadStripeMinBytes, uploadConcurrency)()
	uploadChunkBytes = 1 << 20
	uploadMemBytes = 16 << 20
	uploadStripeMinBytes = 1 << 20
	uploadConcurrency = 2

	const blobSize = 50 << 20
	blob := make([]byte, blobSize)
	for i := range blob {
		blob[i] = byte(i*29 + 3)
	}
	want := sha256.Sum256(blob)

	sink := &stubSink{}
	backend := httptest.NewServer(sink.handler())
	defer backend.Close()

	proxy, client := newSpreadTestClient(t, backend.Listener.Addr().String(), 2, 2, 6, 1<<20)
	require.True(t, skysettings.Apply(map[string]int64{
		skysettings.SpreadMaxShare:  mustRatio(t),
		skysettings.SpreadMinRoutes: 3,
	}))

	resp := socks5Upload(t, proxy, blob)
	defer resp.Body.Close() //nolint:errcheck
	require.Equal(t, 200, resp.StatusCode)
	var got struct {
		Bytes  int64  `json:"bytes"`
		Sha256 string `json:"sha256"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&got))
	require.EqualValues(t, blobSize, got.Bytes)
	require.Equal(t, hex.EncodeToString(want[:]), got.Sha256)
	require.Zero(t, sink.whole, "the body must be striped, not sent whole")

	spreadTopShare(t, client.lastSpread(), 0.4, float64(uploadChunkBytes)/blobSize, "50 MB upload")
}

// Once the policy steers, the download admission gate scales with active width. Unset it
// is one object-wide chunk.concurrency.
func TestChunkAdmissionScalesWithActiveTunnels(t *testing.T) {
	t.Cleanup(func() { skysettings.Reset() })
	spreadOff(t)
	sessions := make([]*yamux.Session, 0, 3)
	meters := map[*yamux.Session]*tunnelMeter{}
	for range 3 {
		s, closeS := newTestSession(t)
		defer closeS() //nolint:revive // the sessions must outlive the loop
		sessions = append(sessions, s)
		meters[s] = new(tunnelMeter)
	}
	c := &Client{
		rs:        rangeSplitConfig{enabled: true, concurrency: 8, chunkSize: 1 << 20},
		sessions:  sessions,
		recvStamp: meters,
		standby:   map[*yamux.Session]bool{},
		closeC:    make(chan struct{}),
	}
	require.Equal(t, 3, c.activeLiveCount())

	// Set off: the pre-spread gate, byte for byte.
	require.Equal(t, 8, c.chunkAdmission(nil), "no planner is the sequential caller")
	require.Equal(t, 8, c.chunkAdmission(c.newSpreadPlanner(spreadDown)), "an inert policy steers nothing")

	// Steering: chunk.tunnel_concurrency (4) × the active width (3).
	require.True(t, skysettings.Apply(map[string]int64{skysettings.SpreadMinRoutes: 3}))
	pl := c.newSpreadPlanner(spreadDown)
	require.True(t, pl.pol.steers())
	require.Equal(t, 12, c.chunkAdmission(pl))

	// The per-tunnel depth is the knob, not a constant.
	require.True(t, skysettings.Apply(map[string]int64{
		skysettings.SpreadMinRoutes:        3,
		skysettings.ChunkTunnelConcurrency: 2,
	}))
	require.Equal(t, 6, c.chunkAdmission(c.newSpreadPlanner(spreadDown)))

	// One active tunnel is not a spread: the object-wide value stands, so the
	// gate never narrows below today's.
	c.standby[sessions[1]] = true
	c.standby[sessions[2]] = true
	require.Equal(t, 1, c.activeLiveCount())
	require.Equal(t, 8, c.chunkAdmission(c.newSpreadPlanner(spreadDown)))
}

// min_routes promotes the standby with the highest measured capacity, not the lowest RTT.
// RTT still governs failover.
func TestEnsureMinRoutesPromotesTheFastestStandby(t *testing.T) {
	t.Cleanup(func() { skysettings.Reset() })
	active, closeA := newTestSession(t)
	defer closeA()
	near, closeN := newTestSession(t)
	defer closeN()
	fast, closeF := newTestSession(t)
	defer closeF()

	mA, mNear, mFast := new(tunnelMeter), new(tunnelMeter), new(tunnelMeter)
	mA.rttMs, mNear.rttMs, mFast.rttMs = 40, 20, 60
	mNear.rxCapBps, mFast.rxCapBps = 1<<20, 8<<20
	mNear.txCapBps, mFast.txCapBps = 8<<20, 1<<20 // the upload ranking is the other way round
	c := &Client{
		sessions:  []*yamux.Session{active, near, fast},
		recvStamp: map[*yamux.Session]*tunnelMeter{active: mA, near: mNear, fast: mFast},
		standby:   map[*yamux.Session]bool{near: true, fast: true},
		closeC:    make(chan struct{}),
	}

	// Downloading: `fast` carries 8x what `near` does, though `near` answers in
	// a third of the time. The RTT rank would have taken `near`.
	require.Equal(t, 2, c.ensureMinRoutes(2, spreadDown, "test"))
	require.False(t, c.Standby(fast), "the highest-capacity standby is promoted")
	require.True(t, c.Standby(near))

	// The direction is the object's: an upload weighs the tx estimate.
	c2 := &Client{
		sessions:  []*yamux.Session{active, near, fast},
		recvStamp: map[*yamux.Session]*tunnelMeter{active: mA, near: mNear, fast: mFast},
		standby:   map[*yamux.Session]bool{near: true, fast: true},
		closeC:    make(chan struct{}),
	}
	require.Equal(t, 2, c2.ensureMinRoutes(2, spreadUp, "test"))
	require.False(t, c2.Standby(near))
	require.True(t, c2.Standby(fast))
}

// With nothing measured there is no capacity to rank on, and the promotion
// falls back to promoteBestStandby's RTT rank — the failover ordering, unchanged.
func TestEnsureMinRoutesFallsBackToTheRTTRank(t *testing.T) {
	t.Cleanup(func() { skysettings.Reset() })
	active, closeA := newTestSession(t)
	defer closeA()
	near, closeN := newTestSession(t)
	defer closeN()
	far, closeF := newTestSession(t)
	defer closeF()

	mA, mNear, mFar := new(tunnelMeter), new(tunnelMeter), new(tunnelMeter)
	mA.rttMs, mNear.rttMs, mFar.rttMs = 40, 20, 60
	c := &Client{
		sessions:  []*yamux.Session{active, near, far},
		recvStamp: map[*yamux.Session]*tunnelMeter{active: mA, near: mNear, far: mFar},
		standby:   map[*yamux.Session]bool{near: true, far: true},
		closeC:    make(chan struct{}),
	}
	require.Equal(t, 2, c.ensureMinRoutes(2, spreadDown, "test"))
	require.False(t, c.Standby(near), "no capacity sample anywhere: the lowest RTT wins")
	require.True(t, c.Standby(far))
}

// Promotion ranks a measured standby first, then one with a prior, then the unknown ones,
// where RTT alone decides.
func TestEnsureMinRoutesRanksMeasuredThenPriorThenRTT(t *testing.T) {
	t.Cleanup(func() { skysettings.Reset() })
	mk := func(t *testing.T) (*yamux.Session, func()) { return newTestSession(t) }

	active, closeA := mk(t)
	defer closeA()
	measured, closeM := mk(t)
	defer closeM()
	priored, closeP := mk(t)
	defer closeP()
	unknown, closeU := mk(t)
	defer closeU()

	build := func() *Client {
		mA, mM, mP, mU := new(tunnelMeter), new(tunnelMeter), new(tunnelMeter), new(tunnelMeter)
		mA.rttMs = 40
		// The ranking must not be readable off the pings: the tunnel nothing is
		// known about is the NEAREST one, which is what the old rank promoted.
		mM.rttMs, mP.rttMs, mU.rttMs = 300, 200, 10
		mM.rxCapBps = 2 << 20 // measured, and the SLOWEST number in the table
		mP.priorBps = 6 << 20 // never measured; its transports say 6 MB/s
		return &Client{
			sessions:  []*yamux.Session{active, measured, priored, unknown},
			recvStamp: map[*yamux.Session]*tunnelMeter{active: mA, measured: mM, priored: mP, unknown: mU},
			standby:   map[*yamux.Session]bool{measured: true, priored: true, unknown: true},
			closeC:    make(chan struct{}),
		}
	}

	// One more route: evidence wins, even though the prior claims three times
	// the throughput and the unknown route pings twenty times better.
	c := build()
	require.Equal(t, 2, c.ensureMinRoutes(2, spreadDown, "test"))
	require.False(t, c.Standby(measured), "a busy-window sample outranks a prior")
	require.True(t, c.Standby(priored))
	require.True(t, c.Standby(unknown))

	// Two more: the prior takes the next seat, and the route nothing is known
	// about is last however well it pings.
	c = build()
	require.Equal(t, 3, c.ensureMinRoutes(3, spreadDown, "test"))
	require.False(t, c.Standby(priored), "a prior outranks knowing nothing")
	require.True(t, c.Standby(unknown), "and the unmeasured, priorless route is last")

	// ...and it is taken only when there is nothing else left.
	c = build()
	require.Equal(t, 4, c.ensureMinRoutes(4, spreadDown, "test"))
	require.False(t, c.Standby(unknown))
}

// Concurrent picks must not all land on one tunnel. The gate admits many chunks at once,
// so pick and reservation must share one lock.
func TestSpreadPickAndReservationAreOneCriticalSection(t *testing.T) {
	t.Cleanup(func() { skysettings.Reset() })
	capsBps := []float64{8 << 20, 5 << 20, 3 << 20}
	sessions := make([]*yamux.Session, 0, len(capsBps))
	meters := map[*yamux.Session]*tunnelMeter{}
	for i := range capsBps {
		s, closeS := newTestSession(t)
		defer closeS() //nolint:revive // the sessions must outlive the loop
		m := new(tunnelMeter)
		m.rxCapBps = capsBps[i]
		sessions = append(sessions, s)
		meters[s] = m
	}
	c := &Client{
		sessions:  sessions,
		recvStamp: meters,
		standby:   map[*yamux.Session]bool{},
		closeC:    make(chan struct{}),
	}
	require.True(t, skysettings.Apply(map[string]int64{
		skysettings.SpreadMaxShare:  mustRatio(t),
		skysettings.SpreadMinRoutes: 3,
	}))
	pl := c.newSpreadPlanner(spreadDown)
	require.True(t, pl.pol.steers())

	// chunk.tunnel_concurrency (4) × 3 active tunnels: the live burst.
	const chunks = 12
	picked := make([]*yamux.Session, chunks)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range chunks {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			picked[i] = pl.pick(planChunk)
		}(i)
	}
	close(start)
	wg.Wait()

	for i, s := range picked {
		require.NotNilf(t, s, "chunk %d was placed nowhere", i)
	}
	total := int64(chunks) * planChunk
	sh := pl.shares()
	require.Len(t, sh, len(capsBps), "the burst must reach every tunnel")
	var booked int64
	for _, s := range sh {
		booked += s.bytes
		// The cap, plus the one chunk a tunnel may be handed while it is
		// still under it.
		require.LessOrEqualf(t, float64(s.bytes), 0.4*float64(total)+float64(planChunk),
			"one tunnel booked %d of the %d bytes in the burst", s.bytes, total)
	}
	require.Equal(t, total, booked, "every pick books its chunk exactly once")
}

// newGoAwaySession is a live tunnel whose peer sent GoAway, so Open() fails while the
// session is not closed, as a failed open on admission does.
func newGoAwaySession(t *testing.T) (*yamux.Session, func()) {
	t.Helper()
	a, b := net.Pipe()
	ssess, err := yamux.Server(b, yamux.DefaultConfig())
	require.NoError(t, err)
	csess, err := yamux.Client(a, yamux.DefaultConfig())
	require.NoError(t, err)
	go func() { _ = ssess.GoAway() }() //nolint:errcheck
	require.Eventually(t, func() bool {
		st, err := csess.Open()
		if err == nil {
			st.Close() //nolint:errcheck,gosec
			return false
		}
		return !csess.IsClosed()
	}, 5*time.Second, 10*time.Millisecond, "the peer's GoAway never arrived")
	return csess, func() {
		_ = csess.Close() //nolint:errcheck
		_ = ssess.Close() //nolint:errcheck
		_ = a.Close()     //nolint:errcheck
		_ = b.Close()     //nolint:errcheck
	}
}

// A failed open must give back its reservation, or phantom bytes steer the object away
// from other tunnels and inflate that one's share.
func TestSpreadUnchargesAFailedOpen(t *testing.T) {
	t.Cleanup(func() { skysettings.Reset() })
	sessions := make([]*yamux.Session, 0, 2)
	meters := map[*yamux.Session]*tunnelMeter{}
	for range 2 {
		s, closeS := newGoAwaySession(t)
		defer closeS() //nolint:revive // the sessions must outlive the loop
		sessions = append(sessions, s)
		meters[s] = new(tunnelMeter)
	}
	c := &Client{
		sessions:  sessions,
		recvStamp: meters,
		standby:   map[*yamux.Session]bool{},
		closeC:    make(chan struct{}),
	}
	require.True(t, skysettings.Apply(map[string]int64{
		skysettings.SpreadMaxShare:  mustRatio(t),
		skysettings.SpreadMinRoutes: 2,
	}))
	pl := c.newSpreadPlanner(spreadDown)

	// The reservation IS on the ledger between the pick and the open — that is
	// what the concurrent picks of the burst above see.
	s := pl.pick(planChunk)
	require.NotNil(t, s)
	require.InDelta(t, 1.0, pl.topShare(), 1e-9)
	pl.uncharge(s, planChunk)
	require.Zero(t, pl.topShare(), "the reservation goes back")

	for i := range 4 {
		_, _, err := c.openChunkStreamFor(chunkPlacement{pl: pl}, planChunk, pickSibling)
		require.Errorf(t, err, "open %d: the peer has gone away", i)
	}
	for _, sh := range pl.shares() {
		require.Zerof(t, sh.bytes, "a failed open left %d phantom bytes", sh.bytes)
	}
	require.Zero(t, pl.topShare())
	require.Equal(t, "shares=none", pl.sharesLine())
}

// spreadOff turns off the shipped cap and floor, since the defaults now steer and off must
// be set explicitly.
func spreadOff(t *testing.T) {
	t.Helper()
	require.True(t, skysettings.Apply(map[string]int64{
		skysettings.SpreadMaxShare:  mustParse(t, skysettings.SpreadMaxShare, "1"),
		skysettings.SpreadMinRoutes: 0,
	}), "spread off")
}

func mustParse(t *testing.T, knob, raw string) int64 {
	t.Helper()
	v, err := skysettings.Parse(knob, raw)
	require.NoError(t, err)
	return v
}

// A route that leaves mid-object keeps its bytes in the total. Counting only remaining
// routes would make them all look over the cap (#5383).
func TestSpreadChooseCountsBytesOnRoutesThatLeft(t *testing.T) {
	const mb = 1 << 20
	caps := []float64{2444672, 1849184}
	require.Equal(t, 1, spreadChoose(caps, []float64{0, 0}, []int64{7 * mb, 6 * mb}, 3*mb, spreadPolicy{maxShare: 0.4}),
		"7 of 16 MB is over the cap; 6 of 16 is not")
	require.Equal(t, 0, spreadChoose(caps, []float64{0, 0}, []int64{7 * mb, 6 * mb}, 0, spreadPolicy{maxShare: 0.4}),
		"without the 3 MB elsewhere both look capped and the faster one is chosen")
}

// A spent probe under its cap outranks a capped tunnel. The numbers are a
// failing spread-cut run: tun2's four chunks are re-placed after its snub.
func TestSpreadChooseWaivesTheProbeBoundBeforeTheCap(t *testing.T) {
	const mb = 1 << 20
	caps := []float64{5225832, 1386862, 0} // direct, t1, the promoted standby
	carried := []int64{6 * mb, 6 * mb, 0}
	pol := spreadPolicy{maxShare: 0.4, minRoutes: 3}
	for left := int64(3); left >= 0; left-- {
		// left is what the snubbed route still holds of its reservation.
		idx := spreadChoose(caps, make([]float64, 3), carried, left*mb, pol)
		require.Equalf(t, 2, idx, "carried %v with %d MB elsewhere", carried, left)
		carried[idx] += mb
	}
	require.Equal(t, []int64{6 * mb, 6 * mb, 4 * mb}, carried)
}
