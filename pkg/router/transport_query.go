// Package router pkg/router/transport_query.go c2-net-routing
//
// RSN-signed transport-list query, so a 2-hop route needs only the source's and the
// destination's transports, not TPD. The destination checks the RSN as the cascade does.
package router

import (
	"encoding/binary"
	"encoding/json"
	"errors"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/transport"
)

var (
	// ErrTransportQueryUntrustedRSN is returned when the query's RSN is not on the responder's
	// trusted list.
	ErrTransportQueryUntrustedRSN = errors.New("transport-query: RSN public key not trusted")
	// ErrTransportQuerySigInvalid is returned when the RSN signature does not
	// verify against the responding visor's own PK.
	ErrTransportQuerySigInvalid = errors.New("transport-query: RSN signature verification failed")
	// ErrTransportQueryWrongTarget is returned when the query's TargetPK is not the responder's
	// own PK.
	ErrTransportQueryWrongTarget = errors.New("transport-query: target PK mismatch")
)

// TransportQuery is an RSN-signed capability for requester S to learn D's transport list.
// The signature binds one destination and requester, so it cannot be reused.
type TransportQuery struct {
	RSNPK       cipher.PubKey `json:"rsn_pk"`       // RSN that authorized this query
	TargetPK    cipher.PubKey `json:"target_pk"`    // destination D whose transports are requested
	RequesterPK cipher.PubKey `json:"requester_pk"` // source S making the request
	Nonce       uint64        `json:"nonce"`        // anti-replay, unique per query
	RSNSig      cipher.Sig    `json:"rsn_sig"`      // RSN signature over SignablePayload
}

// SignablePayload returns the signed bytes (RSN, target and requester PKs, nonce), laid out
// like CascadeSetup.SignablePayload.
func (q *TransportQuery) SignablePayload() []byte {
	// RSNPK(33) + TargetPK(33) + RequesterPK(33) + Nonce(8)
	buf := make([]byte, 33+33+33+8)
	off := 0
	copy(buf[off:], q.RSNPK[:])
	off += 33
	copy(buf[off:], q.TargetPK[:])
	off += 33
	copy(buf[off:], q.RequesterPK[:])
	off += 33
	binary.BigEndian.PutUint64(buf[off:], q.Nonce)
	return buf
}

// Sign signs the query with the RSN's secret key. Reuses the cascade signing
// primitive: SHA256 of the signable payload, signed by the RSN.
func (q *TransportQuery) Sign(rsnSK cipher.SecKey) error {
	hash := cipher.SumSHA256(q.SignablePayload())
	sig, err := cipher.SignPayload(hash[:], rsnSK)
	if err != nil {
		return err
	}
	q.RSNSig = sig
	return nil
}

// Verify checks that TargetPK is us, the RSN is trusted and the signature verifies, as in
// CascadeHandler.handleSetup.
func (q *TransportQuery) Verify(localPK cipher.PubKey, trustedRSNs map[cipher.PubKey]struct{}) error {
	if q.TargetPK != localPK {
		return ErrTransportQueryWrongTarget
	}
	if _, ok := trustedRSNs[q.RSNPK]; !ok {
		return ErrTransportQueryUntrustedRSN
	}
	hash := cipher.SumSHA256(q.SignablePayload())
	if err := cipher.VerifyPubKeySignedPayload(q.RSNPK, q.RSNSig, hash[:]); err != nil {
		return ErrTransportQuerySigInvalid
	}
	return nil
}

// Marshal serializes the query as JSON.
func (q *TransportQuery) Marshal() ([]byte, error) { return json.Marshal(q) }

// UnmarshalTransportQuery deserializes a query from JSON.
func UnmarshalTransportQuery(data []byte) (*TransportQuery, error) {
	q := &TransportQuery{}
	if err := json.Unmarshal(data, q); err != nil {
		return nil, err
	}
	return q, nil
}

// TransportQueryResponse is D's own transport list in compact form. The requester rebuilds
// entries with transport.EntryFromCompact(TargetPK, entry).
type TransportQueryResponse struct {
	TargetPK cipher.PubKey            `json:"target_pk"`
	Entries  []transport.CompactEntry `json:"entries"`
}

// Marshal serializes the response as JSON.
func (r *TransportQueryResponse) Marshal() ([]byte, error) { return json.Marshal(r) }

// UnmarshalTransportQueryResponse deserializes a response from JSON.
func UnmarshalTransportQueryResponse(data []byte) (*TransportQueryResponse, error) {
	r := &TransportQueryResponse{}
	if err := json.Unmarshal(data, r); err != nil {
		return nil, err
	}
	return r, nil
}

// BuildTransportQueryResponse verifies the query and returns D's live transports in compact
// form, excluding closed, black-holed and LabelSetup ones.
func BuildTransportQueryResponse(
	q *TransportQuery,
	localPK cipher.PubKey,
	trustedRSNs map[cipher.PubKey]struct{},
	tm *transport.Manager,
) (*TransportQueryResponse, error) {
	if err := q.Verify(localPK, trustedRSNs); err != nil {
		return nil, err
	}
	resp := &TransportQueryResponse{TargetPK: localPK}
	if tm == nil {
		return resp, nil
	}
	tm.WalkTransports(func(tp *transport.ManagedTransport) bool {
		if tp == nil || tp.Closed() {
			return true
		}
		if tp.Entry.Label == transport.LabelSetup {
			return true
		}
		resp.Entries = append(resp.Entries, tp.Entry.ToCompact(localPK))
		return true
	})
	return resp, nil
}
