// Package group pkg/skychat/group/probe.go c3-app-chat
//
// Describes a group by ID on a fixed per-visor port. A probe never mutates or decides, and
// there is no list form, which would expose every private group of a PK.
package group

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"sync"
	"time"

	"github.com/skycoin/skywire/pkg/app/appnet"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/routing"
	"github.com/skycoin/skywire/pkg/skychat/message"
	"github.com/skycoin/skywire/pkg/skyenv"
)

// ProbePort is the dmsg/skynet port for group describes. The number lives in skyenv, where
// the pair-feed and CXO-feed allocators check it.
const ProbePort = skyenv.SkychatGroupProbePort

// maxPriceHintLen bounds a host's free text about admission cost, so that it cannot push a
// paragraph into a dialog.
const maxPriceHintLen = 40

// probeTimeout caps one describe round trip. It is short because a probe is only a lookup
// and a user is watching a spinner.
const probeTimeout = 6 * time.Second

// ErrProbeNoSuchGroup means the host answered and does not hold that group. The address is
// wrong, so callers should not say "try again".
var ErrProbeNoSuchGroup = errors.New("group: probe: host does not hold that group")

// ErrProbeUnreachable means no answer. It is retryable, and is also what an older host
// without ProbePort looks like.
var ErrProbeUnreachable = errors.New("group: probe: host did not answer")

// GroupDescriptor is what a probe learns about a group, enough to offer and perform a join
// and nothing a non-member should not see.
type GroupDescriptor struct {
	// ID and HostPK are echoed back so a descriptor is self-describing
	// once it has been handed to a UI or an RPC caller.
	ID     string        `json:"id"`
	HostPK cipher.PubKey `json:"host_pk"`

	Name string `json:"name"`
	Kind Kind   `json:"kind"`
	Mode Mode   `json:"mode"`

	// Policy is what joining will involve: JoinOpen admits on request,
	// JoinApproval queues for an admin.
	Policy JoinPolicy `json:"policy"`

	// Port is the group's CXO feed port, needed to build the invite the
	// join path consumes.
	Port uint16 `json:"port"`

	// PoWBits is the proof of work a join request must carry, so the
	// joiner pays before it dials rather than being challenged.
	PoWBits uint8 `json:"pow_bits,omitempty"`

	// ReadOnly reports that posting is currently suspended for
	// non-admins. Separate from a channel: this one is reversible.
	ReadOnly bool `json:"read_only,omitempty"`

	// PriceHint is unverified display text about admission cost. See
	// JoinResponseMsg.PriceHint — never treat it as terms.
	PriceHint string `json:"price_hint,omitempty"`

	// Banned reports that the ASKING visor is barred from this group, so
	// a UI can say why rather than offering a join that will be refused.
	Banned bool `json:"banned,omitempty"`

	// Avatar and AvatarMime are the group picture, validated on receipt and as public as the
	// name.
	Avatar     []byte `json:"avatar,omitempty"`
	AvatarMime string `json:"avatar_mime,omitempty"`
}

// Channel reports whether the described group is a broadcast channel.
func (d GroupDescriptor) Channel() bool { return d.Kind.Channel() }

// Invite rebuilds the equivalent invite for the join path. It has no AES key, which comes
// with admission, and no Admins, since one host's claim about others is unverified.
func (d GroupDescriptor) Invite() Invite {
	return Invite{
		ID:      d.ID,
		Name:    d.Name,
		OwnerPK: d.HostPK,
		Port:    d.Port,
		Mode:    d.Mode,
		Kind:    d.Kind,
		PoWBits: d.PoWBits,
	}
}

// requester side

