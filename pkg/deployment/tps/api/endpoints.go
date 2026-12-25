// Package api pkg/deployment/tps/api/endpoints.go c2-net-transport
package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"github.com/google/uuid"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/transport/setup"
	types "github.com/skycoin/skywire/pkg/transport/types"
)

// TransportRequest specifies a transport between two nodes and its type
type TransportRequest struct {
	From cipher.PubKey `json:"from"`
	To   cipher.PubKey `json:"to"`
	Type string        `json:"type"`
}

// UUIDRequest combines target visor and UUID of a transport there
type UUIDRequest struct {
	From cipher.PubKey `json:"from"`
	ID   uuid.UUID     `json:"id"`
}

func (api *API) getTransportRequest(r *http.Request) (TransportRequest, error) {
	var req TransportRequest
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&req); err != nil {
		return TransportRequest{}, err
	}
	if req.From.Null() || req.To.Null() || req.Type == "" {
		return TransportRequest{}, errors.New("from, to and type are required")
	}
	return req, nil
}

func (api *API) getUUIDRequest(r *http.Request) (UUIDRequest, error) {
	var req UUIDRequest
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&req); err != nil {
		return UUIDRequest{}, err
	}
	if req.From.Null() || req.ID == uuid.Nil {
		return UUIDRequest{}, errors.New("from and id are required")
	}
	return req, nil
}

func (api *API) addTransport(w http.ResponseWriter, r *http.Request) {
	req, err := api.getTransportRequest(r)
	if err != nil {
		api.badRequest(w, r, err)
		return
	}
	if req.From == req.To {
		api.badRequest(w, r, fmt.Errorf("source and destination keys are the same"))
		return
	}
	result := &setup.TransportResponse{}
	rpcReq := setup.TransportRequest{RemotePK: req.To, Type: types.Type(req.Type)}
	api.visorResponse(w, r, req.From, "TransportGateway.AddTransport", rpcReq, result)
}

func (api *API) removeTransport(w http.ResponseWriter, r *http.Request) {
	req, err := api.getUUIDRequest(r)
	if err != nil {
		api.badRequest(w, r, err)
		return
	}
	result := &setup.BoolResponse{}
	rpcReq := setup.UUIDRequest{ID: req.ID}
	api.visorResponse(w, r, req.From, "TransportGateway.RemoveTransport", rpcReq, result)
}

func (api *API) getTransports(w http.ResponseWriter, r *http.Request) {
	pkParam := r.PathValue("pk")
	var pk cipher.PubKey
	if err := pk.UnmarshalText([]byte(pkParam)); err != nil {
		api.badRequest(w, r, err)
		return
	}

	result := &[]setup.TransportResponse{}
	rpcReq := struct{}{}
	api.visorResponse(w, r, pk, "TransportGateway.GetTransports", rpcReq, result)
}
