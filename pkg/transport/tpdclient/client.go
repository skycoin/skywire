// Package tpdclient pkg/transport/tpdclient/client.go c2-net-transport
package tpdclient

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"sync/atomic"

	"github.com/google/uuid"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/httpauthclient"
	"github.com/skycoin/skywire/pkg/httputil"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/transport"
)

// JSONError is the object returned to the client when there's an error.
type JSONError struct {
	Error string `json:"error"`
}

// apiClient implements Client for discovery API.
type apiClient struct {
	log    *logging.Logger
	client *httpauthclient.Client
	key    cipher.PubKey
	sec    cipher.SecKey
	// batchDeleteUnsupported is set once TPD 404s the batch delete endpoint, so later deletes go
	// straight to the sequential fallback.
	batchDeleteUnsupported atomic.Bool
}

// NewHTTP creates a client that, when keys are set, signs requests with SW-Public, SW-Nonce
// and SW-Sig headers.
func NewHTTP(addr string, key cipher.PubKey, sec cipher.SecKey, httpC *http.Client, clientPublicIP string, mLogger *logging.MasterLogger) (transport.DiscoveryClient, error) {
	client, err := httpauthclient.NewClient(context.Background(), addr, key, sec, httpC, clientPublicIP, mLogger)
	if err != nil {
		return nil, fmt.Errorf("transport discovery httpauth: %w", err)
	}
	apiClient := &apiClient{
		log:    mLogger.PackageLogger("transport-discovery"),
		client: client,
		key:    key,
		sec:    sec,
	}
	return apiClient, nil
}

// Post performs a POST request.
func (c *apiClient) Post(ctx context.Context, path string, payload any) (*http.Response, error) {
	body := bytes.NewBuffer(nil)
	if err := json.NewEncoder(body).Encode(payload); err != nil {
		return nil, err
	}

	req, err := http.NewRequest(http.MethodPost, c.client.Addr()+path, body)
	if err != nil {
		return nil, err
	}

	return c.client.Do(req.WithContext(ctx))
}

// Get performs a new GET request.
func (c *apiClient) Get(ctx context.Context, path string) (*http.Response, error) {
	req, err := http.NewRequest(http.MethodGet, c.client.Addr()+path, new(bytes.Buffer))
	if err != nil {
		return nil, err
	}

	return c.client.Do(req.WithContext(ctx))
}

// Delete performs a new DELETE request.
func (c *apiClient) Delete(ctx context.Context, path string) (*http.Response, error) {
	req, err := http.NewRequest(http.MethodDelete, c.client.Addr()+path, new(bytes.Buffer))
	if err != nil {
		return nil, err
	}

	return c.client.Do(req.WithContext(ctx))
}

// RegisterTransports registers via v2, kept for TPDs without /v3/transports/. Prefer the
// smaller RegisterTransportsV3.
func (c *apiClient) RegisterTransports(ctx context.Context, entries ...*transport.SignedEntry) error {
	if len(entries) == 0 {
		return nil
	}

	resp, err := c.Post(ctx, "/transports/", entries)
	if err != nil {
		return err
	}

	defer func() {
		if err := resp.Body.Close(); err != nil {
			c.log.WithError(err).Warn("Failed to close HTTP response body")
		}
	}()

	return httputil.ErrorFromResp(resp)
}

// RegisterTransportsV3 registers unsigned entries under the request SW-Sig, with
// SW-Visor-Version. It falls back to v2 only on 404.
func (c *apiClient) RegisterTransportsV3(ctx context.Context, version string, entries ...*transport.Entry) error {
	if len(entries) == 0 {
		return nil
	}

	body := bytes.NewBuffer(nil)
	if err := json.NewEncoder(body).Encode(entries); err != nil {
		return err
	}
	req, err := http.NewRequest(http.MethodPost, c.client.Addr()+"/v3/transports/", body)
	if err != nil {
		return err
	}
	if version != "" {
		req.Header.Set("SW-Visor-Version", version)
	}
	resp, err := c.client.Do(req.WithContext(ctx))
	if err != nil {
		return err
	}
	defer func() {
		if err := resp.Body.Close(); err != nil {
			c.log.WithError(err).Warn("Failed to close HTTP response body")
		}
	}()

	if resp.StatusCode == http.StatusNotFound {
		// TPD is pre-v3; fall back to the legacy signed-entry format.
		signed := make([]*transport.SignedEntry, 0, len(entries))
		for _, e := range entries {
			signed = append(signed, &transport.SignedEntry{Entry: e, Version: version})
		}
		return c.RegisterTransports(ctx, signed...)
	}
	return httputil.ErrorFromResp(resp)
}

