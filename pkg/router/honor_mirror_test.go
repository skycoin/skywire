package router

import "testing"

// TestHonorsMirrorActiveSet checks only the acceptor with leg-state signaling defers its
// active set to the peer, so it cannot re-admit parked legs.
func TestHonorsMirrorActiveSet(t *testing.T) {
	cases := []struct {
		name       string
		mux        *routeMux
		initiator  bool
		wantHonors bool
	}{
		{"acceptor-with-signaling", &routeMux{legStateEnabled: true}, false, true},
		{"initiator-with-signaling", &routeMux{legStateEnabled: true}, true, false},
		{"acceptor-no-signaling", &routeMux{legStateEnabled: false}, false, false},
		{"initiator-no-signaling", &routeMux{legStateEnabled: false}, true, false},
		{"nil-mux", nil, false, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rg := &RouteGroup{mux: c.mux, initiator: c.initiator}
			if got := rg.honorsMirrorActiveSet(); got != c.wantHonors {
				t.Fatalf("honorsMirrorActiveSet = %v, want %v", got, c.wantHonors)
			}
		})
	}
}
