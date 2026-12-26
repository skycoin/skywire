// Package visor pkg/visor/init_voice.go c3-vis-core
// Sets up the skychat 1:1 voice call manager over dmsg and skynet. Media rides the Noise
// encrypted signaling conn, never ICE (docs/skychat-voice-rfc.md).
package visor

import (
	"context"
	"net"
	"runtime"
	"time"

	"github.com/skycoin/skywire/pkg/app/appnet"
	"github.com/skycoin/skywire/pkg/cipher"
	dmsgpkg "github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/routing"
	skycall "github.com/skycoin/skywire/pkg/skychat/call"
	"github.com/skycoin/skywire/pkg/skyenv"
)

// voiceAudioBridged reports whether the host app owns audio, as on Android, where the linux
// build tag picks PulseAudio, finds no server and leaves the call mute.
func voiceAudioBridged() bool { return runtime.GOOS == "android" }

// VoiceAudioBridge returns the audio device an app or ui2 page lends, or nil without voice.
// Outside Android it is used only when the visor's own device did not open.
func (v *Visor) VoiceAudioBridge() *skycall.Bridge { return v.voiceAudio }

// voiceSkynetDialBudget caps one skynet signaling attempt, leaving most of the caller's 30 s
// for the dmsg fallback.
const voiceSkynetDialBudget = 10 * time.Second

// dialSkynetBounded dials skynet under its own deadline and returns nil on failure, since
// the caller has a fallback. It never outlives ctx.
func dialSkynetBounded(ctx context.Context, addr appnet.Addr) net.Conn {
	dctx, cancel := context.WithTimeout(ctx, voiceSkynetDialBudget)
	// Safe on the success path too: the context governs route setup, not the
	// conn it produced, which is exactly how net.Dialer.DialContext behaves.
	defer cancel()
	c, err := appnet.DialContext(dctx, addr)
	if err != nil {
		return nil
	}
	return c
}

