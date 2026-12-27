// Package group pkg/skychat/group/profile.go c3-app-chat
//
// Profile fetch over the describe port, since it must work before any relationship exists.
// Setting a profile is the opt-in, and an unset one answers empty.
package group

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"time"

	"github.com/skycoin/skywire/pkg/app/appnet"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/routing"
	"github.com/skycoin/skywire/pkg/skychat/message"
	"github.com/skycoin/skywire/pkg/skychat/profile"
)

// Profile frame kinds. Distinct from the join and catalog frames so the
// probe listener can dispatch on the discriminator alone.
const (
	frameKindProfileRequest  = "profile_request"
	frameKindProfileResponse = "profile_response"
)

// profileTimeout caps one dial and then one exchange. A dmsg dial often takes several
// seconds, and at 5s most lookups failed.
const profileTimeout = 15 * time.Second

// ErrProfileUnreachable means no answer, including from a build without profiles. Callers
// should treat it as "no profile" and fall back to the public key.
var ErrProfileUnreachable = errors.New("group: profile: host did not answer")

// ProfileProvider supplies this visor's published profile. It is an interface so that a
// Manager built without one simply answers empty.
type ProfileProvider interface {
	Load() (profile.Profile, error)
}

// ProfileRequestMsg asks a visor who it is. It has no target PK, or every visor would become
// a directory of the people it has met.
type ProfileRequestMsg struct {
	Kind string    `json:"kind"`
	TS   time.Time `json:"ts"`
}

// ProfileResponseMsg is the host's answer.
type ProfileResponseMsg struct {
	Kind string        `json:"kind"`
	PK   cipher.PubKey `json:"pk"`

	Name       string    `json:"name,omitempty"`
	Avatar     []byte    `json:"avatar,omitempty"`
	AvatarMime string    `json:"avatar_mime,omitempty"`
	Updated    time.Time `json:"updated,omitzero"`
}

// host side

// SetProfileProvider installs the source the describe port answers profile
// requests from. A nil provider (the default) answers empty.
func (m *Manager) SetProfileProvider(p ProfileProvider) {
	m.profileMu.Lock()
	m.profileSrc = p
	m.profileMu.Unlock()
}

// LocalProfile returns what this visor publishes, so an operator can see it without a round
// trip.
func (m *Manager) LocalProfile() (profile.Profile, error) {
	m.profileMu.RLock()
	src := m.profileSrc
	m.profileMu.RUnlock()
	if src == nil {
		return profile.Profile{}, nil
	}
	return src.Load()
}

// handleProfileRequest answers one profile frame. A read failure answers empty, because
// silence looks like an unreachable host and invites useless retries.
func (m *Manager) handleProfileRequest(c net.Conn, asker cipher.PubKey) {
	resp := ProfileResponseMsg{Kind: frameKindProfileResponse, PK: m.myPK}
	p, err := m.LocalProfile()
	if err != nil {
		m.log.WithError(err).Debug("group: profile: read failed; answering empty")
	} else {
		resp.Name = p.Name
		resp.Avatar = p.Avatar
		resp.AvatarMime = p.AvatarMime
		resp.Updated = p.Updated
	}
	body, err := json.Marshal(&resp)
	if err != nil {
		m.log.WithError(err).Debug("group: profile: encode response")
		return
	}
	if err := c.SetWriteDeadline(time.Now().Add(profileTimeout)); err != nil {
		return
	}
	if err := message.WriteFrame(c, body); err != nil {
		m.log.WithError(err).Debug("group: profile: write response")
		return
	}
	m.log.WithField("asker", asker.Hex()).Debug("group: profile: answered")
}

// caller side

