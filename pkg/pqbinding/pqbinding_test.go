package pqbinding

import (
	"bytes"
	"crypto/mldsa"
	"crypto/mlkem"
	"encoding/json"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
)

type keysForTest struct {
	sk       cipher.SecKey
	kem      *mlkem.DecapsulationKey768
	dsa      *mldsa.PrivateKey
	recovery *RecoveryKey
}

func newKeysForTest(t *testing.T, sk cipher.SecKey) keysForTest {
	t.Helper()
	kem, err := mlkem.GenerateKey768()
	require.NoError(t, err)
	dsa, err := mldsa.GenerateKey(mldsa.MLDSA65())
	require.NoError(t, err)
	recovery := recoveryKeyForTest(t)
	return keysForTest{sk: sk, kem: kem, dsa: dsa, recovery: recovery}
}

func (k keysForTest) binding(t *testing.T) *Binding {
	t.Helper()
	b, err := New(k.sk, k.dsa, k.kem.EncapsulationKey().Bytes(), k.recovery.Commitment())
	require.NoError(t, err)
	return b
}

func bindingForTest(t *testing.T) (*Binding, cipher.SecKey) {
	t.Helper()
	_, sk := cipher.GenerateKeyPair()
	return newKeysForTest(t, sk).binding(t), sk
}

func TestBindingRoundTrip(t *testing.T) {
	b, sk := bindingForTest(t)
	require.NoError(t, b.Verify())
	pk, err := sk.PubKey()
	require.NoError(t, err)
	require.Equal(t, pk, b.PK)
	require.Len(t, b.MLDSASignature, MLDSASignatureSize)

	raw, err := json.Marshal(b)
	require.NoError(t, err)
	var got Binding
	require.NoError(t, json.Unmarshal(raw, &got))
	require.NoError(t, got.Verify())
	require.True(t, got.SameContent(b))
	require.Equal(t, b.ID(), got.ID())
	require.Equal(t, b.ContentHash(), got.ContentHash())
	require.Len(t, got.ID().DNSLabel(), 52)
	require.Len(t, got.ID().Hex(), 64)
}

// The same keys always give the same content, and the ML-DSA signature is
// deterministic too.
func TestBindingDeterministic(t *testing.T) {
	_, sk := cipher.GenerateKeyPair()
	k := newKeysForTest(t, sk)
	a, b := k.binding(t), k.binding(t)
	require.True(t, a.SameContent(b))
	require.Equal(t, a.ContentHash(), b.ContentHash())
	require.Equal(t, a.MLDSASignature, b.MLDSASignature)
}

