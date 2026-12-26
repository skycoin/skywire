// Package router pkg/router/router_mux80_test.go c2-net-routing
//
// Tests #80: an aux leg arriving while the responder's primary is in rgsRaw must be buffered
// (pendingLegs) and its rules not deleted.
package router

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/routing"
	"github.com/skycoin/skywire/pkg/transport"
	"github.com/skycoin/skywire/pkg/transport/network"
)

// newLegTestRouter builds a minimal responder router with a real transport manager and the
// needed maps.
func newLegTestRouter(t *testing.T) *router {
	t.Helper()
	pk, sk := cipher.GenerateKeyPair()
	tm, err := transport.NewManager(nil, nil, nil, &transport.ManagerConfig{
		PubKey:          pk,
		SecKey:          sk,
		DiscoveryClient: transport.NewDiscoveryMock(),
	}, network.ClientFactory{})
	require.NoError(t, err)

	return &router{
		logger:        logging.MustGetLogger("mux80_test"),
		mLogger:       logging.NewMasterLogger(),
		conf:          &Config{PubKey: pk, SecKey: sk},
		tm:            tm,
		rt:            routing.NewTable(logging.MustGetLogger("mux80_rt")),
		rgsNs:         make(map[routing.RouteDescriptor]*NoiseRouteGroup),
		rgsRaw:        make(map[routing.RouteDescriptor]*RouteGroup),
		rgsDatagrams:  make(map[routing.RouteDescriptor]*DatagramRouteGroup),
		datagramPorts: make(map[routing.Port]struct{}),
		pending:       newPendingPackets(),
		pendingLegs:   newPendingLegs(),
		accept:        make(chan acceptEntry, acceptSize),
		done:          make(chan struct{}),
	}
}

// legTestKeys are the (peer, local) identities the responder's descriptor is
// keyed by; a package-level pair keeps every leg for a test sharing one desc.
func legTestKeys() (peer, local cipher.PubKey) {
	peer, _ = cipher.GenerateKeyPair()
	local, _ = cipher.GenerateKeyPair()
	return peer, local
}

const (
	legTestSrcPort routing.Port = 100
	legTestDstPort routing.Port = 200
)

// setupInitializingPrimary puts a mux primary in rgsRaw only, the mid-handshake window.
func (r *router) setupInitializingPrimary(t *testing.T) (*RouteGroup, routing.RouteDescriptor) {
	t.Helper()
	peer, local := legTestKeys()
	desc := routing.NewRouteDescriptor(peer, local, legTestSrcPort, legTestDstPort)

	primaryTpID := uuid.New()
	mt := transport.NewManagedTransportForTest(newWorkingTransport())
	mt.Entry = transport.Entry{ID: primaryTpID, Type: "test"}
	r.tm.InjectTransportForTest(mt)

	fwd := routing.ForwardRule(DefaultRouteKeepAlive, routing.RouteID(1), routing.RouteID(101), primaryTpID, local, peer, legTestDstPort, legTestSrcPort)
	rvs := routing.ConsumeRule(DefaultRouteKeepAlive, routing.RouteID(101), local, peer, legTestSrcPort, legTestDstPort)
	require.NoError(t, r.rt.SaveRule(fwd))
	require.NoError(t, r.rt.SaveRule(rvs))

	rg := NewRouteGroup(DefaultRouteGroupConfig(), r.rt, desc, r.mLogger)
	rg.mux = newRouteMux(r.mLogger.PackageLogger("mux80_mux"), false)
	rg.initiator = false
	rg.appendRules(fwd, rvs, mt, "test: primary leg")

	r.mx.Lock()
	r.rgsRaw[desc] = rg
	r.mx.Unlock()

	return rg, desc
}

// makeAuxRules builds a distinct aux mux leg (unique route IDs + a freshly
// injected transport) for desc. i must be unique within a test.
func (r *router) makeAuxRules(t *testing.T, desc routing.RouteDescriptor, i int) routing.EdgeRules {
	t.Helper()
	peer := desc.SrcPK()
	local := desc.DstPK()

	auxTpID := uuid.New()
	mt := transport.NewManagedTransportForTest(newWorkingTransport())
	mt.Entry = transport.Entry{ID: auxTpID, Type: "test"}
	r.tm.InjectTransportForTest(mt)

	fwd := routing.ForwardRule(DefaultRouteKeepAlive, routing.RouteID(1000+i), routing.RouteID(2000+i), auxTpID, local, peer, legTestDstPort, legTestSrcPort) //nolint:gosec // G115: bounded small test route IDs
	rvs := routing.ConsumeRule(DefaultRouteKeepAlive, routing.RouteID(2000+i), local, peer, legTestSrcPort, legTestDstPort)                                   //nolint:gosec // G115: bounded small test route IDs
	return routing.EdgeRules{Desc: desc, Forward: fwd, Reverse: rvs}
}

