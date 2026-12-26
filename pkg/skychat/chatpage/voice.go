// Package chatpage pkg/skychat/chatpage/voice.go c4-app-chat
package chatpage

import (
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/visor/ui2"
)

// VoiceRoutes are the voice strip's URLs under visors/<pk>/, served by Voice.
var VoiceRoutes = []Route{
	{http.MethodGet, "chat/voice", ""},
	{http.MethodGet, "chat/voice/ring", "ring"},
	{http.MethodPost, "chat/voice/call", "call"},
	{http.MethodPost, "chat/voice/answer", "answer"},
	{http.MethodPost, "chat/voice/decline", "decline"},
	{http.MethodPost, "chat/voice/hangup", "hangup"},
	{http.MethodPost, "chat/voice/mute", "mute"},
}

// voiceDisabledText is the text of pkg/visor ErrVoiceDisabled, which an RPC
// hop turns into a plain error.
const voiceDisabledText = "voice: disabled (no dmsg)"

var errCallOwnKey = errors.New("this is your own public key, call the key of another visor")

// voiceFrom reads the strip's state carried by a request.
func voiceFrom(r *http.Request, pk string) ui2.Voice {
	v := ui2.Voice{
		PK:      pk,
		Peer:    r.FormValue("peer"),
		CanCall: r.FormValue("mode") != "groups" && r.FormValue("peer") != pk,
		Call:    r.FormValue("call"),
		Mic:     r.FormValue("mic") == "1",
		Spk:     r.FormValue("spk") == "1",
	}
	v.Since, _ = strconv.ParseInt(r.FormValue("since"), 10, 64) //nolint:errcheck
	var peer cipher.PubKey
	if v.Peer != "" && peer.Set(v.Peer) != nil {
		v.Peer = ""
	}
	return v
}

// VoiceState fills the calls. A new active call starts the timer and clears
// the mute buttons.
func VoiceState(api Visor, v ui2.Voice) ui2.Voice {
	active, err := api.VoiceActive()
	if err != nil {
		if err.Error() == voiceDisabledText {
			v.Off = true
		} else {
			v.Err = err.Error()
		}
		return v
	}
	now := time.Now().Unix()
	switch {
	case len(active) == 0:
		v.Call, v.Since, v.Mic, v.Spk = "", 0, false, false
	case active[0] != v.Call || v.Since == 0:
		v.Call, v.Since, v.Mic, v.Spk = active[0], now, false, false
	}
	if v.Call != "" {
		v.Secs = max(now-v.Since, 0)
	}
	if in, err := api.VoiceIncoming(); err == nil {
		for _, s := range in {
			v.Incoming = append(v.Incoming, ui2.ParseVoiceRing(s))
		}
	}
	if ds, err := api.VoiceDialing(); err == nil {
		v.Dialing = ds
	}
	if len(v.Incoming)+len(v.Dialing) > 0 {
		v.Names = contactBookNames(api)
	}
	return v
}

// Voice runs the voice strip action op for the chat t.
func (s *Server) Voice(w http.ResponseWriter, r *http.Request, op string, t Target) {
	answerDeadline(w)
	v := voiceFrom(r, t.PK)
	if !t.Voice {
		v.Off = true
	}
	if op == "ring" {
		if !v.Off {
			v = VoiceState(t.Visor, v)
		}
		s.render(w, r, ui2.ChatVoicePopup(v))
		return
	}
	if v.Off {
		s.render(w, r, ui2.ChatVoice(v))
		return
	}
	api := t.Visor
	id := r.FormValue("call_id")
	var err error
	switch op {
	case "call":
		peer := v.Peer
		if peer == "" {
			peer = r.FormValue("to")
		}
		var pk cipher.PubKey
		if pk, _, err = pkFieldParse(peer); err == nil {
			if pk.Hex() == t.PK {
				err = errCallOwnKey
			} else {
				_, err = api.VoiceDial(pk)
			}
		}
	case "answer":
		err = api.VoiceAnswer(id)
	case "decline":
		err = api.VoiceDecline(id)
	case "hangup":
		err = api.VoiceHangup(id)
	case "mute":
		err = api.VoiceMute(id, v.Mic, v.Spk)
	}
	v = VoiceState(api, v)
	if err != nil && !v.Off {
		v.Err = s.errorText(r, err)
	}
	s.render(w, r, ui2.ChatVoice(v))
}
