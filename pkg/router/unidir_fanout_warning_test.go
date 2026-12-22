// Package router pkg/router/unidir_fanout_warning_test.go c2-net-routing
package router

import (
	"bytes"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/logging"
)

// TestUnidirFanoutWarning checks that the "exit is not honoring the mirrored
// active set" warning fires only when the exit had a better leg to use. A group
// with only direct legs, and the acceptor of an upload, warned on every sample.
func TestUnidirFanoutWarning(t *testing.T) {
	const kb = uint64(1024)
	tests := []struct {
		name     string
		acceptor bool
		flipped  bool
		direct   []bool // class of each leg
		standby  int    // leg parked by the initiator, 0 for none
		samples  [][]uint64
		warnings int
	}{
		{name: "sole direct leg", direct: []bool{true}, samples: [][]uint64{{kb}, {kb}, {kb}}},
		{name: "two direct legs", direct: []bool{true, true}, samples: [][]uint64{{kb, kb}, {kb, kb}, {kb, kb}}},
		{name: "upload seen by the acceptor", acceptor: true, direct: []bool{true, false}, samples: [][]uint64{{kb, 0}, {kb, 0}, {kb, 0}}},
		{name: "flipped download on the direct leg", flipped: true, direct: []bool{true, false}, samples: [][]uint64{{kb, 0}, {kb, 0}, {kb, 0}}},
		{name: "in flight across a park", direct: []bool{true, false, false}, standby: 2, samples: [][]uint64{{0, kb, kb}, {0, kb, 0}, {0, kb, 0}}},
		{name: "retransmits on the direct leg", direct: []bool{true, false}, samples: [][]uint64{{kb, 9 * kb}, {kb, 9 * kb}, {kb, 9 * kb}}},
		{name: "download stays on the direct leg", direct: []bool{true, false}, samples: [][]uint64{{kb, 0}, {kb, 0}, {kb, 0}}, warnings: 1},
		{name: "download stays on a parked leg", direct: []bool{true, false, false}, standby: 2, samples: [][]uint64{{0, kb, kb}, {0, kb, kb}, {0, kb, kb}}, warnings: 1},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rg, mts, _ := createMuxRouteGroup(t, len(tc.direct))
			var logged bytes.Buffer
			master := logging.NewMasterLogger()
			master.Out = &logged
			rg.logger = master.PackageLogger("unidir-warning-test")
			rg.initiator = !tc.acceptor
			rg.mux.legStateEnabled = true
			rg.mux.setDirectional(rg.initiator, rg.desc.DstPK(), rg.desc.SrcPK())
			rg.mux.setFlipped(tc.flipped)
			for i, direct := range tc.direct {
				remote, _ := cipher.GenerateKeyPair()
				if direct {
					remote = rg.desc.DstPK()
				}
				setRemoteForTest(mts[i], remote)
			}
			rg.mux.setLegStandby(tc.standby, true)

			rg.legDataProgressServiceFn(0) // seed the per-leg recv snapshot
			for _, sample := range tc.samples {
				for i, n := range sample {
					rg.mux.recordPayload(i, n)
				}
				rg.legDataProgressServiceFn(0)
			}
			require.Equal(t, tc.warnings, strings.Count(logged.String(), "not honoring the mirrored active set"), logged.String())
		})
	}
}
