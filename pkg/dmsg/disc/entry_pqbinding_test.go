package disc

import (
	"crypto/mldsa"
	"crypto/mlkem"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/pqbinding"
)

// entryBeforePQ is Entry as parsers before the pq_binding field decode it.
type entryBeforePQ struct {
	Version    string        `json:"version"`
	Sequence   uint64        `json:"sequence"`
	Timestamp  int64         `json:"timestamp"`
	Static     cipher.PubKey `json:"static"`
	Client     *Client       `json:"client,omitempty"`
	ClientType string        `json:"client_type,omitempty"`
	Server     *Server       `json:"server,omitempty"`
	Signature  string        `json:"signature,omitempty"`
	Protocol   string        `json:"protocol,omitempty"`
}

// verifyAsBeforePQ checks the signature the way an older discovery does:
// decode into its struct, then re-encode without the signature.
func verifyAsBeforePQ(t *testing.T, wire []byte) {
	t.Helper()
	var old entryBeforePQ
	require.NoError(t, json.Unmarshal(wire, &old))
	sig := cipher.Sig{}
	require.NoError(t, sig.UnmarshalText([]byte(old.Signature)))
	old.Signature = ""
	payload, err := signedPayload(old)
	require.NoError(t, err)
	require.NoError(t, cipher.VerifyPubKeySignedPayload(old.Static, sig, payload))
}

func pqBindingForTest(t *testing.T, sk cipher.SecKey) *pqbinding.Binding {
	t.Helper()
	kem, err := mlkem.GenerateKey768()
	require.NoError(t, err)
	dsa, err := mldsa.GenerateKey(mldsa.MLDSA65())
	require.NoError(t, err)
	b, err := pqbinding.New(sk, dsa, kem.EncapsulationKey().Bytes(), pqbinding.RecoveryCommitment{Algorithm: pqbinding.RecoveryAlgorithmSLHDSASHA2192s, Digest: pqbinding.Digest{1}})
	require.NoError(t, err)
	return b
}

func TestEntryPQBindingOldParserStillVerifies(t *testing.T) {
	pk, sk := cipher.GenerateKeyPair()
	e := NewClientEntry(pk, 3, nil)
	e.ClientType = "visor"
	e.PQBinding = pqBindingForTest(t, sk)
	require.NoError(t, e.Sign(sk))

	wire, err := json.Marshal(e)
	require.NoError(t, err)
	require.Contains(t, string(wire), `"pq_binding"`)

	verifyAsBeforePQ(t, wire)

	var got Entry
	require.NoError(t, json.Unmarshal(wire, &got))
	require.NoError(t, got.VerifySignature())
	require.NoError(t, got.PQBindingCheck())
	require.True(t, got.PQBinding.SameContent(e.PQBinding))

	// Stripping the binding, as an older discovery does when it re-stores the
	// entry, leaves the entry signature valid.
	got.PQBinding = nil
	require.NoError(t, got.VerifySignature())
}

func TestEntryBeforePQStillParses(t *testing.T) {
	pk, sk := cipher.GenerateKeyPair()
	old := entryBeforePQ{Version: "0.0.1", Sequence: 1, Timestamp: time.Now().UnixNano(), Static: pk,
		Client: &Client{DelegatedServers: []cipher.PubKey{}}, ClientType: "visor"}
	payload, err := signedPayload(old)
	require.NoError(t, err)
	sig, err := cipher.SignPayload(payload, sk)
	require.NoError(t, err)
	old.Signature = sig.Hex()
	wire, err := json.Marshal(old)
	require.NoError(t, err)

	var e Entry
	require.NoError(t, json.Unmarshal(wire, &e))
	require.Nil(t, e.PQBinding)
	require.NoError(t, e.Validate(false))
	require.NoError(t, e.VerifySignature())
	require.NoError(t, e.PQBindingCheck())
}

func TestEntryPQBindingCheckRejects(t *testing.T) {
	pk, sk := cipher.GenerateKeyPair()
	e := NewClientEntry(pk, 0, nil)

	e.PQBinding = pqBindingForTest(t, sk)
	e.PQBinding.RecoveryDigest[0] ^= 1
	require.ErrorIs(t, e.PQBindingCheck(), ErrValidationPQBinding)

	e.PQBinding = pqBindingForTest(t, sk)
	e.PQBinding.MLDSASignature = nil
	require.ErrorIs(t, e.PQBindingCheck(), ErrValidationPQBinding, "a binding without its ML-DSA self-signature")

	_, otherSK := cipher.GenerateKeyPair()
	e.PQBinding = pqBindingForTest(t, otherSK)
	require.ErrorIs(t, e.PQBindingCheck(), ErrValidationPQBinding, "a valid binding for another key")
}
