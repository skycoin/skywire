// Package api pkg/deployment/tps/api/utils.go c2-net-transport
package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	rpc "github.com/0magnet/gobrpc"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/httputil"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/skyenv"
)

// visor RPC helpers

func (api *API) visorResponse(w http.ResponseWriter, r *http.Request, pk cipher.PubKey, method string, req, result any) {
	if err := api.callVisorRPC(r.Context(), pk, method, req, result); err != nil {
		api.internalError(w, r, err)
		return
	}
	httputil.WriteJSON(w, r, http.StatusOK, result)
}

// visorCallTimeout bounds one call to a visor, which may have to dial a transport.
const visorCallTimeout = time.Minute

func (api *API) callVisorRPC(ctx context.Context, pk cipher.PubKey, method string, req, result any) error {
	port := skyenv.DmsgTransportSetupPort
	conn, err := api.dmsgC.Dial(ctx, dmsg.Addr{PK: pk, Port: port})
	if err != nil {
		return fmt.Errorf("error dialing remote visor: %w", err)
	}
	if err := conn.SetDeadline(time.Now().Add(visorCallTimeout)); err != nil {
		conn.Close() //nolint:errcheck,gosec
		return err
	}
	client := rpc.NewClient(conn)
	defer client.Close() //nolint:errcheck

	err = client.Call(method, req, result)
	if errors.Is(err, io.EOF) {
		return fmt.Errorf("remote connection closed (visor may not trust current pkey)")
	}
	if err != nil {
		return err
	}
	return nil
}

func (api *API) log(r *http.Request) logging.FieldLogger {
	return httputil.GetLogger(r)
}

// Error handling helpers

// Error is the object returned to the client when there's an error.
type Error struct {
	Error string `json:"error"`
}

func (api *API) internalError(w http.ResponseWriter, r *http.Request, err error) {
	api.writeError(w, r, http.StatusInternalServerError, err)
}

func (api *API) badRequest(w http.ResponseWriter, r *http.Request, err error) {
	api.writeError(w, r, http.StatusBadRequest, err)
}

func (api *API) writeError(w http.ResponseWriter, r *http.Request, status int, err error) {
	api.log(r).WithError(err).WithField("status", http.StatusText(status)).Error()
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(&Error{Error: err.Error()}); err != nil {
		api.log(r).WithError(err).Error("Failed to encode error")
	}
}
