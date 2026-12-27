//go:build !linux && !(js && wasm) && (!voiceaudio || (!windows && !darwin))

// Package call pkg/skychat/call/pulse_other.go c3-app-chat
//
// Audio stub for platforms with no backend. It returns errors so callers fall back to
// silence.
package call

import "errors"

// ErrAudioUnsupported is returned by the audio-device constructors on platforms
// without a native backend yet.
var ErrAudioUnsupported = errors.New("voice: live audio capture/playback not supported on this platform yet (Linux/PulseAudio only)")

// NewMicSource is unavailable off Linux.
func NewMicSource(_ bool, _ int) (Source, error) { return nil, ErrAudioUnsupported }

// NewSpeakerSink is unavailable off Linux.
func NewSpeakerSink(_ int) (Sink, error) { return nil, ErrAudioUnsupported }

// ProbeAudio reports that this build has no audio backend.
func ProbeAudio() error { return ErrAudioUnsupported }
