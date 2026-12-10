package dmsgclient

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/direct"
	"github.com/skycoin/skywire/pkg/dmsg/disc"
	"github.com/skycoin/skywire/pkg/dmsg/disc/metrics"
	"github.com/skycoin/skywire/pkg/dmsg/discovery/api"
	"github.com/skycoin/skywire/pkg/dmsg/discovery/store"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/pqbinding"
	"github.com/skycoin/skywire/pkg/pqidentity"
)

// statusCounter counts the status codes a discovery returned to entry posts.
type statusCounter struct {
	next http.Handler
	mx   sync.Mutex
	hits map[int]int
}

func (s *statusCounter) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	rec := &statusRecorder{ResponseWriter: w, code: http.StatusOK}
	s.next.ServeHTTP(rec, r)
	if r.Method == http.MethodPost {
		s.mx.Lock()
		s.hits[rec.code]++
		s.mx.Unlock()
	}
}

func (s *statusCounter) count(code int) int {
	s.mx.Lock()
	defer s.mx.Unlock()
	return s.hits[code]
}

type statusRecorder struct {
	http.ResponseWriter
	code int
}

func (r *statusRecorder) WriteHeader(code int) {
	r.code = code
	r.ResponseWriter.WriteHeader(code)
}

// entryPublish does what dmsg's updateClientEntryOnEndpoint does: read this
// client's entry, change it, and put it back.
func entryPublish(ctx context.Context, t *testing.T, dc disc.APIClient, pk cipher.PubKey, sk cipher.SecKey, srv cipher.PubKey, b *pqbinding.Binding) error {
	t.Helper()
	entry, err := dc.Entry(ctx, pk)
	require.NoError(t, err)
	if entry.Client == nil {
		entry.Client = &disc.Client{}
	}
	entry.Client.DelegatedServers = []cipher.PubKey{srv}
	entry.PQBinding = b
	return dc.PutEntry(ctx, sk, entry)
}

// A visor seeds its own key into the direct client, so its entry reads came
// from that seed, always sequence 0, and every update after the first was
// rejected once as out of sequence before the retry. A refused pq binding
// must not cost the resend a sequence either: the resend goes through on its
// first post.
func TestRegisteringFallback_SequenceAfterRefusedBinding(t *testing.T) {
	ctx := context.Background()
	log := logging.MustGetLogger("test")
	pk, sk := cipher.GenerateKeyPair()
	srvPK, _ := cipher.GenerateKeyPair()

	counter := &statusCounter{
		next: api.New(nil, store.NewMock(), metrics.NewEmpty(), true, false, true, "", "", 0).Handler,
		hits: map[int]int{},
	}
	srv := httptest.NewServer(counter)
	t.Cleanup(srv.Close)
	live := disc.NewHTTP(srv.URL, srv.Client(), log)

	srvEntry := &disc.Entry{Static: srvPK, Server: &disc.Server{Address: "127.0.0.1:1"}}
	seeded := direct.NewClient(direct.GetAllEntries(cipher.PubKeys{pk}, []*disc.Entry{srvEntry}), log)
	dc := NewRegisteringFallbackDiscClient(seeded, live, log)

	first := pqBindingTest(t, sk)
	require.NoError(t, entryPublish(ctx, t, dc, pk, sk, srvPK, first))
	require.NoError(t, entryPublish(ctx, t, dc, pk, sk, srvPK, first))
	require.Zero(t, counter.count(http.StatusUnprocessableEntity), "a steady update must not be rejected as out of sequence")

	other := pqBindingTest(t, sk)
	require.ErrorIs(t, entryPublish(ctx, t, dc, pk, sk, srvPK, other), disc.ErrPQBindingConflict)

	// The visor drops the refused binding and sends the entry again.
	require.NoError(t, entryPublish(ctx, t, dc, pk, sk, srvPK, nil))
	require.Zero(t, counter.count(http.StatusUnprocessableEntity), "the resend after a refusal must use the next sequence")

	stored, err := live.Entry(ctx, pk)
	require.NoError(t, err)
	require.Equal(t, uint64(3), stored.Sequence)
}

func pqBindingTest(t *testing.T, sk cipher.SecKey) *pqbinding.Binding {
	t.Helper()
	seeds, _, err := pqidentity.SeedsGenerate()
	require.NoError(t, err)
	id, err := seeds.Identity(sk)
	require.NoError(t, err)
	return id.Binding
}