// GetTransportByID returns Transport for corresponding ID.
func (c *apiClient) GetTransportByID(ctx context.Context, id uuid.UUID) (*transport.Entry, error) {
	resp, err := c.Get(ctx, fmt.Sprintf("/transports/id:%s", id.String()))
	if err != nil {
		return nil, err
	}

	defer func() {
		if err := resp.Body.Close(); err != nil {
			c.log.WithError(err).Warn("Failed to close HTTP response body")
		}
	}()

	if err := httputil.ErrorFromResp(resp); err != nil {
		return nil, err
	}

	entry := &transport.Entry{}
	if err := json.NewDecoder(resp.Body).Decode(entry); err != nil {
		return nil, fmt.Errorf("json: %w", err)
	}

	return entry, nil
}

// GetTransportsByEdge returns all Transports registered for the edge.
func (c *apiClient) GetTransportsByEdge(ctx context.Context, pk cipher.PubKey) ([]*transport.Entry, error) {
	resp, err := c.Get(ctx, fmt.Sprintf("/transports/edge:%s", pk))
	if err != nil {
		return nil, err
	}

	defer func() {
		if err := resp.Body.Close(); err != nil {
			c.log.WithError(err).Warn("Failed to close HTTP response body")
		}
	}()

	if err := httputil.ErrorFromResp(resp); err != nil {
		return nil, err
	}

	var entries []*transport.Entry
	if err := json.NewDecoder(resp.Body).Decode(&entries); err != nil {
		return nil, fmt.Errorf("json: %w", err)
	}

	return entries, nil
}

// GetAllTransports returns all registered transports from the discovery service.
// This is useful for caching transport data to reduce API calls.
func (c *apiClient) GetAllTransports(ctx context.Context) ([]*transport.Entry, error) {
	resp, err := c.Get(ctx, "/all-transports")
	if err != nil {
		return nil, err
	}

	defer func() {
		if err := resp.Body.Close(); err != nil {
			c.log.WithError(err).Warn("Failed to close HTTP response body")
		}
	}()

	if err := httputil.ErrorFromResp(resp); err != nil {
		return nil, err
	}

	var entries []*transport.Entry
	if err := json.NewDecoder(resp.Body).Decode(&entries); err != nil {
		return nil, fmt.Errorf("json: %w", err)
	}

	return entries, nil
}

// GetTransportStats returns transport statistics for the given public key.
// Returns both total count and breakdown by transport type.
func (c *apiClient) GetTransportStats(ctx context.Context, pk cipher.PubKey) (*transport.TransportStats, error) {
	resp, err := c.Get(ctx, fmt.Sprintf("/transports/stats/%s", pk))
	if err != nil {
		return nil, err
	}

	defer func() {
		if err := resp.Body.Close(); err != nil {
			c.log.WithError(err).Warn("Failed to close HTTP response body")
		}
	}()

	if err := httputil.ErrorFromResp(resp); err != nil {
		return nil, err
	}

	var stats transport.TransportStats
	if err := json.NewDecoder(resp.Body).Decode(&stats); err != nil {
		return nil, fmt.Errorf("json: %w", err)
	}

	return &stats, nil
}

// GetAllTransportsStats returns network-wide transport statistics.
// This provides aggregate statistics without returning all individual transport entries.
func (c *apiClient) GetAllTransportsStats(ctx context.Context) (*transport.NetworkTransportStats, error) {
	resp, err := c.Get(ctx, "/all-transports/stats")
	if err != nil {
		return nil, err
	}

	defer func() {
		if err := resp.Body.Close(); err != nil {
			c.log.WithError(err).Warn("Failed to close HTTP response body")
		}
	}()

	if err := httputil.ErrorFromResp(resp); err != nil {
		return nil, err
	}

	var stats transport.NetworkTransportStats
	if err := json.NewDecoder(resp.Body).Decode(&stats); err != nil {
		return nil, fmt.Errorf("json: %w", err)
	}

	return &stats, nil
}

