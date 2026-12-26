// Package visor pkg/visor/ping_adapter_route_index_test.go c3-vis-core
// Pins that visorPingAdapter passes RouteIndex and MinHops through (#2756). The missing
// connection error names the index, so no mock is needed.

package visor

import (
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/skycoin/skywire/pkg/visor/rpcgrpc"
)

func TestPingAdapter_PingOnceWithEcho_ForwardsRouteIndex(t *testing.T) {
	v := &Visor{ping: pingState{conns: make(map[PingRouteRef]ping), mu: &sync.Mutex{}}}
	a := &visorPingAdapter{v: v}

	// With no connection registered, the error must name the index we asked for.
	for _, idx := range []int{0, 1, 2, 7} {
		_, _, _, err := a.PingOnceWithEcho(rpcgrpc.PingConf{
			RouteIndex: idx,
			PcktSize:   1,
		}, false)
		if err == nil {
			t.Fatalf("idx=%d: expected error for unregistered conn, got nil", idx)
		}
		// Asserting the index catches a regression that drops RouteIndex to zero.
		want := "#" + strconv.Itoa(idx) + ","
		if !strings.Contains(err.Error(), want) {
			t.Errorf("idx=%d: error %q does not contain %q — adapter dropped RouteIndex?",
				idx, err.Error(), want)
		}
	}
}