// registerPrimary moves rgsRaw to rgsNs and drains buffered legs, as saveRouteGroupRules
// does.
func (r *router) registerPrimary(rg *RouteGroup, desc routing.RouteDescriptor) {
	nrg := &NoiseRouteGroup{rg: rg, Conn: rg}
	r.mx.Lock()
	r.rgsNs[desc] = nrg
	delete(r.rgsRaw, desc)
	r.mx.Unlock()
	r.drainPendingLegs(nrg, desc)
}

func legCount(rg *RouteGroup) int {
	rg.mu.Lock()
	defer rg.mu.Unlock()
	return len(rg.legs)
}

// TestIntroduceRules_AuxLegDuringInitialization checks an early aux leg is buffered, not
// accepted or deleted, and appended on registration.
func TestIntroduceRules_AuxLegDuringInitialization(t *testing.T) {
	r := newLegTestRouter(t)
	rg, desc := r.setupInitializingPrimary(t)
	require.Equal(t, 1, legCount(rg), "primary starts as a single leg")

	aux := r.makeAuxRules(t, desc, 1)
	require.NoError(t, r.IntroduceRules(aux))

	// (i) the aux leg's freshly-installed rules must survive.
	_, errF := r.rt.Rule(aux.Forward.KeyRouteID())
	require.NoError(t, errF, "aux forward rule must not be deleted")
	_, errR := r.rt.Rule(aux.Reverse.KeyRouteID())
	require.NoError(t, errR, "aux reverse rule must not be deleted")

	// (ii) nothing may be pushed to r.accept (that path is what collapses mux).
	select {
	case <-r.accept:
		t.Fatal("aux leg arriving during initialization must not be pushed to r.accept")
	default:
	}

	// It is buffered, not yet appended, while the group is still initializing.
	require.Equal(t, 1, legCount(rg), "aux leg must not append until the group registers")

	// (iii) once the primary registers, the buffered aux leg is appended.
	r.registerPrimary(rg, desc)
	require.Equal(t, 2, legCount(rg), "buffered aux leg must be appended on registration")
	require.False(t, rg.isClosed(), "primary route group must not be closed")
}

// TestAcceptRoutes_DuplicateDescDoesNotDeleteLeg checks AcceptRoutes keeps the rules of a
// leg for a descriptor still initializing.
func TestAcceptRoutes_DuplicateDescDoesNotDeleteLeg(t *testing.T) {
	r := newLegTestRouter(t)
	_, desc := r.setupInitializingPrimary(t)

	aux := r.makeAuxRules(t, desc, 1)
	// Drive the (pre-Fix-A) path directly: hand the aux leg to the accept loop.
	r.accept <- acceptEntry{rules: aux}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_, err := r.AcceptRoutes(ctx)
	require.Error(t, err)
	require.ErrorIs(t, err, errRouteGroupInitializing)

	_, errF := r.rt.Rule(aux.Forward.KeyRouteID())
	require.NoError(t, errF, "forward rule must survive the duplicate-descriptor accept")
	_, errR := r.rt.Rule(aux.Reverse.KeyRouteID())
	require.NoError(t, errR, "reverse rule must survive the duplicate-descriptor accept")
}

// TestMuxSetup_ConcurrentLegsNoCollapse checks N concurrent aux legs converge without
// replacing the primary group. Run with -race.
func TestMuxSetup_ConcurrentLegsNoCollapse(t *testing.T) {
	const nAux = 3
	r := newLegTestRouter(t)
	rg, desc := r.setupInitializingPrimary(t)
	srcPortBefore := rg.desc.SrcPort()

	auxRules := make([]routing.EdgeRules, nAux)
	for i := range nAux {
		auxRules[i] = r.makeAuxRules(t, desc, i+1)
	}

	var wg sync.WaitGroup

	// Registration races the aux arrivals.
	wg.Go(func() {
		time.Sleep(15 * time.Millisecond)
		r.registerPrimary(rg, desc)
	})

	// Aux legs arrive from parallel goroutines, straddling the registration.
	for i := range nAux {
		wg.Add(1)
		go func(rules routing.EdgeRules) {
			defer wg.Done()
			require.NoError(t, r.IntroduceRules(rules))
		}(auxRules[i])
	}
	wg.Wait()

	// Every aux leg lands exactly once (buffered+drained if it arrived during the
	// raw window, immediate-append if after registration) — no collapse.
	require.Equal(t, 1+nAux, legCount(rg), "group must converge to primary + all aux legs")
	require.False(t, rg.isClosed(), "primary route group must never be closed")

	r.mx.Lock()
	nrg, ok := r.rgsNs[desc]
	r.mx.Unlock()
	require.True(t, ok, "the group must be registered in rgsNs")
	require.Same(t, rg, nrg.rg, "the primary rg must never be replaced")
	require.Equal(t, srcPortBefore, rg.desc.SrcPort(), "the primary src port must be stable")
}
