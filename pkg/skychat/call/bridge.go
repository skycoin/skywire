// Package call pkg/skychat/call/bridge.go c3-app-chat
//
// Bridge is an audio device owned by another process, as on Android, which has no backend.
// Capture is copied to every session, and playback is summed with clipping.
package call

import (
	"math"
	"sync"
)

// Bridge format is mono int16 at SampleRate in FrameSamples frames. The host app must match
// it, or audio is silently wrong.
const (
	SampleRate   = sampleRate
	FrameSamples = frameSamples
)

// bridgeBufferSamples caps each ring at about 1 s and drops the oldest, since late audio is
// worse than none.
const bridgeBufferSamples = sampleRate

// Bridge is the host app's mic and speaker as Source and Sink factories. Call NewBridge,
// since the zero value is not usable.
type Bridge struct {
	mu   sync.Mutex
	mics map[*sampleRing]struct{}
	spks map[*sampleRing]struct{}
}

// NewBridge returns an idle bridge, usable before the host app connects, when capture reads
// silence and playback is discarded.
func NewBridge() *Bridge {
	return &Bridge{
		mics: make(map[*sampleRing]struct{}),
		spks: make(map[*sampleRing]struct{}),
	}
}

// Source returns a capture handle for one session. Closing it, as the session does, stops
// its copies of the microphone.
func (b *Bridge) Source() Source {
	r := newSampleRing(bridgeBufferSamples)
	b.mu.Lock()
	b.mics[r] = struct{}{}
	b.mu.Unlock()
	return &bridgeSource{bridge: b, ring: r}
}

// Sink returns a playback handle for one call session.
func (b *Bridge) Sink() Sink {
	r := newSampleRing(bridgeBufferSamples)
	b.mu.Lock()
	b.spks[r] = struct{}{}
	b.mu.Unlock()
	return &bridgeSink{bridge: b, ring: r}
}

// Push hands captured PCM to every live call. Never blocks: a call whose ring
// is full drops its oldest audio rather than stalling the capture thread.
func (b *Bridge) Push(pcm []int16) {
	if len(pcm) == 0 {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for r := range b.mics {
		r.push(pcm)
	}
}

// Pull fills all of dst with the mixed playback or silence and returns len(dst), since the
// host app needs a frame every tick to avoid underrun.
func (b *Bridge) Pull(dst []int16) int {
	for i := range dst {
		dst[i] = 0
	}
	if len(dst) == 0 {
		return 0
	}

	// Snapshot under the lock, drain outside it: draining takes each ring's
	// own lock, and holding both at once would order two locks for no reason.
	b.mu.Lock()
	rings := make([]*sampleRing, 0, len(b.spks))
	for r := range b.spks {
		rings = append(rings, r)
	}
	b.mu.Unlock()

	switch len(rings) {
	case 0:
		return len(dst)
	case 1:
		return rings[0].popSilence(dst)
	}

	frame := make([]int16, len(dst))
	for _, r := range rings {
		r.popSilence(frame)
		for i, s := range frame {
			dst[i] = clipSample(int32(dst[i]) + int32(s))
		}
	}
	return len(dst)
}

// Live reports whether any call holds the device, so the app can leave the mic closed when
// idle.
func (b *Bridge) Live() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.mics) > 0 || len(b.spks) > 0
}

// clipSample saturates a mixed sample instead of letting it wrap, which would
// turn a loud moment into a burst of noise.
func clipSample(v int32) int16 {
	switch {
	case v > math.MaxInt16:
		return math.MaxInt16
	case v < math.MinInt16:
		return math.MinInt16
	default:
		return int16(v)
	}
}

// bridgeSource is one call's view of the host microphone.
type bridgeSource struct {
	bridge *Bridge
	ring   *sampleRing
}

// Read never blocks and pads with silence, since a blocking read would starve the peer into
// the dmsg idle read timeout.
func (s *bridgeSource) Read(pcm []int16) (int, error) { return s.ring.popSilence(pcm), nil }

// Close unregisters this call from the microphone fan-out.
func (s *bridgeSource) Close() error {
	s.bridge.mu.Lock()
	delete(s.bridge.mics, s.ring)
	s.bridge.mu.Unlock()
	s.ring.close()
	return nil
}

// bridgeSink is one call's view of the host speaker.
type bridgeSink struct {
	bridge *Bridge
	ring   *sampleRing
}

func (s *bridgeSink) Write(pcm []int16) (int, error) {
	s.ring.push(pcm)
	return len(pcm), nil
}

// Close unregisters this call from the playback mix.
func (s *bridgeSink) Close() error {
	s.bridge.mu.Lock()
	delete(s.bridge.spks, s.ring)
	s.bridge.mu.Unlock()
	s.ring.close()
	return nil
}
