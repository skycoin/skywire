// Package api pkg/dmsg/discovery/api/error_handler.go c3-net-discovery
package api

import (
	"errors"
	"net/http"

	"github.com/skycoin/skywire/pkg/dmsg/disc"
	"github.com/skycoin/skywire/pkg/httputil"
	"github.com/skycoin/skywire/pkg/logging"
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

// logAPIError logs 5xx at warn and other rejections lower, since 4xx are the peer's fault.
// 404s are not logged.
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