// GetAllTransportsPerKeyStats returns transport counts per PK, a fallback when service
// discovery is empty. The old array format is accepted.
func (c *apiClient) GetAllTransportsPerKeyStats(ctx context.Context) (transport.PerKeyStats, error) {
	resp, err := c.Get(ctx, "/all-transports/per-key-stats")
	if err != nil {
		return nil, err
	}

	defer func() {
		if err := resp.Body.Close(); err != nil {
			c.log.WithError(err).Warn("Failed to close HTTP response body")
		}
	}()

	if err := httputil.ErrorFromResp(resp); err != nil {
		return nil, err
	}

	// Read the body once so we can try multiple parse formats
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read body: %w", err)
	}

	// Try new format first: {"pk1": {"total": N, "type": N}, ...}
	var stats transport.PerKeyStats
	if err := json.Unmarshal(body, &stats); err == nil {
		return stats, nil
	}

	// Fallback to old format: [{"pk":"...", "total":N, "by_type":{...}}, ...]
	type oldFormatEntry struct {
		PK     string         `json:"pk"`
		Total  int            `json:"total"`
		ByType map[string]int `json:"by_type"`
	}
	var oldStats []oldFormatEntry
	if err := json.Unmarshal(body, &oldStats); err != nil {
		return nil, fmt.Errorf("json: failed to parse as new or old format: %w", err)
	}

	// Convert old format to new format
	stats = make(transport.PerKeyStats, len(oldStats))
	for _, entry := range oldStats {
		counts := make(map[string]int, len(entry.ByType)+1)
		counts["total"] = entry.Total
		maps.Copy(counts, entry.ByType)
		stats[entry.PK] = counts
	}

	return stats, nil
}

// DeleteTransport deletes given transport by it's ID. A visor can only delete transports if he is one of it's edges.
func (c *apiClient) DeleteTransport(ctx context.Context, id uuid.UUID) error {
	resp, err := c.Delete(ctx, fmt.Sprintf("/transports/id:%s", id.String()))
	if err != nil {
		return err
	}

	defer func() {
		if err := resp.Body.Close(); err != nil {
			c.log.WithError(err).Warn("Failed to close HTTP response body")
		}
	}()

	return httputil.ErrorFromResp(resp)
}

// DeleteTransports deletes multiple transports in a single request.
// Falls back to sequential deletion if the batch endpoint is unavailable (404).
func (c *apiClient) DeleteTransports(ctx context.Context, ids []uuid.UUID) (int, error) {
	if len(ids) == 0 {
		return 0, nil
	}

	// A TPD already found to lack the batch endpoint: skip the doomed re-probe and
	// go straight to sequential (rate-limited, but the best an old TPD allows).
	if c.batchDeleteUnsupported.Load() {
		return c.deleteTransportsSequential(ctx, ids)
	}

	// Convert UUIDs to strings
	idStrings := make([]string, len(ids))
	for i, id := range ids {
		idStrings[i] = id.String()
	}

	// Try batch endpoint first
	resp, err := c.Post(ctx, "/transports/delete-batch", idStrings)
	if err != nil {
		// Network error - fall back to sequential
		c.log.WithError(err).Debug("Batch delete failed, falling back to sequential")
		return c.deleteTransportsSequential(ctx, ids)
	}
	defer func() {
		if err := resp.Body.Close(); err != nil {
			c.log.WithError(err).Warn("Failed to close HTTP response body")
		}
	}()

	// If 404, TPD doesn't support batch delete - remember it (so we don't re-probe
	// on every flush) and fall back to sequential.
	if resp.StatusCode == 404 {
		if c.batchDeleteUnsupported.CompareAndSwap(false, true) {
			c.log.Warn("TPD lacks /transports/delete-batch; deletions fall back to sequential (rate-limited) until the TPD is updated")
		}
		return c.deleteTransportsSequential(ctx, ids)
	}

	if err := httputil.ErrorFromResp(resp); err != nil {
		c.log.WithError(err).Debug("Batch delete error, falling back to sequential")
		return c.deleteTransportsSequential(ctx, ids)
	}

	// Parse response
	var result struct {
		Deleted int `json:"deleted"`
		Skipped int `json:"skipped"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		c.log.WithError(err).Warn("Failed to decode batch delete response")
		return result.Deleted, nil
	}

	return result.Deleted, nil
}

// deleteTransportsSequential deletes transports one by one as fallback
func (c *apiClient) deleteTransportsSequential(ctx context.Context, ids []uuid.UUID) (int, error) {
	deleted := 0
	var lastErr error
	for _, id := range ids {
		if err := c.DeleteTransport(ctx, id); err != nil {
			lastErr = err
			c.log.WithError(err).WithField("id", id).Debug("Failed to delete transport")
		} else {
			deleted++
		}
	}
	return deleted, lastErr
}
