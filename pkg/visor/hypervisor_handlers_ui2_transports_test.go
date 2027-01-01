package visor

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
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
	wait, poll := ui2VisorReturnWait, ui2VisorReturnPoll
	ui2VisorReturnWait, ui2VisorReturnPoll = time.Second, 10*time.Millisecond
	t.Cleanup(func() { ui2VisorReturnWait, ui2VisorReturnPoll = wait, poll })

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

func TestUI2TransportsRemoveCarrier(t *testing.T) {
	for name, silent := range map[string]bool{"ended": false, "silent": true} {
		t.Run(name, func(t *testing.T) {
			f := newTransportsFixture(t)
			f.conn.silent = silent
			started := time.Now()
			code, body := ui2HX(t, http.MethodDelete, f.base+"/"+f.conn.carrier.String(), "", "")
			require.Equal(t, http.StatusOK, code, body)
			require.Contains(t, body, "Delete operation completed.")
			require.NotContains(t, body, "EOF")
			require.Contains(t, body, f.visor.ids()[0].String(), "the list comes over the new connection")
			require.Less(t, time.Since(started), 2*time.Second)
			require.Len(t, f.visor.ids(), 3)
		})
	}
}

func TestUI2TransportsRemoveUnchecked(t *testing.T) {
	f := newTransportsFixture(t)
	f.returns = false
	code, body := ui2HX(t, http.MethodDelete, f.base+"/"+f.conn.carrier.String(), "", "")
	require.Equal(t, http.StatusInternalServerError, code)
	require.Contains(t, body, "It is not known whether the transport was removed.")

	// A refresh keeps the list on the page rather than showing a total of 0.
	code, body = ui2HX(t, http.MethodGet, f.base+"/body", "", "")
	require.Equal(t, http.StatusServiceUnavailable, code)
	require.Contains(t, body, "connection is shut down")
}

func TestUI2TransportsRemoveAll(t *testing.T) {
	f := newTransportsFixture(t)
	code, body := ui2HX(t, http.MethodDelete, f.base, "", "")
	require.Equal(t, http.StatusOK, code, body)
	require.Empty(t, f.visor.ids())
	require.NotContains(t, body, "shut down")
	require.Contains(t, body, "Delete operation completed.")
}

func TestUI2TransportsRemoveMatches(t *testing.T) {
	f := newTransportsFixture(t)
	before := f.visor.ids()
	_, body := ui2HX(t, http.MethodGet, f.base+"/body", "", "")
	require.Contains(t, body, ">Remove all</button>")
	require.Contains(t, body, "Remove every transport")

	_, body = ui2HX(t, http.MethodGet, f.base+"/body?q=ATTIC", "", "")
	require.Contains(t, body, ">Remove matches (2)</button>")
	require.Contains(t, body, "that match the search (2)?")

	code, body := ui2HX(t, http.MethodDelete, f.base+"?q=attic", "", "")
	require.Equal(t, http.StatusOK, code, body)
	require.Equal(t, []uuid.UUID{before[0], before[3]}, f.visor.ids())

	code, _ = ui2HX(t, http.MethodDelete, f.base+"?q=nothing-like-it", "", "")
	require.Equal(t, http.StatusOK, code)
	require.Len(t, f.visor.ids(), 2)

	// A label is kept in the browser, which sends the key it belongs to.
	code, _ = ui2HX(t, http.MethodDelete, f.base+"?"+url.Values{"q": {"my label"}, "label_ids": {before[3].String()}}.Encode(), "", "")
	require.Equal(t, http.StatusOK, code)
	require.Equal(t, []uuid.UUID{before[0]}, f.visor.ids())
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
