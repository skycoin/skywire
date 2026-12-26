package api

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/disc"
	"github.com/skycoin/skywire/pkg/dmsg/discovery/store"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
)

func deleteEntryFrom(t *testing.T, api *API, remoteAddr string, entry *disc.Entry) int {
	t.Helper()
	r := httptest.NewRequest(http.MethodDelete, "/dmsg-discovery/entry", bytes.NewReader([]byte(toJSON(t, entry))))
	r.Header.Set("Content-Type", "application/json")
	r.RemoteAddr = remoteAddr
	rr := httptest.NewRecorder()
	api.Handler.ServeHTTP(rr, r)
	return rr.Code
}

// TestDelEntryOnlyByOwner sends an entry back as the public lookup returns it.
func TestDelEntryOnlyByOwner(t *testing.T) {
	ctx := context.Background()
	db := store.NewMock()
	api := newAPI(db)
	pk, sk := cipher.GenerateKeyPair()
	other, _ := cipher.GenerateKeyPair()
	entry := signedClientEntryAtSeq(t, pk, sk, 5)
	require.NoError(t, db.SetEntry(ctx, entry, 0))
	stored, err := db.Entry(ctx, pk)
	require.NoError(t, err)

	const web = "203.0.113.7:4000"
	require.Equal(t, http.StatusUnprocessableEntity, deleteEntryFrom(t, api, web, stored))
	require.Equal(t, http.StatusUnprocessableEntity, deleteEntryFrom(t, api, other.Hex()+":4000", stored))
	require.Equal(t, http.StatusUnprocessableEntity, deleteEntryFrom(t, api, web, signedClientEntryAtSeq(t, pk, sk, 4)))
	old := signedClientEntryAtSeq(t, pk, sk, 6)
	old.Timestamp = time.Now().Add(-time.Hour).UnixNano()
	require.NoError(t, old.Sign(sk))
	require.Equal(t, http.StatusUnprocessableEntity, deleteEntryFrom(t, api, web, old))
	_, err = db.Entry(ctx, pk)
	require.NoError(t, err, "the entry must still be there")

	// An older visor sends its stored entry over dmsg, under its own key.
	require.Equal(t, http.StatusOK, deleteEntryFrom(t, api, pk.Hex()+":4000", stored))
	_, err = db.Entry(ctx, pk)
	require.ErrorIs(t, err, disc.ErrKeyNotFound)

	// Over plain HTTP a newer signed iteration proves the key.
	require.NoError(t, db.SetEntry(ctx, entry, 0))
	require.Equal(t, http.StatusOK, deleteEntryFrom(t, api, web, signedClientEntryAtSeq(t, pk, sk, 6)))
}

// TestServerTypeIsNotTakenFromTheEntry covers both ways an entry arrives.
func TestServerTypeIsNotTakenFromTheEntry(t *testing.T) {
	ctx := context.Background()
	for _, claimed := range []string{"", dmsg.DefaultOfficialDmsgServerType, "secret"} {
		for _, listed := range []bool{false, true} {
			for _, passphrase := range []string{"", "secret"} {
				for _, overCXO := range []bool{false, true} {
					db := store.NewMock()
					api := newAPI(db)
					api.authPassphrase = passphrase
					pk, sk := cipher.GenerateKeyPair()
					api.OfficialServers[pk.Hex()] = listed
					entry := signedDualEntry(t, pk, sk, 0, "1.2.3.4:8081")
					entry.Server.ServerType = claimed
					require.NoError(t, entry.Sign(sk))
					if overCXO {
						api.IngestEntryFromCXO(ctx, entry, pk)
					} else {
						rr := do(api, http.MethodPost, "/dmsg-discovery/entry/", []byte(toJSON(t, entry)))
						require.Equal(t, http.StatusOK, rr.Code)
					}
					stored, err := db.Entry(ctx, pk)
					require.NoError(t, err)
					want := dmsg.DefaultCommunityDmsgServerType
					if listed || (passphrase != "" && claimed == passphrase) {
						want = dmsg.DefaultOfficialDmsgServerType
					}
					require.Equal(t, want, stored.Server.ServerType,
						"claimed %q listed %v passphrase %q cxo %v", claimed, listed, passphrase, overCXO)
				}
			}
		}
	}
}

func TestIngestEntryFromCXORefusesLoopbackServer(t *testing.T) {
	db := store.NewMock()
	api := newAPI(db)
	api.testMode = false
	pk, sk := cipher.GenerateKeyPair()
	api.IngestEntryFromCXO(context.Background(), signedDualEntry(t, pk, sk, 0, "127.0.0.1:8081"), pk)
	_, err := db.Entry(context.Background(), pk)
	require.ErrorIs(t, err, disc.ErrKeyNotFound)
}
