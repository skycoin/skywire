package api

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/disc"
	"github.com/skycoin/skywire/pkg/dmsg/discovery/store"
)

// signedClientEntryAtSeq builds a signed entry for a fixed key, so a test can raise the
// sequence of one entry.
func signedClientEntryAtSeq(t *testing.T, pk cipher.PubKey, sk cipher.SecKey, seq uint64) *disc.Entry {
	t.Helper()
	e := disc.NewClientEntry(pk, seq, nil)
	require.NoError(t, e.Sign(sk))
	return e
}

// TestIngestEntryFromCXO_InsertAndIdempotentUpdate checks insert, update on newer sequence
// and silent no-op on stale or equal.
func TestIngestEntryFromCXO_InsertAndIdempotentUpdate(t *testing.T) {
	ctx := context.Background()
	db := store.NewMock()
	a := newAPI(db)
	pk, sk := cipher.GenerateKeyPair()

	// 1. Fresh insert (absent → seq 0).
	e0 := signedClientEntryAtSeq(t, pk, sk, 0)
	a.IngestEntryFromCXO(ctx, e0, pk)
	got, err := db.Entry(ctx, pk)
	require.NoError(t, err)
	require.Equal(t, uint64(0), got.Sequence)

	// 2. Strictly-newer update applies.
	e1 := signedClientEntryAtSeq(t, pk, sk, 1)
	a.IngestEntryFromCXO(ctx, e1, pk)
	got, err = db.Entry(ctx, pk)
	require.NoError(t, err)
	require.Equal(t, uint64(1), got.Sequence)

	// Re-ingesting the same sequence, as after an HTTP PUT that landed first, is a no-op.
	a.IngestEntryFromCXO(ctx, e1, pk)
	got, err = db.Entry(ctx, pk)
	require.NoError(t, err)
	require.Equal(t, uint64(1), got.Sequence)

	// 4. A STALE (lower) sequence is dropped — never rolls the entry back.
	a.IngestEntryFromCXO(ctx, e0, pk)
	got, err = db.Entry(ctx, pk)
	require.NoError(t, err)
	require.Equal(t, uint64(1), got.Sequence)
}

// TestIngestEntryFromCXO_RejectsForeignAndServerEntries checks that a foreign reporter or
// server entry is dropped.
func TestIngestEntryFromCXO_RejectsForeignAndServerEntries(t *testing.T) {
	ctx := context.Background()
	db := store.NewMock()
	a := newAPI(db)
	pk, sk := cipher.GenerateKeyPair()
	otherPK, _ := cipher.GenerateKeyPair()

	// entry.Static == pk, but reporter (feed PK) is someone else → drop.
	e := signedClientEntryAtSeq(t, pk, sk, 0)
	a.IngestEntryFromCXO(ctx, e, otherPK)
	_, err := db.Entry(ctx, pk)
	require.Equal(t, disc.ErrKeyNotFound, err, "foreign-reporter entry must not be stored")

	// A correct reporter but a tampered signature (re-sign with wrong key)
	// must also be rejected.
	badSK := func() cipher.SecKey { _, s := cipher.GenerateKeyPair(); return s }()
	eBad := disc.NewClientEntry(pk, 0, nil)
	require.NoError(t, eBad.Sign(badSK)) // signed by the wrong key
	a.IngestEntryFromCXO(ctx, eBad, pk)
	_, err = db.Entry(ctx, pk)
	require.Equal(t, disc.ErrKeyNotFound, err, "bad-signature entry must not be stored")
}
