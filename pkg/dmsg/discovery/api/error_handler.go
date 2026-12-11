// Package api pkg/dmsg/discovery/api/error_handler.go c3-net-discovery
package api

import (
	"errors"
	"net/http"

	"github.com/skycoin/skywire/pkg/dmsg/disc"
	"github.com/skycoin/skywire/pkg/httputil"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/pqbinding"
)

var apiErrors = map[error]func() (int, string){

	disc.ErrKeyNotFound: func() (int, string) {
		return http.StatusNotFound, disc.ErrKeyNotFound.Error()
	},

	disc.ErrUnexpected: func() (int, string) {
		return http.StatusInternalServerError, disc.ErrUnexpected.Error()
	},

	disc.ErrUnauthorized: func() (int, string) {
		return http.StatusUnauthorized, disc.ErrUnauthorized.Error()
	},

	disc.ErrBadInput: func() (int, string) {
		return http.StatusBadRequest, disc.ErrBadInput.Error()
	},

	disc.ErrPQBindingConflict: func() (int, string) {
		return http.StatusConflict, disc.ErrPQBindingConflict.Error()
	},

	pqbinding.ErrRebindStale:             pqRebindError(http.StatusConflict, pqbinding.ErrRebindStale),
	pqbinding.ErrRebindRecoveryKey:       pqRebindError(http.StatusForbidden, pqbinding.ErrRebindRecoveryKey),
	pqbinding.ErrRebindRecoveryAlgorithm: pqRebindError(http.StatusUnprocessableEntity, pqbinding.ErrRebindRecoveryAlgorithm),
	pqbinding.ErrRecoveryAlgorithm:       pqRebindError(http.StatusUnprocessableEntity, pqbinding.ErrRecoveryAlgorithm),
	pqbinding.ErrRebindRecoveryReused:    pqRebindError(http.StatusUnprocessableEntity, pqbinding.ErrRebindRecoveryReused),
	pqbinding.ErrRebindSignature:         pqRebindError(http.StatusUnprocessableEntity, pqbinding.ErrRebindSignature),
	pqbinding.ErrRebindPK:                pqRebindError(http.StatusUnprocessableEntity, pqbinding.ErrRebindPK),
	pqbinding.ErrSignature:               pqRebindError(http.StatusUnprocessableEntity, pqbinding.ErrSignature),
	pqbinding.ErrMLDSASignature:          pqRebindError(http.StatusUnprocessableEntity, pqbinding.ErrMLDSASignature),
	pqbinding.ErrLabel:                   pqRebindError(http.StatusUnprocessableEntity, pqbinding.ErrLabel),
	pqbinding.ErrKeySize:                 pqRebindError(http.StatusUnprocessableEntity, pqbinding.ErrKeySize),
}

func (a *API) handleError(w http.ResponseWriter, r *http.Request, e error) {
	var (
		code int
		msg  string
	)

	if _, ok := e.(disc.EntryValidationError); ok {
		code = http.StatusUnprocessableEntity
		msg = e.Error()
	} else if httputil.BodyTooLarge(e) {
		code = http.StatusRequestEntityTooLarge
		msg = http.StatusText(code)
	} else {
		f := func() (int, string) { return http.StatusInternalServerError, disc.ErrUnexpected.Error() }
		for target, handler := range apiErrors {
			if errors.Is(e, target) {
				f = handler
				break
			}
		}
		code, msg = f()
	}

	logAPIError(a.log(r), code, e)

	httputil.WriteJSON(w, r, code, disc.HTTPMessage{Code: code, Message: msg})
}

// logAPIError records a rejected request at a level that matches whose fault
// it is.
//
// A 4xx is the remote peer's mistake and the response already tells it so;
// the discovery has nothing to act on. Logging those at warn let any peer
// fill this service's log at warn just by re-posting a stale entry — the 422
// "sequence field of new entry is not sequence of old entry" alone ran at ~88
// per two minutes in production, drowning the warnings that do mean something
// is wrong here. A 5xx is this service's own failure and stays at warn. A 404
// is the ordinary answer to a lookup for a key that was never registered, so
// it stays unlogged.
func logAPIError(log logging.FieldLogger, code int, e error) {
	switch {
	case code == http.StatusNotFound:
		// A miss is a normal answer, not an error worth a line.
	case code >= http.StatusInternalServerError:
		log.Warnf("%d: %s", code, e)
	default:
		log.Debugf("%d: %s", code, e)
	}
}

// pqRebindError answers a refused rebind with code and the error's own text,
// which disc maps back to the same error on the client.
func pqRebindError(code int, e error) func() (int, string) {
	return func() (int, string) { return code, e.Error() }
}
