package api

import (
	"context"
	stdjson "encoding/json"
	"io"
	"net/http"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/disc"
	"github.com/skycoin/skywire/pkg/pqbinding"
	"github.com/skycoin/skywire/pkg/pqidentity"
)

// pqNodeForTest is a key with seeds and the recovery key they commit to.
type pqNodeForTest struct {
	pk       cipher.PubKey
	sk       cipher.SecKey
	seeds    *pqidentity.Seeds
	recovery *pqbinding.RecoveryKey
}

func newPQNodeForTest(t *testing.T, sk cipher.SecKey) pqNodeForTest {
	t.Helper()
	pk, err := sk.PubKey()
	require.NoError(t, err)
	seeds, err := pqidentity.SeedsGenerate()
	require.NoError(t, err)
	recovery, err := seeds.RecoveryKeyFor(seeds.Recovery())
	require.NoError(t, err)
	return pqNodeForTest{pk: pk, sk: sk, seeds: seeds, recovery: recovery}
}

func (n pqNodeForTest) binding(t *testing.T) *pqbinding.Binding {
	t.Helper()
	id, err := n.seeds.Identity(n.sk)
	require.NoError(t, err)
	return id.Binding
}

// rebindTo signs, with n's recovery key, the replacement of n's binding by next's.
func (n pqNodeForTest) rebindTo(t *testing.T, next pqNodeForTest) *pqbinding.Rebind {
	t.Helper()
	r, err := pqbinding.RebindSign(n.recovery, n.binding(t), next.binding(t))
	require.NoError(t, err)
	return r
}

func pqEntryPost(ctx context.Context, t *testing.T, dc disc.APIClient, n pqNodeForTest) error {
	t.Helper()
	e := disc.NewClientEntry(n.pk, 0, nil)
	e.PQBinding = n.binding(t)
	require.NoError(t, e.Sign(n.sk))
	return dc.PostEntry(ctx, e)
}

func pqHistoryFetch(t *testing.T, url string, client *http.Client, pk cipher.PubKey) []disc.PQRebindRecord {
	t.Helper()
	resp, err := client.Get(url + "/dmsg-discovery/pq-binding/" + pk.Hex() + "/history")
	require.NoError(t, err)
	defer resp.Body.Close() //nolint:errcheck
	require.Equal(t, http.StatusOK, resp.StatusCode)
	raw, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	var out []disc.PQRebindRecord
	require.NoError(t, stdjson.Unmarshal(raw, &out))
	return out
}

func TestPQRebindAcceptedThenReplayRefused(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	srv, dc := pqBindingServer(t)
	rebinder := dc.(disc.PQRebinder)
	_, sk := cipher.GenerateKeyPair()
	first := newPQNodeForTest(t, sk)
	require.NoError(t, pqEntryPost(ctx, t, dc, first))
	require.Empty(t, pqHistoryFetch(t, srv.URL, srv.Client(), first.pk))

	second := newPQNodeForTest(t, sk)
	r := first.rebindTo(t, second)
	require.NoError(t, rebinder.PQRebind(ctx, r))

	got, _ := pqBindingFetch(t, srv, first.pk)
	require.True(t, got.SameContent(second.binding(t)))
	history := pqHistoryFetch(t, srv.URL, srv.Client(), first.pk)
	require.Len(t, history, 1)
	require.True(t, history[0].Replaced.SameContent(first.binding(t)))
	require.NoError(t, history[0].Rebind.Verify(history[0].Replaced), "the history can be checked again")

	// The visor now publishes its new binding in its entry.
	e := disc.NewClientEntry(first.pk, 0, nil)
	e.PQBinding = second.binding(t)
	require.NoError(t, e.Sign(sk))
	require.NoError(t, dc.PutEntry(ctx, sk, e))

	// A replay names the binding that is gone, and the spent recovery key no
	// longer matches the current digest.
	require.ErrorIs(t, rebinder.PQRebind(ctx, r), pqbinding.ErrRebindStale)
	got, _ = pqBindingFetch(t, srv, first.pk)
	require.True(t, got.SameContent(second.binding(t)))
	require.Len(t, pqHistoryFetch(t, srv.URL, srv.Client(), first.pk), 1)

	// The chain goes on with the second recovery key.
	third := newPQNodeForTest(t, sk)
	require.NoError(t, rebinder.PQRebind(ctx, second.rebindTo(t, third)))
	require.Len(t, pqHistoryFetch(t, srv.URL, srv.Client(), first.pk), 2)
}

