// Package visor pkg/visor/voice.go c3-vis-core
// Visor-side RPC for skychat 1:1 voice calls, with the manager in pkg/skychat/call and
// media over an encrypted skywire transport.
package visor

import (
	"context"
	"errors"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	skycall "github.com/skycoin/skywire/pkg/skychat/call"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

// ErrVoiceDisabled is returned when the voice manager isn't running (voice
// needs a dmsg client; see init_voice.go).
var ErrVoiceDisabled = errors.New("voice: disabled (no dmsg)")

// voiceDialBudget is how long a caller waits for an answer. Derived from RingTimeout, so the
// callee never keeps ringing after the caller gave up.
const voiceDialBudget = skycall.RingTimeout + 10*time.Second

// VoiceCall places a call and returns its id, blocking until answer, decline or ring
// timeout.
func (v *Visor) VoiceCall(peer cipher.PubKey) (string, error) {
	if v.voice == nil {
		return "", ErrVoiceDisabled
	}
	ctx, cancel := context.WithTimeout(context.Background(), voiceDialBudget)
	defer cancel()
	sess, err := v.voice.Call(ctx, peer)
	if err != nil {
		return "", err
	}
	return sess.CallID, nil
}

// VoiceDial places a call and returns its id at once, for HTTP handlers whose request limit
// is below the ring budget. See call.Manager.Dial.
func (v *Visor) VoiceDial(peer cipher.PubKey) (string, error) {
	if v.voice == nil {
		return "", ErrVoiceDisabled
	}
	return v.voice.Dial(peer, voiceDialBudget), nil
}

// VoiceHangup ends an active call by id.
func (v *Visor) VoiceHangup(callID string) error {
	if v.voice == nil {
		return ErrVoiceDisabled
	}
	return v.voice.Hangup(callID)
}

// VoiceActive returns the ids of active calls.
func (v *Visor) VoiceActive() ([]string, error) {
	if v.voice == nil {
		return nil, ErrVoiceDisabled
	}
	return v.voice.Active(), nil
}

// VoiceAnswer accepts a ringing inbound call by id (explicit-answer mode, when
// real audio is enabled).
func (v *Visor) VoiceAnswer(callID string) error {
	if v.voice == nil {
		return ErrVoiceDisabled
	}
	return v.voice.Answer(callID)
}

// VoiceDecline rejects a ringing inbound call by id.
func (v *Visor) VoiceDecline(callID string) error {
	if v.voice == nil {
		return ErrVoiceDisabled
	}
	return v.voice.Decline(callID)
}

// VoiceSetBlocked replaces the callers whose calls never ring here: they hear
// a short ring and then a decline. See call.Manager.SetBlocked.
func (v *Visor) VoiceSetBlocked(peers []cipher.PubKey) error {
	if v.voice == nil {
		return ErrVoiceDisabled
	}
	v.voice.SetBlocked(peers)
	return nil
}

// VoiceSetApproval hands over skychat's message approval: with it on, a
// caller not accepted is declined without ringing. See call.Manager.SetApproval.
func (v *Visor) VoiceSetApproval(approval visorapi.VoiceApproval) error {
	if v.voice == nil {
		return ErrVoiceDisabled
	}
	v.voice.SetApproval(approval.On, approval.Accepted)
	return nil
}

// VoiceRefused returns the calls turned away without ringing in the last minute.
func (v *Visor) VoiceRefused() ([]visorapi.VoiceRefusedInfo, error) {
	if v.voice == nil {
		return nil, ErrVoiceDisabled
	}
	out := make([]visorapi.VoiceRefusedInfo, 0)
	for _, r := range v.voice.Refused() {
		out = append(out, visorapi.VoiceRefusedInfo{CallID: r.CallID, Peer: r.Peer.Hex(), Reason: r.Reason, At: r.At})
	}
	return out, nil
}

// VoiceIncoming returns the ringing inbound calls awaiting an answer, each
// formatted as "<call-id> from <peer-pk>".
func (v *Visor) VoiceIncoming() ([]string, error) {
	if v.voice == nil {
		return nil, ErrVoiceDisabled
	}
	var out []string
	for _, inv := range v.voice.Incoming() {
		out = append(out, inv.CallID+" from "+inv.FromPK.Hex())
	}
	return out, nil
}

// VoiceDialing returns calls being placed, so the local UI has an id to hang up with. The
// hypervisor route answers empty for a remote visor.
func (v *Visor) VoiceDialing() ([]visorapi.VoiceDialingInfo, error) {
	if v.voice == nil {
		return nil, ErrVoiceDisabled
	}
	out := make([]visorapi.VoiceDialingInfo, 0)
	for _, d := range v.voice.Dialing() {
		out = append(out, visorapi.VoiceDialingInfo{
			CallID:   d.CallID,
			Peer:     d.Peer.Hex(),
			State:    string(d.State),
			Reason:   d.Reason,
			Ringback: d.Ringback,
		})
	}
	return out, nil
}

// ErrNoRingback is returned for an outbound call whose peer's ringback tone is
// not here — it plays none, or it has not arrived yet.
var ErrNoRingback = errors.New("voice: no ringback tone for that call")

// VoiceSetRingback sets the tone callers hear while this visor rings, and keeps
// it for the next start; empty data clears it.
func (v *Visor) VoiceSetRingback(t visorapi.VoiceRingback) error {
	if v.voice == nil {
		return ErrVoiceDisabled
	}
	if err := v.voice.SetRingback(t.Data, t.Mime); err != nil {
		return err
	}
	data, mime := v.voice.Ringback()
	return saveRingback(v.conf.LocalPath, data, mime)
}

// VoiceRingback returns this visor's own ringback tone.
func (v *Visor) VoiceRingback() (visorapi.VoiceRingback, error) {
	if v.voice == nil {
		return visorapi.VoiceRingback{}, ErrVoiceDisabled
	}
	data, mime := v.voice.Ringback()
	return visorapi.VoiceRingback{Data: data, Mime: mime}, nil
}

// VoiceDialRingback returns the ringback tone the peer of an outbound call
// plays, once it has arrived.
func (v *Visor) VoiceDialRingback(callID string) (visorapi.VoiceRingback, error) {
	if v.voice == nil {
		return visorapi.VoiceRingback{}, ErrVoiceDisabled
	}
	data, mime, ok := v.voice.DialRingback(callID)
	if !ok {
		return visorapi.VoiceRingback{}, ErrNoRingback
	}
	return visorapi.VoiceRingback{Data: data, Mime: mime}, nil
}

// VoiceCallAudio returns recent sent and received PCM of a call, only with real audio. The
// CLI draws a spectrogram from it.
func (v *Visor) VoiceCallAudio(callID string) (sent, recv []int16, err error) {
	if v.voice == nil {
		return nil, nil, ErrVoiceDisabled
	}
	return v.voice.CallAudio(callID)
}

// VoiceCallDevices reports whether an active call has a real mic and speaker.
func (v *Visor) VoiceCallDevices(callID string) (visorapi.VoiceDevices, error) {
	if v.voice == nil {
		return visorapi.VoiceDevices{}, ErrVoiceDisabled
	}
	d, err := v.voice.CallDevices(callID)
	if err != nil {
		return visorapi.VoiceDevices{}, err
	}
	return visorapi.VoiceDevices{Mic: d.Mic, Speaker: d.Speaker, MicErr: d.MicErr, SpeakerErr: d.SpeakerErr}, nil
}

// VoiceMute mutes the mic (what the peer hears) and speaker (what we hear) of a call.
func (v *Visor) VoiceMute(callID string, mic, speaker bool) error {
	if v.voice == nil {
		return ErrVoiceDisabled
	}
	return v.voice.SetMute(callID, mic, speaker)
}
