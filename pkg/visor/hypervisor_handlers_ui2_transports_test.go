package visor

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
	"time"

	rpc "github.com/0magnet/gobrpc"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/httputil"
	"github.com/skycoin/skywire/pkg/transport"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

// transportsVisor is a remote visor, which its connections share.
type transportsVisor struct {
	mu   sync.Mutex
	list []*visorapi.TransportSummary
}

func (v *transportsVisor) ids() []uuid.UUID {
	v.mu.Lock()
	defer v.mu.Unlock()
	var ids []uuid.UUID
	for _, tp := range v.list {
		ids = append(ids, tp.ID)
	}
	return ids
}

// transportsConnection is one connection to a transportsVisor. Removing carrier ends it
// before the answer, as on a real visor.
type transportsConnection struct {
	ui2FakeAPI
	visor   *transportsVisor
	carrier uuid.UUID
	cut     func()
	silent  bool
	ended   bool
}

func (c *transportsConnection) GetIsPublic() bool { return false }

func (c *transportsConnection) TransportTypes() ([]string, error) { return []string{"stcpr"}, nil }

func (c *transportsConnection) GetPersistentTransports() ([]transport.PersistentTransports, error) {
	return nil, nil
}

func (c *transportsConnection) HVListDirectVisors() ([]visorapi.HVVisorEntry, error) {
	return nil, errors.New("not a hypervisor")
}

func (c *transportsConnection) Transports([]string, []cipher.PubKey, bool) ([]*visorapi.TransportSummary, error) {
	c.visor.mu.Lock()
	defer c.visor.mu.Unlock()
	if c.ended {
		return nil, rpc.ErrShutdown
	}
	return slices.Clone(c.visor.list), nil
}

func (c *transportsConnection) Transport(id uuid.UUID) (*visorapi.TransportSummary, error) {
	return &visorapi.TransportSummary{ID: id}, nil
}

func (c *transportsConnection) RemoveTransport(id uuid.UUID) error {
	c.visor.mu.Lock()
	defer c.visor.mu.Unlock()
	if c.ended {
		return rpc.ErrShutdown
	}
	c.visor.list = slices.DeleteFunc(c.visor.list, func(tp *visorapi.TransportSummary) bool { return tp.ID == id })
	if id != c.carrier {
		return nil
	}
	c.ended = true
	c.cut()
	if c.silent {
		c.visor.mu.Unlock()
		time.Sleep(2 * time.Second)
		c.visor.mu.Lock()
	}
	return io.ErrUnexpectedEOF
}

type transportsFixture struct {
	hv      *Hypervisor
	visor   *transportsVisor
	conn    *transportsConnection
	named   cipher.PubKey
	base    string
	returns bool
}

// newTransportsFixture has a remote visor with a transport to the hypervisor, which carries
// the connection, two to the visor called "attic", and one to a stranger.
func newTransportsFixture(t *testing.T) *transportsFixture {
	t.Helper()
	hvPK, _ := cipher.GenerateKeyPair()
	pk, _ := cipher.GenerateKeyPair()
	named, _ := cipher.GenerateKeyPair()
	stranger, _ := cipher.GenerateKeyPair()
	f := &transportsFixture{visor: &transportsVisor{}, named: named, returns: true}
	for _, remote := range []cipher.PubKey{hvPK, named, named, stranger} {
		f.visor.list = append(f.visor.list, &visorapi.TransportSummary{ID: uuid.New(), Remote: remote, Type: "stcpr", ThroughputBps: 70 << 20, Log: transport.NewLogEntry()})
	}
	f.hv = &Hypervisor{
		c:        visorconfig.HypervisorConfig{PK: hvPK},
		visor:    &Visor{conf: &visorconfig.V1{Common: &visorconfig.Common{}}, opts: Options{NoCSRF: true}},
		mu:       new(sync.RWMutex),
		selfConn: Conn{API: &ui2FakeAPI{}},
		summaryCache: map[cipher.PubKey]cachedSummary{
			named: {sum: knownVisorSummary(knownVisor{PK: named, Hostname: "attic"}), seenAt: time.Now()},
		},
	}
	f.conn = &transportsConnection{visor: f.visor, carrier: f.visor.list[0].ID, cut: func() {
		if f.returns {
			time.AfterFunc(50*time.Millisecond, func() {
				f.hv.mu.Lock()
				defer f.hv.mu.Unlock()
				f.hv.remoteVisors[pk] = Conn{API: &transportsConnection{visor: f.visor}}
			})
		}
	}}
	f.hv.remoteVisors = map[cipher.PubKey]Conn{pk: {API: f.conn}}
	r := httputil.NewRouter()
	r.Get("/api/csrf", f.hv.getCsrf())
	f.hv.ui2Routes(r)
	srv := httptest.NewServer(r)
	t.Cleanup(srv.Close)
	f.base = srv.URL + "/visors/" + pk.Hex() + "/transports"
	return f
}

// The estimate of the capacity is 70 MiB/s here, and nothing moves.
func TestUI2TransportsThroughputMeasured(t *testing.T) {
	f := newTransportsFixture(t)
	_, body := ui2HX(t, http.MethodGet, f.base+"/body", "", "")
	require.NotContains(t, body, "70.0 MiB/s")
}

func TestTransportRateSample(t *testing.T) {
	var table transportRateTable
	start := time.Now()
	tp := &visorapi.TransportSummary{ID: uuid.New(), Log: transport.NewLogEntry()}
	tps, id := []*visorapi.TransportSummary{tp, nil, {ID: uuid.New()}}, tp.ID.String()
	tp.Log.AddSent(5000)
	require.Empty(t, table.sample("a", tps, start), "one count is no rate")

	tp.Log.AddSent(3000)
	tp.Log.AddRecv(1000)
	require.Equal(t, map[string]float64{id: 400}, table.sample("a", tps, start.Add(10*time.Second)))
	require.Equal(t, map[string]float64{id: 400}, table.sample("a", tps, start.Add(10*time.Second+time.Millisecond)))
	require.Empty(t, table.sample("b", tps, start.Add(11*time.Second)), "each visor has its own counts")
	require.Equal(t, map[string]float64{id: 0}, table.sample("a", tps, start.Add(20*time.Second)))

	tp.Log.Reset()
	require.Empty(t, table.sample("a", tps, start.Add(30*time.Second)), "a counter that went back")
	require.Empty(t, table.sample("a", tps, start.Add(2*time.Minute)), "an old count says nothing about now")
	require.Len(t, table.visors, 1)
}
func TestUI2TransportsHostName(t *testing.T) {
	f := newTransportsFixture(t)
	ids := f.visor.ids()
	_, body := ui2HX(t, http.MethodGet, f.base+"/body?q=ATTIC", "", "")
	require.Contains(t, body, ids[1].String())
	require.Contains(t, body, ids[2].String())
	require.NotContains(t, body, ids[3].String())
	require.Contains(t, body, `data-host-for="`+f.named.Hex()+`">attic</span>`)
}