func TestPQRebindRefused(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	srv, dc := pqBindingServer(t)
	rebinder := dc.(disc.PQRebinder)
	_, sk := cipher.GenerateKeyPair()
	first := newPQNodeForTest(t, sk)
	second := newPQNodeForTest(t, sk)
	stranger := newPQNodeForTest(t, sk)
	// SLH-DSA signatures take seconds, so each is made once and copied.
	valid := first.rebindTo(t, second)
	otherContent := first.rebindTo(t, stranger)
	strangerKey, err := pqbinding.RebindSign(stranger.recovery, first.binding(t), second.binding(t))
	require.NoError(t, err)
	clone := func(r *pqbinding.Rebind) *pqbinding.Rebind {
		c := *r
		b := *r.Binding
		c.Binding = &b
		return &c
	}

	// Nothing to replace yet.
	require.ErrorIs(t, rebinder.PQRebind(ctx, valid), disc.ErrKeyNotFound)

	require.NoError(t, pqEntryPost(ctx, t, dc, first))

	// A recovery key the current binding does not commit to.
	require.ErrorIs(t, rebinder.PQRebind(ctx, strangerKey), pqbinding.ErrRebindRecoveryKey)

	// The new binding without its ML-DSA self-signature.
	r := clone(valid)
	r.Binding.MLDSASignature = nil
	require.ErrorIs(t, rebinder.PQRebind(ctx, r), pqbinding.ErrMLDSASignature)

	// A recovery signature over other content.
	r = clone(valid)
	r.RecoverySignature = otherContent.RecoverySignature
	require.ErrorIs(t, rebinder.PQRebind(ctx, r), pqbinding.ErrRebindSignature)

	// A recovery algorithm other than the one the binding commits to.
	r = clone(valid)
	r.RecoveryAlgorithm = pqbinding.RecoveryAlgorithmMLDSA65
	require.ErrorIs(t, rebinder.PQRebind(ctx, r), pqbinding.ErrRebindRecoveryAlgorithm)

	got, _ := pqBindingFetch(t, srv, first.pk)
	require.True(t, got.SameContent(first.binding(t)), "every refusal leaves the binding as it was")
	require.Empty(t, pqHistoryFetch(t, srv.URL, srv.Client(), first.pk))
}

// Two rebinds of the same binding race. Exactly one wins and the other is
// refused as stale.
func TestPQRebindConcurrentOneWins(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	srv, dc := pqBindingServer(t)
	rebinder := dc.(disc.PQRebinder)
	_, sk := cipher.GenerateKeyPair()
	first := newPQNodeForTest(t, sk)
	require.NoError(t, pqEntryPost(ctx, t, dc, first))

	const n = 3
	nexts := make([]pqNodeForTest, n)
	rebinds := make([]*pqbinding.Rebind, n)
	var signing sync.WaitGroup
	for i := range n {
		nexts[i] = newPQNodeForTest(t, sk)
		signing.Go(func() {
			r, err := pqbinding.RebindSign(first.recovery, first.binding(t), nexts[i].binding(t))
			assert.NoError(t, err)
			rebinds[i] = r
		})
	}
	signing.Wait()
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() { errs[i] = rebinder.PQRebind(ctx, rebinds[i]) })
	}
	wg.Wait()

	winner := -1
	for i, err := range errs {
		if err == nil {
			require.Equal(t, -1, winner, "only one rebind may win")
			winner = i
			continue
		}
		require.ErrorIs(t, err, pqbinding.ErrRebindStale)
	}
	require.NotEqual(t, -1, winner)
	require.Less(t, winner, len(nexts))
	got, _ := pqBindingFetch(t, srv, first.pk)
	require.True(t, got.SameContent(nexts[winner].binding(t))) //nolint:gosec // G602: winner is checked above
	require.Len(t, pqHistoryFetch(t, srv.URL, srv.Client(), first.pk), 1)
}

