// Package group pkg/skychat/group/catalog.go c3-app-chat
//
// The discovery catalog lists the groups a visor hosts and opted into listing
// (Record.Listed). Each host serves only its own, so there is no network-wide index.
package group

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"slices"
	"time"

	"github.com/skycoin/skywire/pkg/app/appnet"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/routing"
	"github.com/skycoin/skywire/pkg/skychat/message"
)

// Catalog frame kinds. Distinct from the join frames so the probe
// listener can dispatch on the discriminator alone.
const (
	frameKindCatalogRequest  = "catalog_request"
	frameKindCatalogResponse = "catalog_response"
)

// maxCatalogEntries caps one answer so a request cannot pull unbounded data from a host.
// Truncation is reported in the response.
const maxCatalogEntries = 64

// maxCatalogNameLen bounds an entry's name on receipt. Names are
// host-supplied text heading for a UI list.
const maxCatalogNameLen = 64

// catalogTimeout caps one catalog round trip. Same reasoning as
// probeTimeout: a store read under a user watching a spinner.
const catalogTimeout = 8 * time.Second

// ErrCatalogUnreachable means the host was unreachable or silent, including a build with
// no catalog, and is retryable.
var ErrCatalogUnreachable = errors.New("group: catalog: host did not answer")

// CatalogRequestMsg asks a visor what it publishes. It has no filter, which would invite
// probing for unlisted groups.
type CatalogRequestMsg struct {
	Kind string    `json:"kind"`
	TS   time.Time `json:"ts"`
}

// CatalogEntryMsg is one published group on the wire. It has no roster or member count,
// which would turn the catalog into surveillance of a channel's popularity.
type CatalogEntryMsg struct {
	ID        string     `json:"id"`
	Name      string     `json:"name"`
	GroupKind Kind       `json:"group_kind"`
	Policy    JoinPolicy `json:"policy"`
	Port      uint16     `json:"port"`
	PoWBits   uint8      `json:"pow_bits,omitempty"`
	PriceHint string     `json:"price_hint,omitempty"`
}

// CatalogResponseMsg is the host's answer.
type CatalogResponseMsg struct {
	Kind    string            `json:"kind"`
	HostPK  cipher.PubKey     `json:"host_pk"`
	Entries []CatalogEntryMsg `json:"entries"`

	// Truncated reports that the host had more listed groups than it sent
	// (maxCatalogEntries).
	Truncated bool `json:"truncated,omitempty"`
}

// CatalogEntry is one discovered group, host-side or caller-side.
type CatalogEntry struct {
	ID        string        `json:"id"`
	HostPK    cipher.PubKey `json:"host_pk"`
	Name      string        `json:"name"`
	Kind      Kind          `json:"kind"`
	Mode      Mode          `json:"mode"`
	Policy    JoinPolicy    `json:"policy"`
	Port      uint16        `json:"port"`
	PoWBits   uint8         `json:"pow_bits,omitempty"`
	PriceHint string        `json:"price_hint,omitempty"`

	// Address is the skychat:// form, built by the receiver from HostPK and ID, since a
	// host-supplied string could name someone else's.
	Address string `json:"address"`
}

// Channel reports whether this entry is a broadcast channel.
func (e CatalogEntry) Channel() bool { return e.Kind.Channel() }

// Invite rebuilds the equivalent invite so a discovered row joins like a pasted link.
// It carries no key, as GroupDescriptor.Invite does not.
func (e CatalogEntry) Invite() Invite {
	return Invite{
		ID:      e.ID,
		Name:    e.Name,
		OwnerPK: e.HostPK,
		Port:    e.Port,
		Mode:    e.Mode,
		Kind:    e.Kind,
		PoWBits: e.PoWBits,
	}
}

// Host side.