// ProbeGroup asks host what group gid is. A group this visor already holds is answered
// locally, so it does not depend on the host being up.
func (m *Manager) ProbeGroup(ctx context.Context, host cipher.PubKey, gid string) (GroupDescriptor, error) {
	if gid == "" {
		return GroupDescriptor{}, errors.New("group: ProbeGroup: group id required")
	}
	if r, ok, err := m.store.Get(gid); err == nil && ok && !r.Status.Terminal() {
		return descriptorFor(r), nil
	}
	resp, err := sendProbe(ctx, m.dmsgC, host, gid, m.myPK)
	if err != nil {
		return GroupDescriptor{}, err
	}
	switch resp.Status {
	case JoinStatusInfo:
		avatar, avatarMime := sanitizeAvatar(resp.Avatar)
		return GroupDescriptor{
			ID:         gid,
			HostPK:     host,
			Name:       resp.Name,
			Kind:       probedKind(resp),
			Mode:       probedMode(resp),
			Policy:     probedPolicy(resp),
			Port:       resp.Port,
			PoWBits:    clampJoinPoWBits(resp.PoWBits),
			ReadOnly:   resp.ReadOnly,
			PriceHint:  truncate(resp.PriceHint, maxPriceHintLen),
			Avatar:     avatar,
			AvatarMime: avatarMime,
		}, nil
	case JoinStatusBanned:
		// Returned as a descriptor, not an error, so a UI can name the group and explain.
		return GroupDescriptor{
			ID: gid, HostPK: host, Name: resp.Name,
			Kind: probedKind(resp), Mode: probedMode(resp),
			Policy: probedPolicy(resp), Port: resp.Port,
			Banned: true,
		}, nil
	case JoinStatusUnavailable:
		return GroupDescriptor{}, fmt.Errorf("%w: %s", ErrProbeNoSuchGroup, resp.Reason)
	default:
		// Any other status means an older build treated the frame as a real join.
		return GroupDescriptor{}, fmt.Errorf("%w: unexpected status %q", ErrProbeUnreachable, resp.Status)
	}
}

// descriptorFor builds a descriptor from a record we already hold. Used
// for the local shortcut in ProbeGroup and by the responder.
func descriptorFor(r Record) GroupDescriptor {
	return GroupDescriptor{
		ID:         r.ID,
		HostPK:     r.OwnerPK,
		Name:       r.Name,
		Kind:       r.Kind,
		Mode:       r.Mode,
		Policy:     r.JoinPolicy(),
		Port:       r.Port,
		PoWBits:    r.JoinPoWRequired(),
		ReadOnly:   r.ReadOnly,
		Avatar:     append([]byte(nil), r.Avatar...),
		AvatarMime: r.AvatarMime,
	}
}

// probedKind reads the kind from a probe answer, tolerating none and refusing one that
// contradicts the mode, for the same reason as joinedKind.
func probedKind(resp JoinResponseMsg) Kind {
	if resp.GroupKind.IsValid() && modeForKind(resp.GroupKind) == probedMode(resp) {
		return resp.GroupKind
	}
	return kindForMode(probedMode(resp))
}

// probedMode derives the mode from the answered kind. An invalid kind reads as public, so no
// encrypted bodies are expected. The admission response is authoritative.
func probedMode(resp JoinResponseMsg) Mode {
	if resp.GroupKind.IsValid() {
		return modeForKind(resp.GroupKind)
	}
	return ModePublic
}

// probedPolicy prefers the host's stated policy and falls back to the one the kind implies.
func probedPolicy(resp JoinResponseMsg) JoinPolicy {
	switch resp.Policy {
	case JoinOpen, JoinApproval:
		return resp.Policy
	default:
		return policyForKind(probedKind(resp))
	}
}

// JoinByAddress probes what a short address names and then joins by invite. It is
// idempotent like RequestJoin.
func (m *Manager) JoinByAddress(ctx context.Context, host cipher.PubKey, gid string) (Record, error) {
	if r, ok, err := m.store.Get(gid); err == nil && ok && r.Status == StatusActive {
		return r, nil
	}
	d, err := m.ProbeGroup(ctx, host, gid)
	if err != nil {
		return Record{}, err
	}
	if d.Banned {
		return Record{}, ErrJoinBanned
	}
	// A descriptor for a group we host is not something to join.
	if d.HostPK == m.myPK {
		return Record{}, errors.New("group: JoinByAddress: refusing to join own group")
	}
	return m.RequestJoin(d.Invite(), "")
}

// sendProbe writes one describe frame and reads the answer, trying skynet and then dmsg.
func sendProbe(ctx context.Context, dmsgC *dmsg.Client, host cipher.PubKey, gid string, asker cipher.PubKey) (JoinResponseMsg, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	req := JoinRequestMsg{
		Kind:        frameKindJoinRequest,
		GroupID:     gid,
		RequesterPK: asker,
		Probe:       true,
		TS:          time.Now().UTC(),
	}
	body, err := encodeJoinRequest(req)
	if err != nil {
		return JoinResponseMsg{}, fmt.Errorf("group: probe: encode: %w", err)
	}

	skyAddr := appnet.Addr{Net: appnet.TypeSkynet, PubKey: host, Port: routing.Port(ProbePort)}
	if conn, dialErr := dialSkynetRelay(ctx, skyAddr); dialErr == nil {
		resp, rtErr := probeRoundTrip(conn, body)
		_ = conn.Close() //nolint:errcheck
		if rtErr == nil {
			return resp, nil
		}
	}

	if dmsgC == nil {
		return JoinResponseMsg{}, ErrProbeUnreachable
	}
	dialCtx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	stream, err := dmsgC.DialStream(dialCtx, dmsg.Addr{PK: host, Port: ProbePort})
	if err != nil {
		return JoinResponseMsg{}, fmt.Errorf("%w: %v", ErrProbeUnreachable, err)
	}
	defer stream.Close() //nolint:errcheck
	resp, err := probeRoundTrip(stream, body)
	if err != nil {
		return JoinResponseMsg{}, err
	}
	return resp, nil
}

