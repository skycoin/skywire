// Package group pkg/skychat/group/join_wire.go c3-app-chat
//
// The join round trip on the relay listener, split from join.go so that stays testable
// without a transport.
package group

import (
	"context"
	"errors"
	"fmt"
	"net"
	"time"

	"github.com/skycoin/skywire/pkg/app/appnet"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/routing"
	"github.com/skycoin/skywire/pkg/skychat/message"
)

// handleJoinRequest takes identity from the transport and checks bans before the handler.
// Every rejection still replies, or the requester sees an old owner and retries.
func (s *Session) handleJoinRequest(c net.Conn, payload []byte) {
	req, err := decodeJoinRequest(payload)
	if err != nil {
		s.log.WithError(err).Debug("group: join: undecodable request frame")
		return
	}
	if req.GroupID != s.cfg.Record.ID {
		s.log.WithField("want", s.cfg.Record.ID).WithField("got", req.GroupID).
			Debug("group: join: request for a different group")
		return
	}
	pk, err := requesterPK(c, req)
	if err != nil {
		s.log.WithError(err).Warn("group: join: refusing unauthenticated request")
		return
	}

	s.membersMu.RLock()
	handler := s.onJoinRequest
	banned := s.isBannedLocked(pk)
	name := s.cfg.Record.Name
	s.membersMu.RUnlock()

	resp := JoinResponseMsg{GroupID: s.cfg.Record.ID, Name: name}
	switch {
	case banned:
		resp.Status = JoinStatusBanned
		resp.Reason = "this public key is banned from the group"
	case handler == nil:
		// A session with no Manager (native TCP standalone) has no store or policy, so it
		// refuses.
		resp.Status = JoinStatusDenied
		resp.Reason = "this group is not accepting join requests"
	default:
		resp = handler(JoinRequest{
			GroupID:  s.cfg.Record.ID,
			PK:       pk,
			Note:     req.Note,
			PoW:      req.PoW,
			AskAgain: req.AskAgain,
			AskedAt:  time.Now().UTC(),
			Status:   JoinStatusPending,

			KindsSupported: req.KindsSupported,
		})
		resp.GroupID = s.cfg.Record.ID
		if resp.Name == "" {
			resp.Name = name
		}
	}

	body, err := encodeJoinResponse(resp)
	if err != nil {
		s.log.WithError(err).Debug("group: join: encode response")
		return
	}
	if err := message.WriteFrame(c, body); err != nil {
		s.log.WithError(err).Debug("group: join: write response")
		return
	}
	s.log.WithField("requester", pk.Hex()).WithField("status", string(resp.Status)).
		Info("group: join: answered join request")
}

// joinCandidateStagger is the wait before also asking the next admin, long enough that a
// healthy founder answers first and the group sees one request.
const joinCandidateStagger = 2 * time.Second

// joinAttempt is one candidate's outcome inside the fan-out.
type joinAttempt struct {
	pk   cipher.PubKey
	resp JoinResponseMsg
	err  error
}

