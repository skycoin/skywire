package visor

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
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
