package api

import (
	"bytes"
	"context"
	stdjson "encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/disc"
	"github.com/skycoin/skywire/pkg/dmsg/disc/metrics"
	"github.com/skycoin/skywire/pkg/dmsg/discovery/store"
	"github.com/skycoin/skywire/pkg/logging"
)

// Develop builds of the removed PQ binding post entries with a pq_binding
// object their signature does not cover. The entry is still accepted.
func TestSetEntryAcceptsOldPQBinding(t *testing.T) {
	srv := httptest.NewServer(New(nil, store.NewMock(), metrics.NewEmpty(), true, false, true, "", "", 0).Handler)
	t.Cleanup(srv.Close)
	pk, sk := cipher.GenerateKeyPair()
	srvPK, _ := cipher.GenerateKeyPair()

	entry := disc.NewClientEntry(pk, 0, []cipher.PubKey{srvPK})
	require.NoError(t, entry.Sign(sk))
	raw, err := stdjson.Marshal(entry)
	require.NoError(t, err)
	var m map[string]stdjson.RawMessage
	require.NoError(t, stdjson.Unmarshal(raw, &m))
	m["pq_binding"] = stdjson.RawMessage(`{"version":3,"pk":"` + pk.Hex() + `","mlkem768_pk":"00ff","mldsa65_pk":"11ee","sig":"22dd"}`)
	raw, err = stdjson.Marshal(m)
	require.NoError(t, err)

	resp, err := srv.Client().Post(srv.URL+"/dmsg-discovery/entry/", "application/json", bytes.NewReader(raw))
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	require.Equal(t, http.StatusOK, resp.StatusCode)

	dc := disc.NewHTTP(srv.URL, srv.Client(), logging.MustGetLogger("old_pq_binding_test"))
	got, err := dc.Entry(context.Background(), pk)
	require.NoError(t, err)
	require.NoError(t, got.VerifySignature())
	require.Equal(t, []cipher.PubKey{srvPK}, got.Client.DelegatedServers)
}