// Catalog returns this visor's non-terminal Listed records, newest first, so the
// maxCatalogEntries cap drops the oldest.
func (m *Manager) Catalog() ([]CatalogEntry, bool, error) {
	all, err := m.store.List()
	if err != nil {
		return nil, false, fmt.Errorf("group: Catalog: list: %w", err)
	}
	out := make([]CatalogEntry, 0, len(all))
	for _, r := range all {
		if !r.Listed || r.Status.Terminal() {
			continue
		}
		// Only a visor with roster authority may answer for a group, since a plain member could
		// advertise a stale view it cannot back.
		if !r.AdministeredBy(m.myPK) {
			continue
		}
		out = append(out, CatalogEntry{
			ID: r.ID, HostPK: r.OwnerPK, Name: r.Name,
			Kind: r.Kind, Mode: r.Mode, Policy: r.JoinPolicy(),
			Port: r.Port, PoWBits: r.JoinPoWRequired(),
		})
	}
	slices.SortStableFunc(out, func(a, b CatalogEntry) int {
		return cmp.Compare(b.ID, a.ID)
	})
	truncated := len(out) > maxCatalogEntries
	if truncated {
		out = out[:maxCatalogEntries]
	}
	return out, truncated, nil
}

// SetListed opts a group in or out of this visor's catalog. It is admin-only and not
// gossiped (Record.Listed), so it writes the record directly, not via moderate().
func (m *Manager) SetListed(id string, listed bool) (Record, error) {
	r, ok, err := m.store.Get(id)
	if err != nil {
		return Record{}, fmt.Errorf("group: SetListed: get: %w", err)
	}
	if !ok {
		return Record{}, fmt.Errorf("group: SetListed: no record for %s", id)
	}
	if !r.AdministeredBy(m.myPK) {
		return Record{}, errors.New("group: SetListed: only admins can publish a group")
	}
	if r.Status.Terminal() {
		return Record{}, errors.New("group: SetListed: this group is over; nothing to publish")
	}
	if r.Listed == listed {
		return r, nil
	}
	r, err = m.store.change(id, func(r *Record) { r.Listed = listed })
	if err != nil {
		return Record{}, fmt.Errorf("group: SetListed: store: %w", err)
	}
	m.log.WithField("id", id).WithField("listed", listed).
		Info("group: catalog: publication changed")
	return r, nil
}

// handleCatalogRequest answers one catalog frame on the probe listener.
func (m *Manager) handleCatalogRequest(c net.Conn, asker cipher.PubKey) {
	entries, truncated, err := m.Catalog()
	resp := CatalogResponseMsg{Kind: frameKindCatalogResponse, HostPK: m.myPK}
	if err != nil {
		// On a failed store read answer empty, since a listing we are not sure of is worse than
		// none.
		m.log.WithError(err).Debug("group: catalog: read failed; answering empty")
	} else {
		resp.Truncated = truncated
		resp.Entries = make([]CatalogEntryMsg, 0, len(entries))
		for _, e := range entries {
			resp.Entries = append(resp.Entries, CatalogEntryMsg{
				ID: e.ID, Name: truncate(e.Name, maxCatalogNameLen),
				GroupKind: e.Kind, Policy: e.Policy, Port: e.Port,
				PoWBits: e.PoWBits, PriceHint: truncate(e.PriceHint, maxPriceHintLen),
			})
		}
	}
	body, err := json.Marshal(&resp)
	if err != nil {
		m.log.WithError(err).Debug("group: catalog: encode response")
		return
	}
	if err := c.SetWriteDeadline(time.Now().Add(catalogTimeout)); err != nil {
		return
	}
	if err := message.WriteFrame(c, body); err != nil {
		m.log.WithError(err).Debug("group: catalog: write response")
		return
	}
	m.log.WithField("asker", asker.Hex()).WithField("entries", len(resp.Entries)).
		Debug("group: catalog: answered")
}

// Caller side.

