package chatpage

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

type voiceStub struct {
	Visor
	dialed []cipher.PubKey
}

func (*voiceStub) VoiceActive() ([]string, error)                     { return nil, nil }
func (*voiceStub) VoiceIncoming() ([]string, error)                   { return nil, nil }
func (*voiceStub) VoiceDialing() ([]visorapi.VoiceDialingInfo, error) { return nil, nil }
func (v *voiceStub) VoiceDial(pk cipher.PubKey) (string, error) {
	v.dialed = append(v.dialed, pk)
	return "d1", nil
}

// TestVoiceCallTypedKey calls the key typed under New message, and checks a
// bad key and the visor's own are refused with a text the user can read.
func TestVoiceCallTypedKey(t *testing.T) {
	own, _ := cipher.GenerateKeyPair()
	peer, _ := cipher.GenerateKeyPair()
	visor := &voiceStub{}
	s := &Server{Host: &skychatStub{}}
	call := func(to string) string {
		r := httptest.NewRequest(http.MethodPost, "/x", strings.NewReader(url.Values{"peer": {""}, "to": {to}}.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		s.Voice(w, r, "call", Target{PK: own.Hex(), Visor: visor, Voice: true})
		require.Equal(t, http.StatusOK, w.Code)
		return w.Body.String()
	}
	require.Contains(t, call(""), "A public key has 66 hex characters, this one has 0.")
	body := call(own.Hex())
	require.Contains(t, body, "This is your own public key.")
	require.Contains(t, body, "every 10s", "an error stays long enough to read")
	require.Empty(t, visor.dialed)

	require.Contains(t, call(" "+peer.Hex()+"\n"), "every 2s")
	require.Equal(t, []cipher.PubKey{peer}, visor.dialed)
}
