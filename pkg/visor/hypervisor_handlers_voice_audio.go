// Package visor pkg/visor/hypervisor_handlers_voice_audio.go c3-vis-core
// Mic and speaker streams of raw mono int16 PCM at call.SampleRate, local visor only, for
// apps that own the audio device. A wrong rate is silent corruption.
package visor

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net/http"
	"sync"
	"time"

	"github.com/skycoin/skywire/pkg/httputil"
	skycall "github.com/skycoin/skywire/pkg/skychat/call"
)

// voiceAudioIOTimeout bounds one read or write before it is re-armed, so a stalled peer
// errors out instead of parking the handler.
const voiceAudioIOTimeout = 30 * time.Second

// voiceAudioChunkFrames is how many 20 ms frames one write carries, to keep the syscall
// rate low within what a jitter buffer absorbs.
const voiceAudioChunkFrames = 2

// voiceBridge returns the local visor's host-app audio device, or writes why there is
// none and returns nil.
func (hv *Hypervisor) voiceBridge(w http.ResponseWriter, r *http.Request, ctx *httpCtx) *skycall.Bridge {
	if ctx.remote {
		httputil.WriteJSON(w, r, http.StatusBadRequest,
			map[string]string{"error": "voice audio is local to this visor"})
		return nil
	}
	if hv.visor == nil {
		httputil.WriteJSON(w, r, http.StatusServiceUnavailable,
			map[string]string{"error": ErrVoiceDisabled.Error()})
		return nil
	}
	bridge := hv.visor.VoiceAudioBridge()
	// Off Android the bridge only stands in for a device that did not open.
	if bridge == nil || (!voiceAudioBridged() && !bridge.Live()) {
		httputil.WriteJSON(w, r, http.StatusServiceUnavailable,
			map[string]string{"error": "this visor uses its own audio device"})
		return nil
	}
	return bridge
}

// postVoiceMic takes the host app's microphone as int16 PCM until the body closes or the
// stream stalls past the deadline.
func (hv *Hypervisor) postVoiceMic() http.HandlerFunc {
	return hv.withCtx(hv.visorCtx, func(w http.ResponseWriter, r *http.Request, ctx *httpCtx) {
		bridge := hv.voiceBridge(w, r, ctx)
		if bridge == nil {
			return
		}
		defer func() { _ = r.Body.Close() }() //nolint:errcheck
		if voiceAudioFromPage(r) && !hv.voiceAudioHold.pageHolds() {
			writeVoiceAudioHeld(w, r)
			return
		}

		rc := http.NewResponseController(w)
		buf := make([]byte, skycall.FrameSamples*2*voiceAudioChunkFrames)
		pcm := make([]int16, len(buf)/2)
		// Carry an odd byte to the next read. Dropping it would misalign every later sample and
		// turn the call into noise.
		pending := 0

		for {
			if err := rc.SetReadDeadline(time.Now().Add(voiceAudioIOTimeout)); err != nil {
				// A transport without deadline control still works; it just
				// re-inherits the server's own (much shorter) ReadTimeout.
				hv.log(r).WithError(err).Debug("voice mic: could not extend read deadline")
			}
			n, err := r.Body.Read(buf[pending:])
			if total := pending + n; total > 0 {
				samples := total / 2
				for i := range pcm[:samples] {
					pcm[i] = int16(binary.LittleEndian.Uint16(buf[i*2:])) //nolint:gosec // LE bit reinterpretation
				}
				bridge.Push(pcm[:samples])
				pending = total % 2
				// The bounds always hold and are stated for readers and the analyser.
				if last := total - 1; pending == 1 && last >= 0 && last < len(buf) {
					buf[0] = buf[last]
				}
			}
			if err != nil {
				if !errors.Is(err, io.EOF) {
					hv.log(r).WithError(err).Debug("voice mic: stream ended")
				}
				httputil.WriteJSON(w, r, http.StatusOK, map[string]bool{"ok": true})
				return
			}
			if r.Context().Err() != nil {
				return
			}
		}
	})
}

// getVoiceSpeaker streams call audio as int16 PCM at the frame rate. Silence is sent too,
// so playback does not underrun or seem dead.
func (hv *Hypervisor) getVoiceSpeaker() http.HandlerFunc {
	return hv.withCtx(hv.visorCtx, func(w http.ResponseWriter, r *http.Request, ctx *httpCtx) {
		bridge := hv.voiceBridge(w, r, ctx)
		if bridge == nil {
			return
		}
		flusher, ok := w.(http.Flusher)
		if !ok {
			http.Error(w, "streaming unsupported", http.StatusInternalServerError)
			return
		}
		held, release, ok := hv.voiceAudioHold.speaker(r.Context(), voiceAudioFromPage(r))
		if !ok {
			writeVoiceAudioHeld(w, r)
			return
		}
		defer release()

		rc := http.NewResponseController(w)
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Cache-Control", "no-store")
		// Defeat proxy buffering: held-back audio is worse than dropped audio.
		w.Header().Set("X-Accel-Buffering", "no")
		w.WriteHeader(http.StatusOK)
		flusher.Flush()

		pcm := make([]int16, skycall.FrameSamples*voiceAudioChunkFrames)
		buf := make([]byte, len(pcm)*2)
		tick := time.NewTicker(
			time.Duration(len(pcm)) * time.Second / time.Duration(skycall.SampleRate))
		defer tick.Stop()

		for {
			select {
			case <-held.Done():
				return
			case <-tick.C:
			}
			bridge.Pull(pcm)
			for i, s := range pcm {
				binary.LittleEndian.PutUint16(buf[i*2:], uint16(s)) //nolint:gosec // LE bit reinterpretation
			}
			if err := rc.SetWriteDeadline(time.Now().Add(voiceAudioIOTimeout)); err != nil {
				hv.log(r).WithError(err).Debug("voice speaker: could not extend write deadline")
			}
			if _, err := w.Write(buf); err != nil {
				return
			}
			flusher.Flush()
		}
	})
}

// voiceAudioHolders gives a call's audio to one client. The host app ends a browser page's
// speaker stream, and a second page is refused.
type voiceAudioHolders struct {
	mu   sync.Mutex
	apps int
	page *voicePageHold
}

// voicePageHold is the browser page that holds the audio.
type voicePageHold struct{ cancel context.CancelFunc }

// speaker claims playback for a page or an app. The returned context ends
// when an app takes the audio from the page.
func (h *voiceAudioHolders) speaker(ctx context.Context, page bool) (context.Context, func(), bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !page {
		h.apps++
		if h.page != nil {
			h.page.cancel()
			h.page = nil
		}
		return ctx, func() {
			h.mu.Lock()
			h.apps--
			h.mu.Unlock()
		}, true
	}
	if h.apps > 0 || h.page != nil {
		return nil, nil, false
	}
	pctx, cancel := context.WithCancel(ctx)
	hold := &voicePageHold{cancel: cancel}
	h.page = hold
	return pctx, func() {
		h.mu.Lock()
		if h.page == hold {
			h.page = nil
		}
		h.mu.Unlock()
		cancel()
	}, true
}

// pageHolds reports whether a page holds playback, which a page's microphone
// needs before it is taken.
func (h *voiceAudioHolders) pageHolds() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.page != nil
}

// voiceAudioFromPage reports whether ui2.js sent the request rather than the
// host app.
func voiceAudioFromPage(r *http.Request) bool { return r.URL.Query().Get("page") == "1" }

func writeVoiceAudioHeld(w http.ResponseWriter, r *http.Request) {
	httputil.WriteJSON(w, r, http.StatusConflict,
		map[string]string{"error": "another client holds this visor's call audio"})
}
