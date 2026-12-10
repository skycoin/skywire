package api

import (
	"context"
	"crypto/mldsa"
	"crypto/mlkem"
	stdjson "encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/disc"
	"github.com/skycoin/skywire/pkg/dmsg/disc/metrics"
	"github.com/skycoin/skywire/pkg/dmsg/discovery/store"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/pqbinding"
)

func pqBindingForTest(t *testing.T, sk cipher.SecKey) *pqbinding.Binding {
	t.Helper()
	kem, err := mlkem.GenerateKey768()
	require.NoError(t, err)
	dsa, err := mldsa.GenerateKey(mldsa.MLDSA65())
	require.NoError(t, err)
	b, err := pqbinding.New(sk, kem.EncapsulationKey().Bytes(), dsa.PublicKey().Bytes(), pqbinding.Digest{7}, time.Now())
	require.NoError(t, err)
	return b
}

func pqBindingServer(t *testing.T) (*httptest.Server, disc.APIClient) {
	t.Helper()
	srv := httptest.NewServer(New(nil, store.NewMock(), metrics.NewEmpty(), true, false, true, "", "", 0).Handler)
	t.Cleanup(srv.Close)
	return srv, disc.NewHTTP(srv.URL, srv.Client(), logging.MustGetLogger("pq_binding_test"))
}

func pqBindingFetch(t *testing.T, srv *httptest.Server, pk cipher.PubKey) (*pqbinding.Binding, int) {
	t.Helper()
	resp, err := srv.Client().Get(srv.URL + "/dmsg-discovery/pq-binding/" + pk.Hex())
	require.NoError(t, err)
	defer resp.Body.Close() //nolint:errcheck
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	if resp.StatusCode != http.StatusOK {
		return nil, resp.StatusCode
	}
	var b pqbinding.Binding
	require.NoError(t, stdjson.Unmarshal(body, &b))
	return &b, resp.StatusCode
}

// The first valid binding for a key is kept. The same binding can be published
// again, and a different one is refused with ErrPQBindingConflict.
func TestPQBindingFirstWins(t *testing.T) {
	ctx := context.Background()
	srv, dc := pqBindingServer(t)
	pk, sk := cipher.GenerateKeyPair()

	_, status := pqBindingFetch(t, srv, pk)
	require.Equal(t, http.StatusNotFound, status)

	first := pqBindingForTest(t, sk)
	e := disc.NewClientEntry(pk, 0, nil)
	e.PQBinding = first
	require.NoError(t, e.Sign(sk))
	require.NoError(t, dc.PostEntry(ctx, e))

	got, status := pqBindingFetch(t, srv, pk)
	require.Equal(t, http.StatusOK, status)
	require.NoError(t, got.Verify())
	require.True(t, got.SameContent(first))

	// Identical re-publication, as every entry update does.
	require.NoError(t, dc.PutEntry(ctx, sk, e))

	// The same content signed again is the same binding.
	resigned, err := pqbinding.New(sk, first.MLKEMKey, first.MLDSAKey, first.RecoveryDigest, time.Unix(first.Timestamp, 0))
	require.NoError(t, err)
	e.PQBinding = resigned
	require.NoError(t, dc.PutEntry(ctx, sk, e))

	// A different binding for the same key is refused and the first one kept.
	e.PQBinding = pqBindingForTest(t, sk)
	require.ErrorIs(t, dc.PutEntry(ctx, sk, e), disc.ErrPQBindingConflict)
	got, _ = pqBindingFetch(t, srv, pk)
	require.True(t, got.SameContent(first))

	// Leaving the binding out is still accepted, so an entry update never depends on it.
	e.PQBinding = nil
	require.NoError(t, dc.PutEntry(ctx, sk, e))
	got, _ = pqBindingFetch(t, srv, pk)
	require.True(t, got.SameContent(first))
}

func TestPQBindingInvalidIsRefused(t *testing.T) {
	ctx := context.Background()
	srv, dc := pqBindingServer(t)
	pk, sk := cipher.GenerateKeyPair()
	_, otherSK := cipher.GenerateKeyPair()

	e := disc.NewClientEntry(pk, 0, nil)
	e.PQBinding = pqBindingForTest(t, otherSK)
	require.NoError(t, e.Sign(sk))
	require.ErrorIs(t, dc.PostEntry(ctx, e), disc.ErrValidationPQBinding, "another key's binding")

	e.PQBinding = pqBindingForTest(t, sk)
	e.PQBinding.Timestamp++
	require.NoError(t, e.Sign(sk))
	require.ErrorIs(t, dc.PostEntry(ctx, e), disc.ErrValidationPQBinding, "a tampered binding")

	_, status := pqBindingFetch(t, srv, pk)
	require.Equal(t, http.StatusNotFound, status)
}

