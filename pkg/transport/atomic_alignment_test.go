// 64-bit atomic counters must be sync/atomic types. A bare int64 may be 4-aligned on 32-bit
// and panic at runtime. `make test-32bit` checks every package.
package transport

import (
	"reflect"
	"testing"
)

func requireAtomicField(t *testing.T, v any, field string) {
	t.Helper()
	f, ok := reflect.TypeOf(v).FieldByName(field)
	if !ok {
		t.Fatalf("%T has no field %q", v, field)
	}
	if got := f.Type.PkgPath(); got != "sync/atomic" {
		t.Errorf("%T.%s is %s, want a sync/atomic type: a bare 64-bit counter "+
			"panics on 32-bit GOARCHes when its offset is not 8-aligned",
			v, field, f.Type)
	}
}

func TestVStreamCountersAreTypedAtomics(t *testing.T) {
	for _, f := range []string{"sentBytes", "recvBytes"} {
		requireAtomicField(t, VStream{}, f)
	}
	for _, f := range []string{"streamID", "framesUnknownStream", "stalledStreams", "acceptDropped", "relayCount"} {
		requireAtomicField(t, VStreamMux{}, f)
	}
}
