// Package visorapi pkg/visor/visorapi/voice.go c3-vis-core
package visorapi

import (
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
)

// VoiceDialingInfo is one call this visor is placing, before it is answered.
type VoiceDialingInfo struct {
	CallID string `json:"call_id"`
	Peer   string `json:"peer"`
	// State is "connecting", "calling" or "ringing", or briefly after no answer "offline",
	// "declined", "busy", "no_answer" or "failed". Empty from older visors.
	State string `json:"state,omitempty"`
	// Reason is the detail behind an outcome.
	Reason string `json:"reason,omitempty"`
	// Ringback is true once the peer's own ringback tone has arrived and can
	// be played (VoiceDialRingback); false means play an ordinary ring.
	Ringback bool `json:"ringback,omitempty"`
}

// VoiceRingback is a ringback tone: what a caller hears while a visor rings.
// Empty Data means none.
type VoiceRingback struct {
	Data []byte `json:"data,omitempty"`
	Mime string `json:"mime,omitempty"`
}

// VoiceMuteReq toggles the mic/speaker mute of a call.
type VoiceMuteReq struct {
	CallID  string
	Mic     bool
	Speaker bool
}

// VoiceAudioSnapshot is the recent sent/received PCM of an active call.
type VoiceAudioSnapshot struct {
	Sent []int16
	Recv []int16
}

// VoiceDevices says whether a call has a real mic and speaker. A failed device sends
// silence or drops peer audio, and its error says why.
type VoiceDevices struct {
	Mic        bool   `json:"mic"`
	Speaker    bool   `json:"speaker"`
	MicErr     string `json:"mic_err,omitempty"`
	SpeakerErr string `json:"speaker_err,omitempty"`
}

// VoiceApproval is skychat's message approval handed to the voice manager.
// With On set, only the Accepted callers ring.
type VoiceApproval struct {
	On       bool            `json:"on"`
	Accepted []cipher.PubKey `json:"accepted,omitempty"`
}

// VoiceRefusedInfo is an incoming call turned away without ringing.
type VoiceRefusedInfo struct {
	CallID string `json:"call_id"`
	Peer   string `json:"peer"`
	// Reason is "busy" or "not_accepted".
	Reason string    `json:"reason"`
	At     time.Time `json:"at"`
}