// A binding that names an ML-DSA key it holds no signature from is refused on
// the entry path too.
func TestPQBindingForgedSelfSignatureRefused(t *testing.T) {
	ctx := context.Background()
	srv, dc := pqBindingServer(t)
	_, sk := cipher.GenerateKeyPair()
	n := newPQNodeForTest(t, sk)
	e := disc.NewClientEntry(n.pk, 0, nil)
	e.PQBinding = n.binding(t)
	e.PQBinding.MLDSASignature = newPQNodeForTest(t, sk).binding(t).MLDSASignature
	require.NoError(t, e.Sign(sk))
	require.ErrorIs(t, dc.PostEntry(ctx, e), disc.ErrValidationPQBinding)
	_, status := pqBindingFetch(t, srv, n.pk)
	require.Equal(t, http.StatusNotFound, status)
}

// The chain endpoint serves the inception binding and every rebind. Its ID is
// that of the first binding and stays the same across rebinds.
func TestPQBindingChain(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	_, dc := pqBindingServer(t)
	reader := dc.(disc.PQChainReader)
	_, sk := cipher.GenerateKeyPair()
	first := newPQNodeForTest(t, sk)

	_, err := reader.PQChain(ctx, first.pk)
	require.ErrorIs(t, err, disc.ErrKeyNotFound)

	require.NoError(t, pqEntryPost(ctx, t, dc, first))
	chain, err := reader.PQChain(ctx, first.pk)
	require.NoError(t, err)
	id := first.binding(t).ID()
	require.NoError(t, chain.Verify(id))
	require.Empty(t, chain.Rebinds)

	second := newPQNodeForTest(t, sk)
	require.NoError(t, dc.(disc.PQRebinder).PQRebind(ctx, first.rebindTo(t, second)))
	chain, err = reader.PQChain(ctx, first.pk)
	require.NoError(t, err)
	require.NoError(t, chain.Verify(id), "the ID is unchanged by the rebind")
	require.Equal(t, id, chain.ID())
	require.Len(t, chain.Rebinds, 1)
	require.True(t, chain.Current().SameContent(second.binding(t)))
	require.ErrorIs(t, chain.Verify(second.binding(t).ID()), pqbinding.ErrChainID)
}

// A develop build's visor still sends a v2 binding. Discovery drops it from
// the entry, keeps the entry and stores nothing for the key, so the key's
// first v3 binding is still open.
func TestPQBindingV2InEntryIgnored(t *testing.T) {
	ctx := context.Background()
	srv, dc := pqBindingServer(t)
	pk, sk := cipher.GenerateKeyPair()
	n := newPQNodeForTest(t, sk)

	v2 := n.binding(t)
	v2.Label = pqbinding.LabelV2
	e := disc.NewClientEntry(pk, 0, nil)
	e.PQBinding = v2
	require.NoError(t, e.Sign(sk))
	require.NoError(t, dc.PostEntry(ctx, e))

	got, err := dc.Entry(ctx, pk)
	require.NoError(t, err)
	require.NoError(t, got.VerifySignature())
	require.Nil(t, got.PQBinding, "the v2 binding is not kept in the entry")
	_, status := pqBindingFetch(t, srv, pk)
	require.Equal(t, http.StatusNotFound, status, "nor stored as a first binding")

	e.PQBinding = n.binding(t)
	require.NoError(t, dc.PutEntry(ctx, sk, e))
	stored, status := pqBindingFetch(t, srv, pk)
	require.Equal(t, http.StatusOK, status)
	require.True(t, stored.SameContent(n.binding(t)))
}
