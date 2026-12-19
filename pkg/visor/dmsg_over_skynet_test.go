package visor

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

func TestDmsgSkynetSkipsRelaysThatCannotReachDst(t *testing.T) {
	var s dmsgSkynetStats
	dst, _ := cipher.GenerateKeyPair()
	r1, _ := cipher.GenerateKeyPair()
	r2, _ := cipher.GenerateKeyPair()
	e2e := "vstream relay: noise handshake with " + dst.String() + ": EOF"

	// One relay failed for another reason: relays may still work.
	s.note(dst, &relayDialError{dst: dst, candidates: 2, tries: []relayTry{
		{relay: r1, err: e2e}, {relay: r2, err: "vstream: no non-DMSG transport to relay"},
	}})
	require.False(t, s.skipRelay(dst))

	// Every relay ended in the end-to-end handshake: skip the tier.
	s.note(dst, &relayDialError{dst: dst, candidates: 2, tries: []relayTry{
		{relay: r1, err: e2e}, {relay: r2, err: e2e},
	}})
	require.True(t, s.skipRelay(dst))

	s.mu.Lock()
	s.relaySkip[dst] = time.Now().Add(-time.Second)
	s.mu.Unlock()
	require.False(t, s.skipRelay(dst))

	d := &routerSkynetDialer{noRelay: true}
	_, err := d.dialDirectOrRelay(context.Background(), dst, 80)
	require.ErrorIs(t, err, errNoRelay)
	require.Contains(t, err.Error(), "relays skipped")
}

func TestDmsgSkynetStatsRecordsRelayFailures(t *testing.T) {
	var s dmsgSkynetStats
	svc, _ := cipher.GenerateKeyPair()
	host, _ := cipher.GenerateKeyPair()
	r1, _ := cipher.GenerateKeyPair()
	r2, _ := cipher.GenerateKeyPair()

	rerr := &relayDialError{
		dst: host, direct: "no transport", candidates: 2, confirmed: 1,
		tries: []relayTry{
			{relay: r1, confirmed: true, stage: "handshake", err: "timed out"},
			{relay: r2, stage: "relay", err: "closed"},
		},
	}
	err := fmt.Errorf("service via host: %w", rerr)
	require.ErrorIs(t, err, errNoRelay)
	s.note(svc, err)
	s.note(svc, nil)

	snap := s.snapshot()
	require.EqualValues(t, 1, snap.Skynet)
	require.EqualValues(t, 1, snap.Fallback)
	require.Len(t, snap.Failures, 1)
	f := snap.Failures[0]
	require.Equal(t, svc.String(), f.PK)
	require.Equal(t, host.String(), f.Dst)
	require.Equal(t, "no transport", f.Direct)
	require.Equal(t, 2, f.Candidates)
	require.Equal(t, 1, f.Confirmed)
	require.Len(t, f.Relays, 2)

	for range dmsgSkynetFailureRing + 5 {
		s.note(host, errors.New("other"))
	}
	snap = s.snapshot()
	require.Len(t, snap.Failures, dmsgSkynetFailureRing)
	require.Empty(t, snap.Failures[0].Dst)
	require.Equal(t, "other", snap.Failures[len(snap.Failures)-1].Error)
}

// schemeRecorder records the URL scheme each request reaches it with.
type schemeRecorder struct{ schemes []string }

func (r *schemeRecorder) RoundTrip(req *http.Request) (*http.Response, error) {
	r.schemes = append(r.schemes, req.URL.Scheme)
	return nil, errors.New("recorded")
}

func TestDmsgURLRoundTripperRewritesDmsgScheme(t *testing.T) {
	pk, _ := cipher.GenerateKeyPair()
	var rec schemeRecorder
	rt := dmsgURLRoundTripper{next: &rec}
	dmsgReq, err := http.NewRequest(http.MethodGet, "dmsg://"+pk.Hex()+":80/health", nil)
	require.NoError(t, err)
	httpReq, err := http.NewRequest(http.MethodGet, "http://"+pk.Hex()+":80/health", nil)
	require.NoError(t, err)
	for _, req := range []*http.Request{dmsgReq, httpReq} {
		resp, _ := rt.RoundTrip(req) //nolint:errcheck
		if resp != nil {
			_ = resp.Body.Close() //nolint:errcheck
		}
	}
	require.Equal(t, []string{"http", "http"}, rec.schemes)
	require.Equal(t, "dmsg", dmsgReq.URL.Scheme, "the caller's request must not change")
}

func TestDmsgSkynetSkipExpires(t *testing.T) {
	var s dmsgSkynetStats
	pk, _ := cipher.GenerateKeyPair()
	require.False(t, s.skynetSkipped(pk))
	s.skipSkynet(pk, time.Hour)
	require.True(t, s.skynetSkipped(pk))
	s.skipSkynet(pk, -time.Second)
	require.False(t, s.skynetSkipped(pk))
}

func TestDialDmsgHTTPServesOwnKeyInProcess(t *testing.T) {
	pk, _ := cipher.GenerateKeyPair()
	v := &Visor{conf: &visorconfig.V1{Common: &visorconfig.Common{PK: pk}}, services: NewServiceRegistry()}
	v.services.Register(80, "test", func(conn net.Conn) {
		_, _ = conn.Write([]byte("self")) //nolint:errcheck
		_ = conn.Close()                  //nolint:errcheck
	})
	conn, err := v.dialDmsgHTTP(context.Background(), "tcp", pk.Hex()+":80")
	require.NoError(t, err)
	defer conn.Close() //nolint:errcheck
	got := make([]byte, 4)
	_, err = io.ReadFull(conn, got)
	require.NoError(t, err)
	require.Equal(t, "self", string(got))
}