func probeRoundTrip(c net.Conn, body []byte) (JoinResponseMsg, error) {
	deadline := time.Now().Add(probeTimeout)
	if err := c.SetWriteDeadline(deadline); err != nil {
		return JoinResponseMsg{}, fmt.Errorf("group: probe: set write deadline: %w", err)
	}
	if err := message.WriteFrame(c, body); err != nil {
		return JoinResponseMsg{}, fmt.Errorf("group: probe: write: %w", err)
	}
	if err := c.SetReadDeadline(deadline); err != nil {
		return JoinResponseMsg{}, fmt.Errorf("group: probe: set read deadline: %w", err)
	}
	frame, err := message.ReadFrame(c)
	if err != nil {
		// Silence is how a build without this port looks, so report unreachable and let the caller
		// suggest an invite link.
		return JoinResponseMsg{}, fmt.Errorf("%w: %v", ErrProbeUnreachable, err)
	}
	return decodeJoinResponse(frame)
}

// responder side

// probeListener holds the per-Manager describe listeners.
type probeListener struct {
	mu     sync.Mutex
	ctx    context.Context
	cancel context.CancelFunc
	dmsg   net.Listener
	wg     sync.WaitGroup
}

// StartProbeListener serves the describe port until StopProbeListener or Close. It is
// idempotent, and a failed bind only disables short-address joins.
func (m *Manager) StartProbeListener() {
	m.probe.mu.Lock()
	defer m.probe.mu.Unlock()
	if m.probe.cancel != nil {
		return // already running
	}
	ctx, cancel := context.WithCancel(context.Background()) //nolint
	m.probe.ctx, m.probe.cancel = ctx, cancel

	if m.dmsgC != nil {
		if lis, err := m.dmsgC.Listen(ProbePort); err != nil {
			m.log.WithError(err).WithField("port", ProbePort).
				Warn("group: probe: dmsg listen failed; short addresses will need an invite link")
		} else {
			m.probe.dmsg = lis
			m.probe.wg.Add(1)
			go m.acceptProbes(lis, "dmsg")
		}
	}
	m.probe.wg.Add(1)
	go m.bindProbeSkynet(ctx)
}

// StopProbeListener tears the describe listeners down. Idempotent.
func (m *Manager) StopProbeListener() {
	m.probe.mu.Lock()
	cancel := m.probe.cancel
	lis := m.probe.dmsg
	m.probe.cancel, m.probe.ctx, m.probe.dmsg = nil, nil, nil
	m.probe.mu.Unlock()
	if cancel == nil {
		return
	}
	cancel()
	if lis != nil {
		_ = lis.Close() //nolint:errcheck
	}
	m.probe.wg.Wait()
}

// probeCtx returns the live listener context, or nil once stopped.
func (m *Manager) probeCtx() context.Context {
	m.probe.mu.Lock()
	defer m.probe.mu.Unlock()
	return m.probe.ctx
}

func (m *Manager) acceptProbes(lis net.Listener, transport string) {
	defer m.probe.wg.Done()
	for {
		c, err := lis.Accept()
		if err != nil {
			if ctx := m.probeCtx(); ctx == nil || ctx.Err() == nil {
				m.log.WithError(err).WithField("transport", transport).
					Debug("group: probe: accept ended")
			}
			return
		}
		m.probe.wg.Add(1)
		go func(c net.Conn) {
			defer m.probe.wg.Done()
			defer c.Close() //nolint:errcheck
			m.handleProbe(c)
		}(c)
	}
}

