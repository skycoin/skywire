// Package commands cmd/apps/skychat/commands/voice.go c4-app-chat
//
// HTTP proxy for 1:1 voice calls to the visor's Voice* RPC. Audio and calls live in the visor.
// Calls must be answered explicitly, and it needs --pair-enable.
package commands

import (
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"

	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

// registerVoiceHTTPHandlers wires the exact /voice paths, or nothing without --pair-enable.
func registerVoiceHTTPHandlers(mux *http.ServeMux) {
	if !pairEnable {
		return
	}
	mux.HandleFunc("/voice/call", requireAuthFunc(voiceCallHandler()))
	mux.HandleFunc("/voice/answer", requireAuthFunc(voiceActionHandler(func(c visorapi.API, id string) error { return c.VoiceAnswer(id) })))
	mux.HandleFunc("/voice/decline", requireAuthFunc(voiceActionHandler(func(c visorapi.API, id string) error { return c.VoiceDecline(id) })))
	mux.HandleFunc("/voice/hangup", requireAuthFunc(voiceActionHandler(func(c visorapi.API, id string) error { return c.VoiceHangup(id) })))
	mux.HandleFunc("/voice/mute", requireAuthFunc(voiceMuteHandler()))
	mux.HandleFunc("/voice/active", requireAuthFunc(voiceListHandler("VoiceActive", func(c visorapi.API) ([]string, error) { return c.VoiceActive() })))
	mux.HandleFunc("/voice/incoming", requireAuthFunc(voiceListHandler("VoiceIncoming", func(c visorapi.API) ([]string, error) { return c.VoiceIncoming() })))
	mux.HandleFunc("/voice/dialing", requireAuthFunc(voiceDialingHandler()))
	mux.HandleFunc("/voice/ringback", requireAuthFunc(voiceDialRingbackHandler()))
	mux.HandleFunc("/voice/my-ringback", requireAuthFunc(voiceMyRingbackHandler()))
	mux.HandleFunc("/voice/levels", requireAuthFunc(voiceLevelsHandler()))
	mux.HandleFunc("/voice/audio", requireAuthFunc(voiceAudioHandler()))
	mux.HandleFunc("/voice/devices", requireAuthFunc(voiceDevicesHandler()))
}

// voiceRPCDown reports whether the visor RPC is unavailable and, if so, writes a
// 503 so the UI hides the call controls.
func voiceRPCDown(w http.ResponseWriter) bool {
	if !pairRPCAlive() {
		http.Error(w, "voice disabled (visor RPC unavailable)", http.StatusServiceUnavailable)
		return true
	}
	return false
}

// voiceErrStatus maps a proxied voice error to a status: a disabled voice
// manager (no dmsg / no audio) → 503 so the UI degrades; anything else → 502.
func voiceErrStatus(err error) int {
	if err != nil && strings.Contains(err.Error(), "disabled") {
		return http.StatusServiceUnavailable
	}
	return http.StatusBadGateway
}

// voiceCallHandler serves POST /voice/call {peer} → {call_id}. Blocks (via the
// visor) until the callee answers or the dial fails.
func voiceCallHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if voiceRPCDown(w) {
			return
		}
		if r.Method != http.MethodPost {
			http.Error(w, "POST only", http.StatusMethodNotAllowed)
			return
		}
		var body struct {
			Peer string `json:"peer"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, "invalid body: "+err.Error(), http.StatusBadRequest)
			return
		}
		peer, err := parsePK(body.Peer)
		if err != nil {
			http.Error(w, "invalid peer pk: "+err.Error(), http.StatusBadRequest)
			return
		}
		var callID string
		// Use Dial and not Call, as a ring outlasts this server's 10s write timeout.
		if err := pairRPCCall("VoiceDial", func(c visorapi.API) error {
			id, e := c.VoiceDial(peer)
			callID = id
			return e
		}); err != nil {
			http.Error(w, err.Error(), voiceErrStatus(err))
			return
		}
		// Note the peer now, as VoiceActive returns only ids and the call log needs who we called.
		noteOutgoingCall(callID, body.Peer)
		writeJSON(w, map[string]string{"call_id": callID})
	}
}

// voiceActionHandler serves POST {call_id} → {ok:true} for answer/decline/hangup.
func voiceActionHandler(action func(c visorapi.API, callID string) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if voiceRPCDown(w) {
			return
		}
		if r.Method != http.MethodPost {
			http.Error(w, "POST only", http.StatusMethodNotAllowed)
			return
		}
		var body struct {
			CallID string `json:"call_id"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, "invalid body: "+err.Error(), http.StatusBadRequest)
			return
		}
		if strings.TrimSpace(body.CallID) == "" {
			http.Error(w, "call_id required", http.StatusBadRequest)
			return
		}
		if err := pairRPCCall("VoiceAction", func(c visorapi.API) error {
			return action(c, body.CallID)
		}); err != nil {
			http.Error(w, err.Error(), voiceErrStatus(err))
			return
		}
		writeJSON(w, map[string]bool{"ok": true})
	}
}