// SendJoinRequestAny asks candidates staggered and returns the first decision. With none,
// ErrJoinNoResponse (legacy fallback) outranks ErrJoinNoAdmin, then transport errors.
func SendJoinRequestAny(ctx context.Context, dmsgC *dmsg.Client, groupID string, candidates []cipher.PubKey, port uint16, requester cipher.PubKey, note string, bits uint8, askAgain bool) (JoinResponseMsg, error) {
	switch len(candidates) {
	case 0:
		return JoinResponseMsg{}, ErrJoinNoAdmin
	case 1:
		// One candidate needs no fan-out. It still carries ask-again so a single-admin group
		// honors a retry after a decline.
		return sendJoinRequestWithPoW(ctx, dmsgC, groupID, candidates[0], port, requester, note, bits, askAgain)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	// Cancel on return so the candidates we didn't wait for stop dialing
	// as soon as one of them has answered.
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	// Buffered for every candidate: a goroutine whose answer arrives
	// after we've returned must not block on the send.
	results := make(chan joinAttempt, len(candidates))
	for i, pk := range candidates {
		go func(i int, pk cipher.PubKey) {
			if i > 0 {
				select {
				case <-ctx.Done():
					results <- joinAttempt{pk: pk, err: ctx.Err()}
					return
				case <-time.After(time.Duration(i) * joinCandidateStagger):
				}
			}
			resp, err := sendJoinRequestWithPoW(ctx, dmsgC, groupID, pk, port, requester, note, bits, askAgain)
			results <- joinAttempt{pk: pk, resp: resp, err: err}
		}(i, pk)
	}

	var (
		silent      bool   // some candidate accepted the frame and never answered
		unavailable string // some candidate answered "ask another admin", with which one
		firstErr    error
	)
	for range candidates {
		att := <-results
		switch {
		case att.err != nil:
			if errors.Is(att.err, ErrJoinNoResponse) {
				silent = true
			}
			if firstErr == nil {
				firstErr = att.err
			}
		case att.resp.Status == JoinStatusUnavailable:
			unavailable = fmt.Sprintf("%s: %s", att.pk, att.resp.Reason)
		case att.resp.Status == JoinStatusThrottled || att.resp.Status.NeedsWork():
			// Throttling is not a decision, so report it as nobody could rule and stay retryable.
			unavailable = fmt.Sprintf("%s: %s", att.pk, att.resp.Reason)
		case att.resp.Status.Decision():
			return att.resp, nil
		default:
			// Unknown status; decodeJoinResponse already rejects these,
			// so this is unreachable in practice. Treat as "no decision".
			unavailable = fmt.Sprintf("%s: unknown status %q", att.pk, att.resp.Status)
		}
	}

	switch {
	case silent:
		return JoinResponseMsg{}, fmt.Errorf("%w (asked %d admins)", ErrJoinNoResponse, len(candidates))
	case unavailable != "":
		return JoinResponseMsg{}, fmt.Errorf("%w: %s", ErrJoinNoAdmin, unavailable)
	case firstErr != nil:
		return JoinResponseMsg{}, firstErr
	default:
		return JoinResponseMsg{}, ErrJoinNoAdmin
	}
}

// SendJoinRequest dials the relay, skynet first then dmsg, and takes explicit coordinates
// since no record may exist. A nil dmsgC is legal in the standalone build.
func SendJoinRequest(ctx context.Context, dmsgC *dmsg.Client, groupID string, ownerPK cipher.PubKey, port uint16, requester cipher.PubKey, note string) (JoinResponseMsg, error) {
	return sendJoinRequestWithPoW(ctx, dmsgC, groupID, ownerPK, port, requester, note, 0, false)
}

// SendJoinRequestPoW is SendJoinRequest with the difficulty from the invite, so one round
// trip usually suffices.
func SendJoinRequestPoW(ctx context.Context, dmsgC *dmsg.Client, groupID string, ownerPK cipher.PubKey, port uint16, requester cipher.PubKey, note string, bits uint8) (JoinResponseMsg, error) {
	return sendJoinRequestWithPoW(ctx, dmsgC, groupID, ownerPK, port, requester, note, bits, false)
}

// sendJoinRequestWithPoW does the round trip and, on a challenge, pays and retries once.
// More retries would turn a misbehaving group into a flood.
func sendJoinRequestWithPoW(ctx context.Context, dmsgC *dmsg.Client, groupID string, ownerPK cipher.PubKey, port uint16, requester cipher.PubKey, note string, bits uint8, askAgain bool) (JoinResponseMsg, error) {
	resp, err := sendJoinRequestOnce(ctx, dmsgC, groupID, ownerPK, port, requester, note, bits, askAgain)
	if err != nil || !resp.Status.NeedsWork() {
		return resp, err
	}
	want := clampJoinPoWBits(resp.PoWBits)
	if want == 0 || want <= bits {
		// The challenge names no higher price than we paid, so re-sending would not help.
		return resp, nil
	}
	return sendJoinRequestOnce(ctx, dmsgC, groupID, ownerPK, port, requester, note, want, askAgain)
}

func sendJoinRequestOnce(ctx context.Context, dmsgC *dmsg.Client, groupID string, ownerPK cipher.PubKey, port uint16, requester cipher.PubKey, note string, bits uint8, askAgain bool) (JoinResponseMsg, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	req := NewJoinRequest(groupID, requester, note, bits)
	req.AskAgain = askAgain
	body, err := encodeJoinRequest(req)
	if err != nil {
		return JoinResponseMsg{}, fmt.Errorf("group: SendJoinRequest: encode: %w", err)
	}
	relayPort := port + relayPortOffset

	skyAddr := appnet.Addr{
		Net:    appnet.TypeSkynet,
		PubKey: ownerPK,
		Port:   routing.Port(relayPort),
	}
	if conn, dialErr := dialSkynetRelay(ctx, skyAddr); dialErr == nil {
		resp, rtErr := joinRoundTrip(conn, body)
		_ = conn.Close() //nolint:errcheck
		if rtErr == nil {
			return resp, nil
		}
		// Fall through to dmsg, since no answer over skynet may mean a half-open route rather
		// than an older owner.
	}

	if dmsgC == nil {
		return JoinResponseMsg{}, ErrJoinNoResponse
	}
	dialCtx, cancel := context.WithTimeout(ctx, joinResponseReadTimeout)
	defer cancel()
	stream, err := dmsgC.DialStream(dialCtx, dmsg.Addr{PK: ownerPK, Port: relayPort})
	if err != nil {
		return JoinResponseMsg{}, fmt.Errorf("group: SendJoinRequest: dial group relay: %w", err)
	}
	defer stream.Close() //nolint:errcheck
	resp, err := joinRoundTrip(stream, body)
	if err != nil {
		return JoinResponseMsg{}, err
	}
	return resp, nil
}

// joinRoundTrip writes the request and reads the reply within joinResponseReadTimeout.
// A read failure after writing is ErrJoinNoResponse (an owner without kind dispatch).
func joinRoundTrip(c net.Conn, body []byte) (JoinResponseMsg, error) {
	if err := c.SetWriteDeadline(time.Now().Add(joinResponseReadTimeout)); err != nil {
		return JoinResponseMsg{}, fmt.Errorf("group: SendJoinRequest: set write deadline: %w", err)
	}
	if err := message.WriteFrame(c, body); err != nil {
		return JoinResponseMsg{}, fmt.Errorf("group: SendJoinRequest: write: %w", err)
	}
	if err := c.SetReadDeadline(time.Now().Add(joinResponseReadTimeout)); err != nil {
		return JoinResponseMsg{}, fmt.Errorf("group: SendJoinRequest: set read deadline: %w", err)
	}
	raw, err := message.ReadFrame(c)
	if err != nil {
		return JoinResponseMsg{}, fmt.Errorf("%w: %v", ErrJoinNoResponse, err)
	}
	resp, err := decodeJoinResponse(raw)
	if err != nil {
		return JoinResponseMsg{}, err
	}
	return resp, nil
}

// errIsTerminalJoin reports whether a RequestJoin error means "stop
// asking". Transport failures are retryable; an explicit refusal is not.
func errIsTerminalJoin(err error) bool {
	return errors.Is(err, ErrJoinDenied) || errors.Is(err, ErrJoinBanned)
}