func TestBindingTamperedIsRejected(t *testing.T) {
	cases := map[string]func(b *Binding){
		"mlkem key":       func(b *Binding) { b.MLKEMKey[10] ^= 1 },
		"recovery digest": func(b *Binding) { b.RecoveryDigest[0] ^= 1 },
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
	b.Label = "skywire-pq-binding-v1"
	require.ErrorIs(t, b.Verify(), ErrLabel)

	b, _ = bindingForTest(t)
	b.MLDSAKey = b.MLDSAKey[:100]
	require.ErrorIs(t, b.Verify(), ErrKeySize)
}

// Proof of possession: a binding must carry a signature by the ML-DSA key it
// binds. Binding someone else's ML-DSA key, re-signed by the secp256k1 key
// alone, is refused.
func TestBindingMLDSASignatureRequired(t *testing.T) {
	b, sk := bindingForTest(t)
	b.MLDSASignature = nil
	require.ErrorIs(t, b.Verify(), ErrMLDSASignature)

	b, _ = bindingForTest(t)
	b.MLDSASignature[5] ^= 1
	require.ErrorIs(t, b.Verify(), ErrMLDSASignature)

	// Bind a victim's ML-DSA public key with a valid secp256k1 signature and an
	// ML-DSA signature made by a key the attacker does own.
	victim, _ := bindingForTest(t)
	attacker := newKeysForTest(t, sk)
	pk, err := sk.PubKey()
	require.NoError(t, err)
	forged := Unsigned(pk, attacker.kem.EncapsulationKey().Bytes(), victim.MLDSAKey, RecoveryCommitment{Algorithm: RecoveryAlgorithmSLHDSASHA2192s, Digest: Digest{1}})
	content := forged.signedBytes()
	forged.Signature, err = cipher.SignPayload(content, sk)
	require.NoError(t, err)
	forged.MLDSASignature, err = attacker.dsa.Sign(nil, content, &mldsa.Options{Context: Label})
	require.NoError(t, err)
	require.ErrorIs(t, forged.Verify(), ErrMLDSASignature)
}

func TestBindingIDChangesWithEveryKey(t *testing.T) {
	a, _ := bindingForTest(t)
	b, _ := bindingForTest(t)
	require.NotEqual(t, a.ID(), b.ID())

	c := *a
	c.MLDSAKey = b.MLDSAKey
	require.NotEqual(t, a.ID(), c.ID())

	// The ID covers the recovery commitment too, as a KERI identifier covers
	// the digest of its next key.
	d := *a
	d.RecoveryDigest = b.RecoveryDigest
	require.NotEqual(t, a.ID(), d.ID())
	require.False(t, a.SameContent(&d))
	require.NotEqual(t, a.ContentHash(), d.ContentHash())

	e := *a
	e.RecoveryAlgorithm = RecoveryAlgorithmMLDSA65
	require.NotEqual(t, a.ID(), e.ID())
	require.ErrorIs(t, e.Verify(), ErrRecoveryAlgorithm)
}

// A binding committing to the retired ML-DSA recovery algorithm is refused,
// even when both of its signatures hold.
func TestBindingMLDSARecoveryAlgorithmRefused(t *testing.T) {
	_, sk := cipher.GenerateKeyPair()
	k := newKeysForTest(t, sk)
	_, err := New(sk, k.dsa, k.kem.EncapsulationKey().Bytes(),
		RecoveryCommitment{Algorithm: RecoveryAlgorithmMLDSA65, Digest: Digest{1}})
	require.ErrorIs(t, err, ErrRecoveryAlgorithm)
}

func TestBindingNewRefusesBadKeys(t *testing.T) {
	_, sk := cipher.GenerateKeyPair()
	dsa, err := mldsa.GenerateKey(mldsa.MLDSA65())
	require.NoError(t, err)
	_, err = New(sk, dsa, make([]byte, 10), RecoveryCommitment{Algorithm: RecoveryAlgorithmSLHDSASHA2192s})
	require.ErrorIs(t, err, ErrKeySize)
}

// rebindShared is one signed rebind shared by the tests, since an SLH-DSA
// signature takes seconds. rebindForTest hands out copies.
var rebindShared struct {
	once    sync.Once
	current *Binding
	k, next keysForTest
	r       *Rebind
	err     error
}

func rebindForTest(t *testing.T) (current *Binding, k keysForTest, next keysForTest, r *Rebind) {
	t.Helper()
	s := &rebindShared
	s.once.Do(func() {
		_, sk := cipher.GenerateKeyPair()
		s.k = newKeysForTest(t, sk)
		s.current = s.k.binding(t)
		s.next = newKeysForTest(t, sk)
		s.r, s.err = RebindSign(s.k.recovery, s.current, s.next.binding(t))
	})
	require.NoError(t, s.err)
	r = &Rebind{}
	*r = *s.r
	b := *s.r.Binding
	b.MLDSASignature = bytes.Clone(b.MLDSASignature)
	r.Binding = &b
	r.RecoverySignature = bytes.Clone(s.r.RecoverySignature)
	return s.current, s.k, s.next, r
}

func TestRebindAccepted(t *testing.T) {
	t.Parallel()
	current, _, _, r := rebindForTest(t)
	require.NoError(t, r.Verify(current))

	raw, err := json.Marshal(r)
	require.NoError(t, err)
	var got Rebind
	require.NoError(t, json.Unmarshal(raw, &got))
	require.NoError(t, got.Verify(current))
}

// The recovery key signs content only, so a rebind signed over an unsigned
// binding verifies once the node signs that same content.
func TestRebindSignedOverUnsignedContent(t *testing.T) {
	t.Parallel()
	_, sk := cipher.GenerateKeyPair()
	k := newKeysForTest(t, sk)
	current := k.binding(t)
	next := newKeysForTest(t, sk)
	signed := next.binding(t)
	unsigned := Unsigned(signed.PK, signed.MLKEMKey, signed.MLDSAKey, signed.Recovery())
	r, err := RebindSign(k.recovery, current, unsigned)
	require.NoError(t, err)
	r.Binding = signed
	require.NoError(t, r.Verify(current))
}

func TestRebindRefused(t *testing.T) {
	t.Parallel()
	t.Run("replay against the new binding", func(t *testing.T) {
		t.Parallel()
		current, _, _, r := rebindForTest(t)
		require.NoError(t, r.Verify(current))
		require.ErrorIs(t, r.Verify(r.Binding), ErrRebindStale)
	})
	t.Run("wrong recovery key", func(t *testing.T) {
		t.Parallel()
		current, _, next, _ := rebindForTest(t)
		r, err := RebindSign(recoveryKeyForTest(t), current, next.binding(t))
		require.NoError(t, err)
		require.ErrorIs(t, r.Verify(current), ErrRebindRecoveryKey)
	})
	t.Run("ML-DSA recovery signature", func(t *testing.T) {
		t.Parallel()
		// A v2 style rebind: an ML-DSA-65 recovery key whose digest the
		// binding does commit to, but under the SLH-DSA algorithm byte.
		_, sk := cipher.GenerateKeyPair()
		k := newKeysForTest(t, sk)
		mldsaRecovery, err := mldsa.GenerateKey(mldsa.MLDSA65())
		require.NoError(t, err)
		current, err := New(sk, k.dsa, k.kem.EncapsulationKey().Bytes(), RecoveryCommitment{
			Algorithm: RecoveryAlgorithmSLHDSASHA2192s,
			Digest:    RecoveryDigestOf(RecoveryAlgorithmMLDSA65, mldsaRecovery.PublicKey().Bytes()),
		})
		require.NoError(t, err)
		next := newKeysForTest(t, sk).binding(t)
		replaced := current.ContentHash()
		sig, err := mldsaRecovery.SignDeterministic(RebindMessage(replaced, next), &mldsa.Options{Context: RebindLabel})
		require.NoError(t, err)
		r := &Rebind{
			Binding:           next,
			Replaced:          replaced,
			RecoveryAlgorithm: RecoveryAlgorithmMLDSA65,
			RecoveryKey:       mldsaRecovery.PublicKey().Bytes(),
			RecoverySignature: sig,
		}
		require.ErrorIs(t, r.Verify(current), ErrRebindRecoveryAlgorithm)

		// Claiming the SLH-DSA byte for the ML-DSA key fails on the digest.
		r.RecoveryAlgorithm = RecoveryAlgorithmSLHDSASHA2192s
		require.ErrorIs(t, r.Verify(current), ErrRebindRecoveryKey)
	})
	t.Run("recovery signature over other content", func(t *testing.T) {
		t.Parallel()
		current, k, next, r := rebindForTest(t)
		other := newKeysForTest(t, next.sk).binding(t)
		r2, err := RebindSign(k.recovery, current, other)
		require.NoError(t, err)
		r.RecoverySignature = r2.RecoverySignature
		require.ErrorIs(t, r.Verify(current), ErrRebindSignature)
	})
	t.Run("recovery key reused", func(t *testing.T) {
		t.Parallel()
		current, k, next, _ := rebindForTest(t)
		reused, err := New(next.sk, next.dsa, next.kem.EncapsulationKey().Bytes(), current.Recovery())
		require.NoError(t, err)
		r, err := RebindSign(k.recovery, current, reused)
		require.NoError(t, err)
		require.ErrorIs(t, r.Verify(current), ErrRebindRecoveryReused)
	})
	t.Run("new binding for another key", func(t *testing.T) {
		t.Parallel()
		current, k, _, _ := rebindForTest(t)
		other, _ := bindingForTest(t)
		r, err := RebindSign(k.recovery, current, other)
		require.NoError(t, err)
		require.ErrorIs(t, r.Verify(current), ErrRebindPK)
	})
	t.Run("new binding without its self-signature", func(t *testing.T) {
		t.Parallel()
		current, _, _, r := rebindForTest(t)
		r.Binding.MLDSASignature = bytes.Clone(r.Binding.MLDSASignature[:10])
		require.ErrorIs(t, r.Verify(current), ErrMLDSASignature)
	})
}