// voiceMuteHandler serves POST /voice/mute {call_id, mic, speaker}.
func voiceMuteHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if voiceRPCDown(w) {
			return
		}
		if r.Method != http.MethodPost {
			http.Error(w, "POST only", http.StatusMethodNotAllowed)
			return
		}
		var body struct {
			CallID  string `json:"call_id"`
			Mic     bool   `json:"mic"`
			Speaker bool   `json:"speaker"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, "invalid body: "+err.Error(), http.StatusBadRequest)
			return
		}
		if strings.TrimSpace(body.CallID) == "" {
			http.Error(w, "call_id required", http.StatusBadRequest)
			return
		}
		if err := pairRPCCall("VoiceMute", func(c visorapi.API) error {
			return c.VoiceMute(body.CallID, body.Mic, body.Speaker)
		}); err != nil {
			http.Error(w, err.Error(), voiceErrStatus(err))
			return
		}
		writeJSON(w, map[string]bool{"ok": true})
	}
}

// voiceDialingHandler serves GET /voice/dialing for unanswered outgoing calls. They are in no
// other list, and without their id the UI cannot cancel them.
func voiceDialingHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if voiceRPCDown(w) {
			return
		}
		if r.Method != http.MethodGet {
			http.Error(w, "GET only", http.StatusMethodNotAllowed)
			return
		}
		var calls []visorapi.VoiceDialingInfo
		if err := pairRPCCall("VoiceDialing", func(c visorapi.API) error {
			out, e := c.VoiceDialing()
			calls = out
			return e
		}); err != nil {
			http.Error(w, err.Error(), voiceErrStatus(err))
			return
		}
		if calls == nil {
			calls = []visorapi.VoiceDialingInfo{}
		}
		writeJSON(w, calls)
	}
}

// maxRingbackUpload stops a body over call.MaxRingbackSize from being read into memory.
const maxRingbackUpload = 1 << 20

// isNoRingback reports whether a proxied error is the visor saying there is no
// tone to serve — a 404, not a failure.
func isNoRingback(err error) bool {
	return err != nil && strings.Contains(err.Error(), "no ringback tone")
}

// writeRingback serves a tone only as audio. It may be a peer's choice, and anything else on
// this origin would act with the user's session.
func writeRingback(w http.ResponseWriter, tone visorapi.VoiceRingback) {
	mime := strings.ToLower(strings.TrimSpace(tone.Mime))
	if !strings.HasPrefix(mime, "audio/") {
		mime = "application/octet-stream"
	}
	h := w.Header()
	h.Set("Content-Type", mime)
	h.Set("Content-Length", strconv.Itoa(len(tone.Data)))
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "sandbox")
	h.Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(tone.Data) //nolint:errcheck
}

// voiceDialRingbackHandler serves GET /voice/ringback?call=<id>, the peer's tone. It is 404
// until it arrives or if the peer has none, and the page plays its own ring.
func voiceDialRingbackHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if voiceRPCDown(w) {
			return
		}
		if r.Method != http.MethodGet {
			http.Error(w, "GET only", http.StatusMethodNotAllowed)
			return
		}
		callID := strings.TrimSpace(r.URL.Query().Get("call"))
		if callID == "" {
			http.Error(w, "call required", http.StatusBadRequest)
			return
		}
		var tone visorapi.VoiceRingback
		err := pairRPCCall("VoiceDialRingback", func(c visorapi.API) error {
			t, e := c.VoiceDialRingback(callID)
			tone = t
			return e
		})
		if isNoRingback(err) || (err == nil && len(tone.Data) == 0) {
			http.Error(w, "no ringback tone for that call", http.StatusNotFound)
			return
		}
		if err != nil {
			http.Error(w, err.Error(), voiceErrStatus(err))
			return
		}
		writeRingback(w, tone)
	}
}

// voiceMyRingbackHandler serves GET, PUT and DELETE /voice/my-ringback, the tone callers hear.
// ?info=1 returns {set, size, type}, and the visor keeps the tone.
func voiceMyRingbackHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if voiceRPCDown(w) {
			return
		}
		switch r.Method {
		case http.MethodGet:
			var tone visorapi.VoiceRingback
			if err := pairRPCCall("VoiceRingback", func(c visorapi.API) error {
				t, e := c.VoiceRingback()
				tone = t
				return e
			}); err != nil {
				http.Error(w, err.Error(), voiceErrStatus(err))
				return
			}
			if r.URL.Query().Get("info") != "" {
				writeJSON(w, map[string]any{"set": len(tone.Data) > 0, "size": len(tone.Data), "type": tone.Mime})
				return
			}
			if len(tone.Data) == 0 {
				http.Error(w, "no ringback tone set", http.StatusNotFound)
				return
			}
			writeRingback(w, tone)
		case http.MethodPut:
			data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxRingbackUpload))
			if err != nil {
				if errors.As(err, new(*http.MaxBytesError)) {
					http.Error(w, "ringback tone too large (the limit is 1 MB)", http.StatusRequestEntityTooLarge)
					return
				}
				http.Error(w, "read body: "+err.Error(), http.StatusBadRequest)
				return
			}
			if len(data) == 0 {
				http.Error(w, "empty body — DELETE clears the tone", http.StatusBadRequest)
				return
			}
			tone := visorapi.VoiceRingback{Data: data, Mime: r.Header.Get("Content-Type")}
			if err := pairRPCCall("VoiceSetRingback", func(c visorapi.API) error {
				return c.VoiceSetRingback(tone)
			}); err != nil {
				status := voiceErrStatus(err)
				if strings.Contains(err.Error(), "audio format") || strings.Contains(err.Error(), "the limit is") {
					status = http.StatusBadRequest
				}
				http.Error(w, err.Error(), status)
				return
			}
			writeJSON(w, map[string]any{"ok": true, "size": len(data)})
		case http.MethodDelete:
			if err := pairRPCCall("VoiceSetRingback", func(c visorapi.API) error {
				return c.VoiceSetRingback(visorapi.VoiceRingback{})
			}); err != nil {
				http.Error(w, err.Error(), voiceErrStatus(err))
				return
			}
			writeJSON(w, map[string]bool{"ok": true})
		default:
			http.Error(w, "GET, PUT or DELETE", http.StatusMethodNotAllowed)
		}
	}
}

// voiceListHandler serves GET → a JSON array of strings for active/incoming.
// VoiceIncoming entries are formatted "<call-id> from <peer-pk>" by the visor.
func voiceListHandler(op string, list func(c visorapi.API) ([]string, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if voiceRPCDown(w) {
			return
		}
		if r.Method != http.MethodGet {
			http.Error(w, "GET only", http.StatusMethodNotAllowed)
			return
		}
		var ids []string
		if err := pairRPCCall(op, func(c visorapi.API) error {
			out, e := list(c)
			ids = out
			return e
		}); err != nil {
			http.Error(w, err.Error(), voiceErrStatus(err))
			return
		}
		if ids == nil {
			ids = []string{}
		}
		writeJSON(w, ids)
	}
}

// voiceLevelsHandler serves GET /voice/levels?call=<id> → {sent, recv} RMS
// levels (0..1) for the live meter, computed from the call's recent PCM.
func voiceLevelsHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if voiceRPCDown(w) {
			return
		}
		if r.Method != http.MethodGet {
			http.Error(w, "GET only", http.StatusMethodNotAllowed)
			return
		}
		callID := strings.TrimSpace(r.URL.Query().Get("call"))
		if callID == "" {
			http.Error(w, "call required", http.StatusBadRequest)
			return
		}
		var sent, recv []int16
		if err := pairRPCCall("VoiceCallAudio", func(c visorapi.API) error {
			s, rc, e := c.VoiceCallAudio(callID)
			sent, recv = s, rc
			return e
		}); err != nil {
			http.Error(w, err.Error(), voiceErrStatus(err))
			return
		}
		writeJSON(w, map[string]float64{"sent": voiceRMS(sent), "recv": voiceRMS(recv)})
	}
}

// voiceAudioHandler serves GET /voice/audio?call=<id> with recent PCM for the spectrogram. It
// is heavier than levels, so the UI polls it only while that view is open.
func voiceAudioHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if voiceRPCDown(w) {
			return
		}
		if r.Method != http.MethodGet {
			http.Error(w, "GET only", http.StatusMethodNotAllowed)
			return
		}
		callID := strings.TrimSpace(r.URL.Query().Get("call"))
		if callID == "" {
			http.Error(w, "call required", http.StatusBadRequest)
			return
		}
		var sent, recv []int16
		if err := pairRPCCall("VoiceCallAudio", func(c visorapi.API) error {
			s, rc, e := c.VoiceCallAudio(callID)
			sent, recv = s, rc
			return e
		}); err != nil {
			http.Error(w, err.Error(), voiceErrStatus(err))
			return
		}
		if sent == nil {
			sent = []int16{}
		}
		if recv == nil {
			recv = []int16{}
		}
		writeJSON(w, map[string][]int16{"sent": sent, "recv": recv})
	}
}

// voiceRMS returns the RMS amplitude of the tail of pcm, normalized to 0..1 —
// the same computation the hypervisor voice handler uses for its meter.
func voiceRMS(pcm []int16) float64 {
	if len(pcm) == 0 {
		return 0
	}
	const window = 4800 // last ~0.1s @ 48 kHz
	if len(pcm) > window {
		pcm = pcm[len(pcm)-window:]
	}
	var sum float64
	for _, s := range pcm {
		f := float64(s) / 32768.0
		sum += f * f
	}
	return math.Sqrt(sum / float64(len(pcm)))
}

// voiceDevicesHandler serves GET /voice/devices?call=<id> → whether the call
// has a real mic and speaker on this visor, and why not when it has none.
func voiceDevicesHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if voiceRPCDown(w) {
			return
		}
		if r.Method != http.MethodGet {
			http.Error(w, "GET only", http.StatusMethodNotAllowed)
			return
		}
		callID := strings.TrimSpace(r.URL.Query().Get("call"))
		if callID == "" {
			http.Error(w, "call required", http.StatusBadRequest)
			return
		}
		var dev visorapi.VoiceDevices
		if err := pairRPCCall("VoiceCallDevices", func(c visorapi.API) error {
			d, e := c.VoiceCallDevices(callID)
			dev = d
			return e
		}); err != nil {
			http.Error(w, err.Error(), voiceErrStatus(err))
			return
		}
		writeJSON(w, dev)
	}
}