// FetchCatalog asks host what it publishes. Each Address is built from the dialed host PK
// and entry ID, never taken from the wire, so it cannot point elsewhere.
func (m *Manager) FetchCatalog(ctx context.Context, host cipher.PubKey) ([]CatalogEntry, bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	req := CatalogRequestMsg{Kind: frameKindCatalogRequest, TS: time.Now().UTC()}
	body, err := json.Marshal(&req)
	if err != nil {
		return nil, false, fmt.Errorf("group: catalog: encode: %w", err)
	}

	frame, err := catalogRoundTrip(ctx, m.dmsgC, host, body)
	if err != nil {
		return nil, false, err
	}
	var resp CatalogResponseMsg
	if err := json.Unmarshal(frame, &resp); err != nil {
		return nil, false, fmt.Errorf("group: catalog: decode: %w", err)
	}
	if resp.Kind != frameKindCatalogResponse {
		return nil, false, fmt.Errorf("group: catalog: unexpected frame kind %q", resp.Kind)
	}

	out := make([]CatalogEntry, 0, len(resp.Entries))
	for _, e := range resp.Entries {
		if e.ID == "" || e.Port == 0 {
			continue // unjoinable; drop rather than render a dead row
		}
		kind := e.GroupKind
		if !kind.IsValid() {
			kind = KindPublic // a host predating channels, or noise
		}
		mode := modeForKind(kind)
		policy := e.Policy
		if policy != JoinOpen && policy != JoinApproval {
			policy = policyForKind(kind)
		}
		out = append(out, CatalogEntry{
			ID:        e.ID,
			HostPK:    host,
			Name:      truncate(e.Name, maxCatalogNameLen),
			Kind:      kind,
			Mode:      mode,
			Policy:    policy,
			Port:      e.Port,
			PoWBits:   clampJoinPoWBits(e.PoWBits),
			PriceHint: truncate(e.PriceHint, maxPriceHintLen),
			Address:   catalogAddress(host, e.ID),
		})
		if len(out) >= maxCatalogEntries {
			// A host that ignores its own cap does not get to make us
			// render an unbounded list.
			return out, true, nil
		}
	}
	return out, resp.Truncated, nil
}

// catalogAddress renders the skychat:// group address. pkg/skychat/address must stay a
// leaf, so its grammar is repeated here rather than imported.
func catalogAddress(host cipher.PubKey, id string) string {
	return "skychat://" + host.Hex() + "/" + id
}

// catalogRoundTrip writes the request and reads the answer, skynet first
// then dmsg — the same preference order as every other skychat dial.
func catalogRoundTrip(ctx context.Context, dmsgC *dmsg.Client, host cipher.PubKey, body []byte) ([]byte, error) {
	skyAddr := appnet.Addr{Net: appnet.TypeSkynet, PubKey: host, Port: routing.Port(ProbePort)}
	if conn, dialErr := dialSkynetRelay(ctx, skyAddr); dialErr == nil {
		frame, rtErr := catalogExchange(conn, body)
		_ = conn.Close() //nolint:errcheck
		if rtErr == nil {
			return frame, nil
		}
	}
	if dmsgC == nil {
		return nil, ErrCatalogUnreachable
	}
	dialCtx, cancel := context.WithTimeout(ctx, catalogTimeout)
	defer cancel()
	stream, err := dmsgC.DialStream(dialCtx, dmsg.Addr{PK: host, Port: ProbePort})
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrCatalogUnreachable, err)
	}
	defer stream.Close() //nolint:errcheck
	return catalogExchange(stream, body)
}

func catalogExchange(c net.Conn, body []byte) ([]byte, error) {
	deadline := time.Now().Add(catalogTimeout)
	if err := c.SetWriteDeadline(deadline); err != nil {
		return nil, fmt.Errorf("group: catalog: set write deadline: %w", err)
	}
	if err := message.WriteFrame(c, body); err != nil {
		return nil, fmt.Errorf("group: catalog: write: %w", err)
	}
	if err := c.SetReadDeadline(deadline); err != nil {
		return nil, fmt.Errorf("group: catalog: set read deadline: %w", err)
	}
	frame, err := message.ReadFrame(c)
	if err != nil {
		// A host that takes the frame and says nothing has no catalog, so report it as unreachable
		// and retryable.
		return nil, fmt.Errorf("%w: %v", ErrCatalogUnreachable, err)
	}
	return frame, nil
}
