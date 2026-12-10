package pqbinding

import (
	"crypto/mldsa"
	"crypto/mlkem"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
)

func bindingForTest(t *testing.T) (*Binding, cipher.SecKey) {
	t.Helper()
	_, sk := cipher.GenerateKeyPair()
	kem, err := mlkem.GenerateKey768()
	require.NoError(t, err)
	dsa, err := mldsa.GenerateKey(mldsa.MLDSA65())
	require.NoError(t, err)
	recovery, err := mldsa.GenerateKey(mldsa.MLDSA65())
	require.NoError(t, err)
	b, err := New(sk, kem.EncapsulationKey().Bytes(), dsa.PublicKey().Bytes(),
		RecoveryDigestOf(recovery.PublicKey().Bytes()), time.Unix(1765000000, 0))
	require.NoError(t, err)
	return b, sk
}

func TestBindingRoundTrip(t *testing.T) {
	b, sk := bindingForTest(t)
	require.NoError(t, b.Verify())
	pk, err := sk.PubKey()
	require.NoError(t, err)
	require.Equal(t, pk, b.PK)

	raw, err := json.Marshal(b)
	require.NoError(t, err)
	var got Binding
	require.NoError(t, json.Unmarshal(raw, &got))
	require.NoError(t, got.Verify())
	require.True(t, got.SameContent(b))
	require.Equal(t, b.ID(), got.ID())
	require.Len(t, got.ID().DNSLabel(), 52)
	require.Len(t, got.ID().Hex(), 64)
}

func TestBindingTamperedIsRejected(t *testing.T) {
	cases := map[string]func(b *Binding){
		"mlkem key":       func(b *Binding) { b.MLKEMKey[10] ^= 1 },
		"mldsa key":       func(b *Binding) { b.MLDSAKey[0] ^= 1 },
		"recovery digest": func(b *Binding) { b.RecoveryDigest[0] ^= 1 },
		"timestamp":       func(b *Binding) { b.Timestamp++ },
		"public key": func(b *Binding) {
			other, _ := cipher.GenerateKeyPair()
			b.PK = other
		},
	}
	for name, tamper := range cases {
		t.Run(name, func(t *testing.T) {
			b, _ := bindingForTest(t)
			tamper(b)
			require.ErrorIs(t, b.Verify(), ErrSignature)
		})
	}

	b, _ := bindingForTest(t)
	b.Label = "skywire-pq-binding-v0"
	require.ErrorIs(t, b.Verify(), ErrLabel)

	b, _ = bindingForTest(t)
	b.MLDSAKey = b.MLDSAKey[:100]
	require.ErrorIs(t, b.Verify(), ErrKeySize)
}

func TestBindingIDChangesWithEveryKey(t *testing.T) {
	a, _ := bindingForTest(t)
	b, _ := bindingForTest(t)
	require.NotEqual(t, a.ID(), b.ID())

	c := *a
	c.MLDSAKey = b.MLDSAKey
	require.NotEqual(t, a.ID(), c.ID())

	// The recovery digest and timestamp are not part of the ID.
	d := *a
	d.Timestamp++
	d.RecoveryDigest = b.RecoveryDigest
	require.Equal(t, a.ID(), d.ID())
	require.False(t, a.SameContent(&d))
}

func TestBindingNewRefusesBadKeys(t *testing.T) {
	_, sk := cipher.GenerateKeyPair()
	_, err := New(sk, make([]byte, 10), make([]byte, MLDSAKeySize), Digest{}, time.Now())
	require.True(t, errors.Is(err, ErrKeySize))
}
