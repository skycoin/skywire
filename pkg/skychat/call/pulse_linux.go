//go:build linux

// Package call pkg/skychat/call/pulse_linux.go c3-app-chat
//
// Linux voice audio through the pure Go jfreymuth/pulse client, needing a running
// PulseAudio or PipeWire. monitor=true captures system output.
package call

import (
	"fmt"
	"io"

	"github.com/jfreymuth/pulse"
)

// The sampleRing shared with the malgo backend lives in audio_ring.go.

// pulseSource is a voice.Source backed by a PulseAudio record stream.
type pulseSource struct {
	client *pulse.Client
	stream *pulse.RecordStream
	ring   *sampleRing
}

// NewMicSource opens a mono Source, recording system output when monitor is true. It is
// also an io.Closer.
func NewMicSource(monitor bool, rate int) (Source, error) {
	if rate <= 0 {
		rate = sampleRate
	}
	c, err := newPulseClient()
	if err != nil {
		return nil, fmt.Errorf("voice: pulse connect: %w", err)
	}
	ring := newSampleRing(rate) // ~1s cap
	opts := []pulse.RecordOption{pulse.RecordSampleRate(rate), pulse.RecordLatency(0.05)}
	if monitor {
		sink, serr := c.DefaultSink()
		if serr != nil {
			c.Close()
			return nil, fmt.Errorf("voice: default sink for monitor capture: %w", serr)
		}
		opts = append(opts, pulse.RecordMonitor(sink))
	}
	st, err := c.NewRecord(pulse.Int16Writer(func(s []int16) (int, error) {
		ring.push(s)
		return len(s), nil
	}), opts...)
	if err != nil {
		c.Close()
		return nil, fmt.Errorf("voice: open record stream: %w", err)
	}
	st.Start()
	return &pulseSource{client: c, stream: st, ring: ring}, nil
}

// Read implements Source and never blocks, padding with silence, or the peer trips the dmsg
// idle read timeout.
func (p *pulseSource) Read(pcm []int16) (int, error) { return p.ring.popSilence(pcm), nil }

// Close stops and releases the capture stream.
func (p *pulseSource) Close() error {
	p.ring.close() // unblock any waiting Read
	if p.stream != nil {
		p.stream.Stop()
		p.stream.Close()
	}
	if p.client != nil {
		p.client.Close()
	}
	return nil
}

// pulseSink is a voice.Sink backed by a PulseAudio playback stream.
type pulseSink struct {
	client *pulse.Client
	stream *pulse.PlaybackStream
	ring   *sampleRing
}

// NewSpeakerSink opens a playback Sink at the package sample rate (mono). The
// returned Sink also implements io.Closer.
func NewSpeakerSink(rate int) (Sink, error) {
	if rate <= 0 {
		rate = sampleRate
	}
	c, err := newPulseClient()
	if err != nil {
		return nil, fmt.Errorf("voice: pulse connect: %w", err)
	}
	ring := newSampleRing(rate)
	st, err := c.NewPlayback(pulse.Int16Reader(func(s []int16) (int, error) {
		ring.popSilence(s)
		return len(s), nil
	}), pulse.PlaybackSampleRate(sampleRate), pulse.PlaybackLatency(0.05))
	if err != nil {
		c.Close()
		return nil, fmt.Errorf("voice: open playback stream: %w", err)
	}
	st.Start()
	return &pulseSink{client: c, stream: st, ring: ring}, nil
}

// Write implements Sink (queues a PCM frame for playback).
func (p *pulseSink) Write(pcm []int16) (int, error) {
	p.ring.push(pcm)
	return len(pcm), nil
}

// Close drains and releases the playback stream.
func (p *pulseSink) Close() error {
	if p.stream != nil {
		p.stream.Drain()
		p.stream.Stop()
		p.stream.Close()
	}
	if p.client != nil {
		p.client.Close()
	}
	return nil
}

// compile-time interface checks.
var (
	_ Source    = (*pulseSource)(nil)
	_ Sink      = (*pulseSink)(nil)
	_ io.Closer = (*pulseSource)(nil)
	_ io.Closer = (*pulseSink)(nil)
)
