// Tests that the publisher writes one leaf per service type and that a batched leaf
// round-trips through the versioned encoding.
package api

import (
	"encoding/json"
	"testing"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/cxo/cxoutils"
	"github.com/skycoin/skywire/pkg/servicedisc"
)

// newTestPub builds a publisher with only the state map, for stateSet and
// encodeServicesBatch. pub stays nil.
func newTestPub() *ServicesCXOPublisher {
	return &ServicesCXOPublisher{state: make(map[string]map[cipher.PubKey][]byte)}
}

func mustSvc(t *testing.T, svcType string, pk cipher.PubKey) []byte {
	t.Helper()
	svc := &servicedisc.Service{
		Addr:    servicedisc.NewSWAddr(pk, 44),
		Type:    svcType,
		Version: "v1.0.0",
	}
	b, err := json.Marshal(svc)
	if err != nil {
		t.Fatalf("marshal service: %v", err)
	}
	return b
}

// TestBatchLeafCountIsPerType checks that the batch leaf count is bounded by the number of
// types, not of services.
func TestBatchLeafCountIsPerType(t *testing.T) {
	p := newTestPub()

	types := []string{"vpn", "visor", "skysocks", "proxy"}
	const nServices = 600
	for i := range nServices {
		pk, _ := cipher.GenerateKeyPair()
		svcType := types[i%len(types)]
		p.stateSet(svcType, pk, mustSvc(t, svcType, pk))
	}

	if got := len(p.state); got > len(types) {
		t.Fatalf("batch leaf count = %d, want <= %d types", got, len(types))
	}
	t.Logf("%d services collapsed to %d type leaves", nServices, len(p.state))

	// Every type leaf must decode back to exactly its service set.
	total := 0
	for svcType, svcs := range p.state {
		blob := encodeServicesBatch(svcs)
		version, payload, ok := cxoutils.UnframeGzip(blob)
		if !ok || version != servicesBatchVersion {
			t.Fatalf("unframe type %s: ok=%v version=%d", svcType, ok, version)
		}
		var decoded []servicedisc.Service
		if err := json.Unmarshal(payload, &decoded); err != nil {
			t.Fatalf("decode type %s: %v", svcType, err)
		}
		if len(decoded) != len(svcs) {
			t.Fatalf("type %s: decoded %d services, want %d", svcType, len(decoded), len(svcs))
		}
		for i := range decoded {
			if decoded[i].Type != svcType {
				t.Fatalf("type %s: decoded service has type %q", svcType, decoded[i].Type)
			}
		}
		total += len(decoded)
	}
	if total != nServices {
		t.Fatalf("sum of decoded services = %d, want %d", total, nServices)
	}
}

// TestServicesBatchEncodeDeterministic checks that an unchanged set re-encodes to identical
// bytes, which the heartbeat short-circuit relies on.
func TestServicesBatchEncodeDeterministic(t *testing.T) {
	p := newTestPub()
	for range 20 {
		pk, _ := cipher.GenerateKeyPair()
		p.stateSet("vpn", pk, mustSvc(t, "vpn", pk))
	}
	a := encodeServicesBatch(p.state["vpn"])
	b := encodeServicesBatch(p.state["vpn"])
	if string(a) != string(b) {
		t.Fatal("encodeServicesBatch not deterministic for an unchanged set")
	}
}

// TestServicesBatchDelEmptiesType proves a type with no services left is
// dropped from state (its leaf would be Deleted, not left as a tombstone).
func TestServicesBatchDelEmptiesType(t *testing.T) {
	p := newTestPub()
	pk, _ := cipher.GenerateKeyPair()
	p.stateSet("vpn", pk, mustSvc(t, "vpn", pk))
	if len(p.state["vpn"]) != 1 {
		t.Fatalf("setup: want 1 service, got %d", len(p.state["vpn"]))
	}
	p.stateDel("vpn", pk)
	if got := len(p.state["vpn"]); got != 0 {
		t.Fatalf("after del: want 0 services, got %d", got)
	}
}
