package visor

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/transport"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

type ui2TransportPortAPI struct {
	ui2FakeAPI
	public bool
	port   int
}

func (a *ui2TransportPortAPI) GetIsPublic() bool { return a.public }

func (a *ui2TransportPortAPI) TransportTypes() ([]string, error) { return []string{"stcpr"}, nil }

func (a *ui2TransportPortAPI) Transports([]string, []cipher.PubKey, bool) ([]*visorapi.TransportSummary, error) {
	return nil, nil
}

func (a *ui2TransportPortAPI) GetPersistentTransports() ([]transport.PersistentTransports, error) {
	return nil, nil
}

func (a *ui2TransportPortAPI) GetRuntimeConfig() ([]byte, error) {
	return []byte(fmt.Sprintf(`{"transport":{"transport_port":%d}}`, a.port)), nil
}

func (a *ui2TransportPortAPI) SetConfigFields(fields map[string]json.RawMessage) ([]visorapi.ConfigFieldChange, error) {
	return nil, json.Unmarshal(fields["transport.transport_port"], &a.port)
}

func TestUI2TransportPort(t *testing.T) {
	api := &ui2TransportPortAPI{public: true}
	base := newUI2FakeServer(t, api)
	form := "application/x-www-form-urlencoded"

	_, body := ui2HX(t, http.MethodGet, base+"/transports", "", "")
	require.Contains(t, body, `name="port"`)
	require.Contains(t, body, "set a transport port here and forward it")

	_, body = ui2HX(t, http.MethodPut, base+"/transports/port", form, url.Values{"port": {"7800"}}.Encode())
	require.Equal(t, 7800, api.port)
	require.Contains(t, body, "forward port 7800, both TCP and UDP")
	require.Contains(t, body, "Restart the visor to use the new port")

	code, _ := ui2HX(t, http.MethodPut, base+"/transports/port", form, url.Values{"port": {"70000"}}.Encode())
	require.Equal(t, http.StatusBadRequest, code)
	require.Equal(t, 7800, api.port)

	api.public = false
	_, body = ui2HX(t, http.MethodGet, base+"/transports", "", "")
	require.NotContains(t, body, "forward port 7800")
}

// ui2PhoneTransportsAPI is a visor that keeps its config from the hypervisor.
type ui2PhoneTransportsAPI struct {
	ui2TransportPortAPI
	autoconnect bool
}

func (a *ui2PhoneTransportsAPI) GetRuntimeConfig() ([]byte, error) {
	return nil, errors.New("rpc: can't find method app-visor.GetRuntimeConfig")
}

func (a *ui2PhoneTransportsAPI) Summary() (*visorapi.Summary, error) {
	return &visorapi.Summary{PublicAutoconnect: a.autoconnect}, nil
}

func (a *ui2PhoneTransportsAPI) SetPublicAutoconnect(on bool) error {
	a.autoconnect = on
	return nil
}

func TestUI2TransportsPhoneAutoconnect(t *testing.T) {
	api := &ui2PhoneTransportsAPI{autoconnect: true}
	api.public = true
	base := newUI2FakeServer(t, api)
	form := "application/x-www-form-urlencoded"
	autoconnectOn := regexp.MustCompile(`aria-checked="true"[^>]*/transports/autoconnect"`)

	_, body := ui2HX(t, http.MethodGet, base+"/transports", "", "")
	require.Regexp(t, autoconnectOn, body)
	require.NotContains(t, body, `name="port"`)
	require.NotContains(t, body, "set a transport port here and forward it")

	_, body = ui2HX(t, http.MethodPut, base+"/transports/autoconnect", form, "")
	require.False(t, api.autoconnect)
	require.NotRegexp(t, autoconnectOn, body)

	_, body = ui2HX(t, http.MethodPut, base+"/transports/autoconnect", form, url.Values{"on": {"1"}}.Encode())
	require.True(t, api.autoconnect)
	require.Regexp(t, autoconnectOn, body)
}
