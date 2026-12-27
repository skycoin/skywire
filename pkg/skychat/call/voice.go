// Package call pkg/skychat/call/voice.go c3-app-chat
//
// Real-time 1:1 voice for skychat over encrypted skywire transports only, never raw
// internet or ICE. See docs/skychat-voice-rfc.md.
package call

import (
	"encoding/binary"
	"errors"
)

// sampleRate and frameSamples set the package's audio framing, 48 kHz mono in 20 ms
// frames, the Opus default, so PCM and Opus share timing.
const (
	sampleRate   = 48000
	frameMillis  = 20
	frameSamples = sampleRate / 1000 * frameMillis // 960
)

// Codec encodes/decodes one audio frame. Real impls: Opus (follow-up, cgo).
// pcmCodec below is the identity passthrough used until Opus is wired.
type Codec interface {
	// Name is the codec label carried in signaling ("pcm", "opus").
	Name() string
	// Encode turns one PCM frame (frameSamples int16 samples) into a payload.
	Encode(pcm []int16) ([]byte, error)
	// Decode turns a payload back into a PCM frame.
	Decode(payload []byte) ([]int16, error)
}

// Source is a microphone (or a synthetic generator). Read fills pcm with the
// next frame; it blocks until a frame is available, mirroring an audio device.
type Source interface {
	Read(pcm []int16) (int, error)
}

// Sink is a speaker (or a discard/loopback). Write plays one PCM frame.
type Sink interface {
	Write(pcm []int16) (int, error)
}

// pcmCodec is the identity codec, little-endian int16 PCM at about 1.5 Mbit/s. It keeps
// the Opus frame timing so that replacing it changes only the codec.
type pcmCodec struct{}

// NewPCMCodec returns the passthrough codec.
func NewPCMCodec() Codec { return pcmCodec{} }

func (pcmCodec) Name() string { return "pcm" }

func (pcmCodec) Encode(pcm []int16) ([]byte, error) {
	b := make([]byte, len(pcm)*2)
	for i, s := range pcm {
		binary.LittleEndian.PutUint16(b[i*2:], uint16(s)) //nolint:gosec // int16→uint16 is intentional LE bit reinterpretation
	}
	return b, nil
}

func (pcmCodec) Decode(payload []byte) ([]int16, error) {
	if len(payload)%2 != 0 {
		return nil, errors.New("voice: odd PCM payload length")
	}
	pcm := make([]int16, len(payload)/2)
	for i := range pcm {
		pcm[i] = int16(binary.LittleEndian.Uint16(payload[i*2:])) //nolint:gosec // uint16→int16 is intentional LE bit reinterpretation
	}
	return pcm, nil
}

// NullSink discards audio (headless callee / tests).
type NullSink struct{}

// Write discards the frame.
func (NullSink) Write(pcm []int16) (int, error) { return len(pcm), nil }

// SilentSource yields silence frames forever (a placeholder mic). Real capture
// is the cgo follow-up.
type SilentSource struct{}

// Read fills pcm with silence.
func (SilentSource) Read(pcm []int16) (int, error) {
	for i := range pcm {
		pcm[i] = 0
	}
	return len(pcm), nil
}

// UnavailableSource is the silence a call sends when no capture device
// opened. Err says why, so the call can report it.
type UnavailableSource struct {
	SilentSource
	Err error
}

// UnavailableSink discards the peer's audio when no playback device opened.
type UnavailableSink struct {
	NullSink
	Err error
}

// DeviceStatus says whether a call has a real microphone and speaker. The
// error strings are set only for a device that failed to open.
type DeviceStatus struct {
	Mic        bool
	Speaker    bool
	MicErr     string
	SpeakerErr string
}

func deviceStatus(src Source, sink Sink) DeviceStatus {
	st := DeviceStatus{Mic: true, Speaker: true}
	switch s := src.(type) {
	case UnavailableSource:
		st.Mic = false
		if s.Err != nil {
			st.MicErr = s.Err.Error()
		}
	case SilentSource:
		st.Mic = false
	}
	switch s := sink.(type) {
	case UnavailableSink:
		st.Speaker = false
		if s.Err != nil {
			st.SpeakerErr = s.Err.Error()
		}
	case NullSink:
		st.Speaker = false
	}
	return st
}
