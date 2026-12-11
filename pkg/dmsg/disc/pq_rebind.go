// Package disc pkg/dmsg/disc/pq_rebind.go c1-net-dmsg
//
// Rebinding a key's pq binding through its recovery key, and reading its chain
// (docs/design/pq-identity.md §5).
package disc

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/pqbinding"
)

// PQRebindRecord is one entry of a key's rebind history: the binding that was
// replaced and the rebind that replaced it, so the chain can be checked again.
type PQRebindRecord struct {
	At       int64              `json:"at"`
	Replaced *pqbinding.Binding `json:"replaced"`
	Rebind   *pqbinding.Rebind  `json:"rebind"`
}

// PQRebinder sends a rebind to a dmsg discovery.
type PQRebinder interface {
	PQRebind(ctx context.Context, rebind *pqbinding.Rebind) error
}

// PQRebind posts rebind to the discovery. A refusal comes back as the
// pqbinding error the discovery named.
func (c *httpClient) PQRebind(ctx context.Context, rebind *pqbinding.Rebind) error {
	if rebind.Binding == nil {
		return ErrBadInput
	}
	endpoint := fmt.Sprintf("%s/dmsg-discovery/pq-binding/%s/rebind", c.address, rebind.Binding.PK.Hex())
	body, err := json.Marshal(rebind)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close() //nolint:errcheck
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode == http.StatusOK {
		return nil
	}
	var msg HTTPMessage
	if err := json.Unmarshal(raw, &msg); err != nil {
		return fmt.Errorf("pq rebind: discovery answered %d", resp.StatusCode)
	}
	return errFromString(msg.Message)
}

// PQChainOf builds a key's chain from the binding a discovery holds now and
// its rebind history, oldest first. The first record's replaced binding is the
// inception binding.
func PQChainOf(current *pqbinding.Binding, records []PQRebindRecord) *pqbinding.Chain {
	if len(records) == 0 {
		return &pqbinding.Chain{Inception: current, Rebinds: []*pqbinding.Rebind{}}
	}
	c := &pqbinding.Chain{Inception: records[0].Replaced, Rebinds: make([]*pqbinding.Rebind, 0, len(records))}
	for _, rec := range records {
		c.Rebinds = append(c.Rebinds, rec.Rebind)
	}
	return c
}

// PQChainReader reads a key's chain from a dmsg discovery.
type PQChainReader interface {
	PQChain(ctx context.Context, pk cipher.PubKey) (*pqbinding.Chain, error)
}

// PQChain fetches pk's chain: its inception binding and every rebind since. It
// returns ErrKeyNotFound when the discovery holds no binding for pk. The chain
// is not verified.
func (c *httpClient) PQChain(ctx context.Context, pk cipher.PubKey) (*pqbinding.Chain, error) {
	endpoint := fmt.Sprintf("%s/dmsg-discovery/pq-binding/%s/chain", c.address, pk.Hex())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close() //nolint:errcheck
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		var msg HTTPMessage
		if err := json.Unmarshal(raw, &msg); err != nil || msg.Message == "" {
			return nil, fmt.Errorf("pq chain: discovery answered %d", resp.StatusCode)
		}
		return nil, errFromString(msg.Message)
	}
	var chain pqbinding.Chain
	if err := json.Unmarshal(raw, &chain); err != nil {
		return nil, err
	}
	if chain.Inception == nil {
		return nil, pqbinding.ErrChainEmpty
	}
	return &chain, nil
}
