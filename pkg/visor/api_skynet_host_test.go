package visor

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

func TestSkynetHTTPHost(t *testing.T) {
	pk, _ := cipher.GenerateKeyPair()
	req := visorapi.SkynetHTTPRequest{PK: pk, Port: 80}
	require.Equal(t, pk.Hex()+":80", skynetHTTPHost(req))
	req.Header = map[string]string{"host": "blog." + pk.Hex() + ".skynet"}
	require.Equal(t, "blog."+pk.Hex()+".skynet", skynetHTTPHost(req))
}
