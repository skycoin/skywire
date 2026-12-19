// Package transport pkg/transport/handshake.go c2-net-transport
package transport

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/transport/network"
)

type hsResponse byte

const (
	responseFailure hsResponse = iota
	responseOK
	responseSignatureErr
	responseInvalidEntry
)

func makeEntryFromTransport(transport network.Transport, label Label) Entry {
	aPK, bPK := transport.LocalPK(), transport.RemotePK()
	return MakeEntry(aPK, bPK, transport.Network(), label)
}

func compareEntries(expected, received *Entry) error {
	if expected.ID != received.ID {
		return errors.New("received entry's 'tp_id' is not of expected")
	}

	if expected.Edges != received.Edges {
		return errors.New("received entry's 'edges' is not of expected")
	}

	if expected.Type != received.Type {
		return errors.New("received entry's 'type' is not of expected")
	}

	return nil
}

func receiveAndVerifyEntry(r io.Reader, expected *Entry, remotePK cipher.PubKey) (*SignedEntry, error) {
	var recvSE SignedEntry

	if err := json.NewDecoder(r).Decode(&recvSE); err != nil {
		return nil, fmt.Errorf("failed to read entry: %w", err)
	}

	if recvSE.Entry == nil {
		return nil, fmt.Errorf("failed to read entry: entry part of singed entry is empty")
	}

	if err := compareEntries(expected, recvSE.Entry); err != nil {
		return nil, err
	}

	sig, err := recvSE.Signature(remotePK)
	if err != nil {
		return nil, fmt.Errorf("invalid remote signature: %w", err)
	}

	if err := cipher.VerifyPubKeySignedPayload(remotePK, sig, recvSE.Entry.ToBinary()); err != nil {
		return nil, err
	}

	return &recvSE, nil
}

// SettlementHS represents a settlement handshake.
// This is the handshake responsible for registering a transport to transport discovery.
// It returns the label from the remote entry (useful for the responder to adopt the initiator's label).
type SettlementHS func(ctx context.Context, dc DiscoveryClient, transport network.Transport, sk cipher.SecKey) (Label, error)

// Do performs the settlement handshake.
func (hs SettlementHS) Do(ctx context.Context, dc DiscoveryClient, transport network.Transport, sk cipher.SecKey) (Label, error) {
	// Carry the result over a buffered channel rather than shared named
	// return vars: on the ctx.Done() path this function returns while the
	// hs goroutine may still be writing its result, so writing both to the
	// same named returns would be a data race.
	type result struct {
		label Label
		err   error
	}
	resCh := make(chan result, 1)
	go func() {
		label, err := hs(ctx, dc, transport, sk)
		resCh <- result{label, err}
	}()
	select {
	case r := <-resCh:
		return r.label, r.err
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

// MakeSettlementHS creates a settlement handshake.
// `init` determines whether the local side is initiating or responding.
// `label` is the transport label to include in the entry (propagated to the remote end).
// The handshake logic only REGISTERS the transport, and does not update the status of the transport.
func MakeSettlementHS(init bool, log *logging.Logger, label Label) SettlementHS {
	if !init {
		return makeSettlementRespHS(nil)
	}

	// initiating logic.
	initHS := func(_ context.Context, _ DiscoveryClient, transport network.Transport, sk cipher.SecKey) (Label, error) {
		entry := makeEntryFromTransport(transport, label)

		// create signed entry and send it to responding visor.
		se, err := NewSignedEntry(&entry, transport.LocalPK(), sk)
		if err != nil {
			return "", fmt.Errorf("failed to sign entry: %w", err)
		}
		if err := json.NewEncoder(transport).Encode(se); err != nil {
			return "", fmt.Errorf("failed to write entry: %w", err)
		}

		// await okay signal.
		accepted := make([]byte, 1)
		if _, err := io.ReadFull(transport, accepted); err != nil {
			return "", fmt.Errorf("failed to read response: %w", err)
		}
		switch hsResponse(accepted[0]) {
		case responseOK:
			return label, nil
		case responseFailure:
			return "", fmt.Errorf("transport settlement rejected by remote")
		case responseInvalidEntry:
			return "", fmt.Errorf("invalid entry")
		case responseSignatureErr:
			return "", fmt.Errorf("signature error")
		default:
			return "", fmt.Errorf("invalid remote response")
		}
	}

	return initHS
}

// makeSettlementRespHS is the responding side of the settlement handshake. A
// non-nil gate can refuse the transport once the dialer's label is known.
func makeSettlementRespHS(gate InboundGate) SettlementHS {
	// NOTE: Registration with TPD is NOT done here. The transport manager's
	// periodic re-registration loop handles batch registration of all transports,
	// which avoids per-transport HTTP calls that hit TPD rate limits on public visors.
	return func(ctx context.Context, _ DiscoveryClient, transport network.Transport, sk cipher.SecKey) (Label, error) {
		// Use LabelUser for local comparison entry; compareEntries does not check label,
		// so this is backward-compatible with older visors that always send LabelUser.
		entry := makeEntryFromTransport(transport, LabelUser)

		// receive, verify and sign entry.
		recvSE, err := receiveAndVerifyEntry(transport, &entry, transport.RemotePK())
		if err != nil {
			writeHsResponse(transport, responseInvalidEntry) //nolint:errcheck, gosec
			return "", err
		}

		if gate != nil && !gate(transport.RemotePK(), transport.Network(), recvSE.Entry.Label) {
			writeHsResponse(transport, responseFailure) //nolint:errcheck, gosec
			return "", ErrInboundRefused
		}

		if err := recvSE.Sign(transport.LocalPK(), sk); err != nil {
			writeHsResponse(transport, responseSignatureErr) //nolint:errcheck, gosec
			return "", fmt.Errorf("failed to sign received entry: %w", err)
		}

		// Adopt the received entry (including the initiator's label).
		entry = *recvSE.Entry
		receivedLabel := entry.Label

		return receivedLabel, writeHsResponse(transport, responseOK)
	}
}

func writeHsResponse(w io.Writer, response hsResponse) error {
	if _, err := w.Write([]byte{byte(response)}); err != nil {
		return fmt.Errorf("failed to accept transport settlement: write failed: %w", err)
	}
	return nil
}
