//go:build js && wasm

// Package call pkg/skychat/call/audio_wasm.go c3-app-chat
//
// Wasm visor audio. WebAudio is main thread only, so voice-audio.js proxies it and 48 kHz
// mono int16 crosses the worker by __skycallMic and __skycallEmit.
package call

import (
	"sync"
	"syscall/js"
)

var (
	audioMu    sync.Mutex
	curMicRing *sampleRing // current call's capture ring (bridge → Source)
	bridgeOnce sync.Once
)

// installBridge registers __skycallMic — the function the capture side calls to
// deliver one mic frame (LE int16 bytes) to the current call's Source.
func installBridge() {
	js.Global().Set("__skycallMic", js.FuncOf(func(_ js.Value, args []js.Value) any {
		if len(args) < 1 {
			return nil
		}
		u8 := args[0]
		n := u8.Get("length").Int()
		buf := make([]byte, n)
		js.CopyBytesToGo(buf, u8)
		pcm := make([]int16, n/2)
		for i := range pcm {
			pcm[i] = int16(uint16(buf[i*2]) | uint16(buf[i*2+1])<<8) //nolint:gosec // LE int16 reassembly
		}
		audioMu.Lock()
		r := curMicRing
		audioMu.Unlock()
		if r != nil {
			r.push(pcm)
		}
		return nil
	}))
}

// wasmSource is a voice.Source fed by mic frames the capture proxy delivers.
type wasmSource struct{ ring *sampleRing }

// NewMicSource returns a browser capture Source. monitor is ignored (browsers
// can't capture arbitrary system audio); rate is fixed at the package rate.
func NewMicSource(_ bool, _ int) (Source, error) {
	bridgeOnce.Do(installBridge)
	ring := newSampleRing(sampleRate)
	audioMu.Lock()
	curMicRing = ring
	audioMu.Unlock()
	return &wasmSource{ring: ring}, nil
}

// Read never blocks and pads with silence, since a blocking read starves the peer into the
// dmsg idle read deadline and drops the call.
func (s *wasmSource) Read(pcm []int16) (int, error) { return s.ring.popSilence(pcm), nil }

func (s *wasmSource) Close() error {
	s.ring.close()
	audioMu.Lock()
	if curMicRing == s.ring {
		curMicRing = nil
	}
	audioMu.Unlock()
	return nil
}

// wasmSink pushes decoded frames to __skycallEmit, set by worker.js or voice-audio.js.
type wasmSink struct{}

// NewSpeakerSink returns a browser playback Sink.
func NewSpeakerSink(_ int) (Sink, error) {
	bridgeOnce.Do(installBridge)
	return &wasmSink{}, nil
}

func (s *wasmSink) Write(pcm []int16) (int, error) {
	emit := js.Global().Get("__skycallEmit")
	if emit.Type() != js.TypeFunction {
		return len(pcm), nil // no playback sink wired — drop
	}
	buf := make([]byte, len(pcm)*2)
	for i, v := range pcm {
		buf[i*2] = byte(v)
		buf[i*2+1] = byte(uint16(v) >> 8) //nolint:gosec // LE int16 packing
	}
	u8 := js.Global().Get("Uint8Array").New(len(buf))
	js.CopyBytesToJS(u8, buf)
	emit.Invoke(u8)
	return len(pcm), nil
}

func (s *wasmSink) Close() error { return nil }

// ProbeAudio succeeds: the page's WebAudio is asked for devices per call.
func ProbeAudio() error { return nil }