// An old visor's entry has no binding and a new visor's entry has one. Both
// register on the same discovery, and each one's entry reads back through the
// other's parser.
func TestPQBindingOldAndNewVisorsShareDiscovery(t *testing.T) {
	ctx := context.Background()
	srv, dc := pqBindingServer(t)

	oldPK, oldSK := cipher.GenerateKeyPair()
	oldEntry := disc.NewClientEntry(oldPK, 0, nil)
	require.NoError(t, oldEntry.Sign(oldSK))
	require.NoError(t, dc.PostEntry(ctx, oldEntry))
	require.NoError(t, dc.PutEntry(ctx, oldSK, oldEntry))

	newPK, newSK := cipher.GenerateKeyPair()
	newEntry := disc.NewClientEntry(newPK, 0, []cipher.PubKey{oldPK})
	newEntry.PQBinding = pqBindingForTest(t, newSK)
	require.NoError(t, newEntry.Sign(newSK))
	require.NoError(t, dc.PostEntry(ctx, newEntry))

	got, err := dc.Entry(ctx, oldPK)
	require.NoError(t, err)
	require.Nil(t, got.PQBinding)
	require.NoError(t, got.VerifySignature())

	got, err = dc.Entry(ctx, newPK)
	require.NoError(t, err)
	require.NotNil(t, got.PQBinding)
	require.NoError(t, got.VerifySignature())
	require.NoError(t, got.PQBindingCheck())

	// An old parser reads the new entry: it ignores pq_binding and the
	// signature still verifies over the fields it knows.
	resp, err := srv.Client().Get(srv.URL + "/dmsg-discovery/entry/" + newPK.Hex())
	require.NoError(t, err)
	defer resp.Body.Close() //nolint:errcheck
	var old struct {
		Version    string        `json:"version"`
		Sequence   uint64        `json:"sequence"`
		Timestamp  int64         `json:"timestamp"`
		Static     cipher.PubKey `json:"static"`
		Client     *disc.Client  `json:"client,omitempty"`
		ClientType string        `json:"client_type,omitempty"`
		Server     *disc.Server  `json:"server,omitempty"`
		Signature  string        `json:"signature,omitempty"`
		Protocol   string        `json:"protocol,omitempty"`
	}
	require.NoError(t, stdjson.NewDecoder(resp.Body).Decode(&old))
	asNew := disc.Entry{Version: old.Version, Sequence: old.Sequence, Timestamp: old.Timestamp, Static: old.Static,
		Client: old.Client, ClientType: old.ClientType, Server: old.Server, Signature: old.Signature, Protocol: old.Protocol}
	require.NoError(t, asNew.VerifySignature())
}

func TestPQBindingIngestDropsConflict(t *testing.T) {
	ctx := context.Background()
	db := store.NewMock()
	a := New(nil, db, metrics.NewEmpty(), true, false, true, "", "", 0)
	pk, sk := cipher.GenerateKeyPair()

	first := pqBindingForTest(t, sk)
	e0 := signedClientEntryAtSeq(t, pk, sk, 0)
	e0.PQBinding = first
	a.IngestEntryFromCXO(ctx, e0, pk)
	got, err := db.Entry(ctx, pk)
	require.NoError(t, err)
	require.True(t, got.PQBinding.SameContent(first))

	e1 := signedClientEntryAtSeq(t, pk, sk, 1)
	e1.PQBinding = pqBindingForTest(t, sk)
	a.IngestEntryFromCXO(ctx, e1, pk)
	got, err = db.Entry(ctx, pk)
	require.NoError(t, err)
	require.Equal(t, uint64(1), got.Sequence, "the entry is kept")
	require.Nil(t, got.PQBinding, "the conflicting binding is dropped")

	stored, err := db.PQBinding(ctx, pk)
	require.NoError(t, err)
	var kept pqbinding.Binding
	require.NoError(t, stdjson.Unmarshal(stored, &kept))
	require.True(t, kept.SameContent(first))
}