// FetchProfile asks host who it is, or answers locally for this visor. The answer is
// untrusted, so profile.Normalize enforces the caps and drops an oversized avatar.
func (m *Manager) FetchProfile(ctx context.Context, host cipher.PubKey) (profile.Profile, error) {
	if host == (cipher.PubKey{}) || host == m.myPK {
		return m.LocalProfile()
	}
	if ctx == nil {
		ctx = context.Background()
	}
	req := ProfileRequestMsg{Kind: frameKindProfileRequest, TS: time.Now().UTC()}
	body, err := json.Marshal(&req)
	if err != nil {
		return profile.Profile{}, fmt.Errorf("group: profile: encode: %w", err)
	}
	frame, err := profileRoundTrip(ctx, m.dmsgC, host, body)
	if err != nil {
		return profile.Profile{}, err
	}
	var resp ProfileResponseMsg
	if err := json.Unmarshal(frame, &resp); err != nil {
		return profile.Profile{}, fmt.Errorf("group: profile: decode: %w", err)
	}
	if resp.Kind != frameKindProfileResponse {
		return profile.Profile{}, fmt.Errorf("group: profile: unexpected frame kind %q", resp.Kind)
	}
	// PK comes from the dialed connection, never the body, which could name someone else.
	out, err := profile.Normalize(profile.Profile{
		Name:    resp.Name,
		Avatar:  resp.Avatar,
		Updated: resp.Updated,
	})
	if err != nil {
		// The avatar was the only rejectable part; keep the name.
		return profile.Profile{
			Name:    profile.NormalizeName(resp.Name),
			Updated: resp.Updated.UTC(),
		}, nil
	}
	return out, nil
}

// profileRoundTrip races skynet and dmsg. Tried in turn, a slow skynet failure left dmsg too
// little time to connect.
func profileRoundTrip(ctx context.Context, dmsgC *dmsg.Client, host cipher.PubKey, body []byte) ([]byte, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	type result struct {
		frame []byte
		err   error
	}
	results := make(chan result, 2)
	attempts := 0
	ask := func(dial func(context.Context) (net.Conn, error)) {
		attempts++
		go func() {
			dialCtx, cancelDial := context.WithTimeout(ctx, profileTimeout)
			defer cancelDial()
			conn, err := dial(dialCtx)
			if err != nil {
				results <- result{err: err}
				return
			}
			defer conn.Close() //nolint:errcheck
			// The other path answered first: unblock this one's read.
			stop := context.AfterFunc(ctx, func() { _ = conn.Close() }) //nolint:errcheck
			defer stop()
			frame, err := profileExchange(conn, body)
			results <- result{frame: frame, err: err}
		}()
	}
	skyAddr := appnet.Addr{Net: appnet.TypeSkynet, PubKey: host, Port: routing.Port(ProbePort)}
	ask(func(ctx context.Context) (net.Conn, error) { return dialSkynetRelay(ctx, skyAddr) })
	if dmsgC != nil {
		ask(func(ctx context.Context) (net.Conn, error) {
			return dmsgC.DialStream(ctx, dmsg.Addr{PK: host, Port: ProbePort})
		})
	}
	var lastErr error
	for i := 0; i < attempts; i++ {
		select {
		case r := <-results:
			if r.err == nil {
				return r.frame, nil
			}
			lastErr = r.err
		case <-ctx.Done():
			return nil, fmt.Errorf("%w: %v", ErrProfileUnreachable, ctx.Err())
		}
	}
	return nil, fmt.Errorf("%w: %v", ErrProfileUnreachable, lastErr)
}

func profileExchange(c net.Conn, body []byte) ([]byte, error) {
	deadline := time.Now().Add(profileTimeout)
	if err := c.SetWriteDeadline(deadline); err != nil {
		return nil, fmt.Errorf("group: profile: set write deadline: %w", err)
	}
	if err := message.WriteFrame(c, body); err != nil {
		return nil, fmt.Errorf("group: profile: write: %w", err)
	}
	if err := c.SetReadDeadline(deadline); err != nil {
		return nil, fmt.Errorf("group: profile: set read deadline: %w", err)
	}
	frame, err := message.ReadFrame(c)
	if err != nil {
		// Silence means a build without profiles, so report unreachable and the caller uses the key.
		return nil, fmt.Errorf("%w: %v", ErrProfileUnreachable, err)
	}
	return frame, nil
}