// initVoice wires the voice manager. Best-effort: with no dmsg client it's a
// no-op (voice disabled), like grouping/pairing.
func initVoice(_ context.Context, v *Visor, log *logging.Logger) error {
	if v.dmsgC == nil {
		return nil
	}
	localPK := v.conf.PK
	port := skyenv.SkychatVoiceSignalPort

	// Skynet gets only a slice of the budget, since route setup to an unreachable peer such as
	// a phone burns the whole deadline and dmsg would never be tried.
	dial := func(dctx context.Context, peer cipher.PubKey, p uint16) (net.Conn, error) {
		if _, err := appnet.ResolveNetworker(appnet.TypeSkynet); err == nil {
			addr := appnet.Addr{Net: appnet.TypeSkynet, PubKey: peer, Port: routing.Port(p)}
			if c := dialSkynetBounded(dctx, addr); c != nil {
				return c, nil
			}
		}
		return v.dmsgC.DialStream(dctx, dmsgpkg.Addr{PK: peer, Port: p})
	}

	cfg := skycall.Config{
		LocalPK:    localPK,
		Dial:       dial,
		SignalPort: port,
		Logger:     log,
		ConnPeer:   func(conn net.Conn) (cipher.PubKey, bool) { return remotePK(conn.RemoteAddr()) },
	}

	// Every call uses pure-Go Opus so both ends agree. Opus is stateful, so each session gets
	// its own encoder, with PCM only if it fails to start.
	cfg.NewCodec = func() skycall.Codec {
		c, err := skycall.NewOpusCodec()
		if err != nil {
			return skycall.NewPCMCodec()
		}
		return c
	}

	// Voice always needs an explicit answer, so no audio is sent before the call is accepted.
	// That makes real audio safe by default. Without a device the call is receive only.
	ring := func(inv skycall.Sig) {
		log.WithField("from", inv.FromPK.Hex()).WithField("call", inv.CallID).
			Warn("voice: INCOMING CALL — answer in the hvui or `skywire cli skychat voice answer <id>`")
	}
	switch {
	case voiceAudioBridged():
		// The host process owns the device. A call still connects mute if the app never attaches.
		bridge := skycall.NewBridge()
		v.voiceAudio = bridge
		cfg.ManualAnswer = true
		cfg.Visualize = true
		cfg.NewSource = func() skycall.Source { return bridge.Source() }
		cfg.NewSink = func() skycall.Sink { return bridge.Sink() }
		cfg.Ring = ring
		log.Infof("voice: audio bridged to the host app (%d Hz mono) — calls ring; answer to connect",
			skycall.SampleRate)
	default:
		// A device that does not open falls back to the bridge, so the ui2
		// page of a visor run with no audio server carries the call instead.
		bridge := skycall.NewBridge()
		v.voiceAudio = bridge
		cfg.ManualAnswer = true
		cfg.Visualize = true // tap call audio for `voice spectrogram --call`
		cfg.NewSource = func() skycall.Source {
			return micOrSilence(func() (skycall.Source, error) { return skycall.NewMicSource(false, 0) }, bridge.Source, log)
		}
		cfg.NewSink = func() skycall.Sink {
			return speakerOrNull(func() (skycall.Sink, error) { return skycall.NewSpeakerSink(0) }, bridge.Sink, log)
		}
		cfg.Ring = ring
		go func() {
			if err := skycall.ProbeAudio(); err != nil {
				log.WithError(err).Warn("voice: no audio server reachable — calls ring but carry silence until one is")
				return
			}
			log.Info("voice: audio server reachable — calls ring; answer to connect")
		}()
	}

	mgr := skycall.NewManager(cfg)
	v.voice = mgr
	loadRingback(v.conf.LocalPath, mgr, log)

	// dmsg signaling listener on the shared port, now.
	var listeners []net.Listener
	if dl, err := v.dmsgC.Listen(port); err != nil {
		log.WithError(err).Warn("voice: dmsg signaling listen failed")
	} else {
		listeners = append(listeners, dl)
	}

	serveCtx, cancel := context.WithCancel(context.Background())
	go mgr.Serve(serveCtx, listeners...)

	// The skynet networker registers after dmsg; join its listener on the SAME
	// port once it's up (best-effort, bounded wait).
	go func() {
		for range 30 {
			if serveCtx.Err() != nil {
				return
			}
			if _, err := appnet.ResolveNetworker(appnet.TypeSkynet); err == nil {
				addr := appnet.Addr{Net: appnet.TypeSkynet, PubKey: localPK, Port: routing.Port(port)}
				if sl, lerr := appnet.ListenContext(serveCtx, addr); lerr == nil {
					mgr.AddListener(serveCtx, sl)
					log.Debug("voice: skynet signaling listener up")
					return
				}
			}
			time.Sleep(time.Second)
		}
	}()

	v.pushCloseStack("voice", func() error { cancel(); return nil })
	log.WithField("port", port).Info("voice: 1:1 call manager up (dmsg+skynet signaling)")
	return nil
}

// micOrSilence opens a call's microphone. When it does not open, the call
// takes fallback, or sends silence and records why when fallback is nil.
func micOrSilence(open func() (skycall.Source, error), fallback func() skycall.Source, log *logging.Logger) skycall.Source {
	s, err := open()
	if err == nil {
		return s
	}
	if fallback != nil {
		log.WithError(err).Warn("voice: audio capture unavailable — the ui2 page's microphone carries the call, silence until it attaches")
		return fallback()
	}
	log.WithError(err).Warn("voice: audio capture unavailable — using silence (call still connects)")
	return skycall.UnavailableSource{Err: err}
}

// speakerOrNull opens a call's speaker. When it does not open, the call takes
// fallback, or drops the peer's audio and records why when fallback is nil.
func speakerOrNull(open func() (skycall.Sink, error), fallback func() skycall.Sink, log *logging.Logger) skycall.Sink {
	s, err := open()
	if err == nil {
		return s
	}
	if fallback != nil {
		log.WithError(err).Warn("voice: audio playback unavailable — the ui2 page plays the call when it attaches")
		return fallback()
	}
	log.WithError(err).Warn("voice: audio playback unavailable — the peer will not be heard (call still connects)")
	return skycall.UnavailableSink{Err: err}
}