// bindProbeSkynet waits for the skynet networker and then binds, because dmsg comes up
// before the router.
func (m *Manager) bindProbeSkynet(ctx context.Context) {
	defer m.probe.wg.Done()
	backoff := 200 * time.Millisecond
	const maxBackoff = 5 * time.Second
	for {
		if _, err := appnet.ResolveNetworker(appnet.TypeSkynet); err == nil {
			break
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
			if backoff < maxBackoff {
				backoff *= 2
				if backoff > maxBackoff {
					backoff = maxBackoff
				}
			}
		}
	}
	lis, err := appnet.ListenContext(ctx, appnet.Addr{
		Net:    appnet.TypeSkynet,
		PubKey: m.myPK,
		Port:   routing.Port(ProbePort),
	})
	if err != nil {
		m.log.WithError(err).WithField("port", ProbePort).
			Debug("group: probe: skynet listen failed")
		return
	}
	go func() {
		<-ctx.Done()
		_ = lis.Close() //nolint:errcheck
	}()
	m.probe.wg.Add(1)
	m.acceptProbes(lis, "skynet")
}

// handleProbe answers one describe request. Identity comes from the transport, or anyone
// could ask about another PK's ban. A non-probe frame is refused, never treated as a join.
func (m *Manager) handleProbe(c net.Conn) {
	if err := c.SetReadDeadline(time.Now().Add(probeTimeout)); err != nil {
		return
	}
	frame, err := message.ReadFrame(c)
	if err != nil {
		m.log.WithError(err).Debug("group: probe: read frame")
		return
	}
	// Take the identity from the transport before dispatch, so a catalog disclosure is logged.
	asker, ok := remotePKOf(c)
	if !ok {
		m.log.Debug("group: probe: refusing request with no authenticated peer identity")
		return
	}
	// Describe, catalog and profile are separate frames because they disclose different things.
	var probeKind relayFrameProbe
	if err := json.Unmarshal(frame, &probeKind); err == nil {
		switch probeKind.Kind {
		case frameKindCatalogRequest:
			m.handleCatalogRequest(c, asker)
			return
		case frameKindProfileRequest:
			m.handleProfileRequest(c, asker)
			return
		}
	}
	req, err := decodeJoinRequest(frame)
	if err != nil {
		m.log.WithError(err).Debug("group: probe: undecodable frame")
		return
	}
	pk, err := requesterPK(c, req)
	if err != nil {
		m.log.WithError(err).Debug("group: probe: refusing unauthenticated request")
		return
	}
	resp := m.describeGroup(req, pk)
	body, err := encodeJoinResponse(resp)
	if err != nil {
		m.log.WithError(err).Debug("group: probe: encode response")
		return
	}
	if err := c.SetWriteDeadline(time.Now().Add(probeTimeout)); err != nil {
		return
	}
	if err := message.WriteFrame(c, body); err != nil {
		m.log.WithError(err).Debug("group: probe: write response")
	}
}

// describeGroup decides what a describe answer reveals. An unheld, left or deleted group is
// Unavailable, not denied, so the asker tries elsewhere and learns nothing.
func (m *Manager) describeGroup(req JoinRequestMsg, asker cipher.PubKey) JoinResponseMsg {
	if !req.Probe {
		return JoinResponseMsg{
			GroupID: req.GroupID,
			Status:  JoinStatusUnavailable,
			Reason:  "this port answers group describes only; join requests go to the group's own port",
		}
	}
	r, ok, err := m.store.Get(req.GroupID)
	if err != nil || !ok || r.Status.Terminal() {
		return JoinResponseMsg{
			GroupID: req.GroupID,
			Status:  JoinStatusUnavailable,
			Reason:  "this visor does not hold that group",
		}
	}
	// Named before the ban check so a banned asker sees which group refused them.
	base := JoinResponseMsg{
		GroupID:   r.ID,
		Name:      r.Name,
		GroupKind: r.Kind,
		Policy:    r.JoinPolicy(),
		Port:      r.Port,
	}
	if r.Bans(asker) {
		base.Status = JoinStatusBanned
		base.Reason = "this public key is banned from the group"
		return base
	}
	base.Status = JoinStatusInfo
	base.PoWBits = r.JoinPoWRequired()
	base.ReadOnly = r.ReadOnly
	// The picture rides the info answer only — a banned asker gets the
	// name (which they held anyway) but not a 32 KB download on demand.
	base.Avatar = append([]byte(nil), r.Avatar...)
	base.AvatarMime = r.AvatarMime
	m.log.WithField("id", r.ID).WithField("asker", asker.Hex()).
		Debug("group: probe: described group")
	return base
}

// truncate bounds untrusted display text at n bytes.
func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}
