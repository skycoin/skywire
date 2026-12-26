// Package chatpage pkg/skychat/chatpage/render.go c4-app-chat
package chatpage

import (
	"bytes"
	"errors"
	"hash/fnv"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/a-h/templ"

	"github.com/skycoin/skywire/pkg/visor/ui2"
)

// render writes the components in order, the first one the page or the
// fragment and any later ones out of band swaps.
func (s *Server) render(w http.ResponseWriter, r *http.Request, cs ...templ.Component) {
	b, ok := s.renderBytes(w, r, cs...)
	if !ok {
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(b) //nolint:errcheck,gosec
}

// answerTimeout bounds an answer that waits on another visor. A server's 10 s
// WriteTimeout would drop it, and the browser would send the request again.
const answerTimeout = 2 * time.Minute

func answerDeadline(w http.ResponseWriter) {
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(answerTimeout)) //nolint:errcheck
}

// failedHeader marks the answer to a message that was not sent, so the page
// keeps what was typed (ui2.js).
const failedHeader = "X-Chat-Failed"

// renderFailed renders c with a toast that says why the message was not sent.
func (s *Server) renderFailed(w http.ResponseWriter, r *http.Request, err error, c templ.Component) {
	w.Header().Set(failedHeader, "1")
	s.render(w, r, c, ui2.Toast(s.errorText(r, err), true))
}

func (s *Server) renderBytes(w http.ResponseWriter, r *http.Request, cs ...templ.Component) ([]byte, bool) {
	ctx := s.Host.PageContext(r)
	var buf bytes.Buffer
	for _, c := range cs {
		if err := c.Render(ctx, &buf); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return nil, false
		}
	}
	return buf.Bytes(), true
}

// PollHashHeader carries the hash of a polled region's response. The page
// sends back the last one it showed and an unchanged poll gets 204, no swap
// (ui2.js).
const PollHashHeader = "X-UI2-Hash"

// renderPolled renders like render, but answers 204 when the response is the
// one the page already shows.
func (s *Server) renderPolled(w http.ResponseWriter, r *http.Request, cs ...templ.Component) {
	b, ok := s.renderBytes(w, r, cs...)
	if !ok {
		return
	}
	h := fnv.New64a()
	_, _ = h.Write(b) //nolint:errcheck,gosec // a hash never fails to write
	sum := strconv.FormatUint(h.Sum64(), 36)
	w.Header().Set(PollHashHeader, sum)
	w.Header().Set("Cache-Control", "no-store")
	if r.Header.Get(PollHashHeader) == sum {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(b) //nolint:errcheck,gosec
}

// text translates key for the request's language.
func (s *Server) text(r *http.Request, key string) string {
	return ui2.T(s.Host.PageContext(r), key)
}

type pageError string

func (e pageError) Error() string { return string(e) }

const (
	errUnknownAction    = pageError("unknown action")
	errNothingChosen    = pageError("nothing chosen")
	errNothingToForward = pageError("nothing to forward")
)

// UnavailableError is a visor whose chat this page cannot reach at all, such
// as one too old to serve it. The page shows it in place of the chat.
type UnavailableError string

func (e UnavailableError) Error() string { return string(e) }

var errorKeys = []struct {
	err error
	key string
}{
	{errUnknownAction, "ui2.errors.unknown-action"},
	{errCallOwnKey, "ui2.chat.call-own-key"},
	{errNothingChosen, "ui2.errors.nothing-chosen"},
	{errNothingToForward, "ui2.errors.nothing-to-forward"},
	{ui2.ErrBadReplyReference, "ui2.errors.bad-reply"},
}

// errorText is err as the page shows it, translated when the page made it.
func (s *Server) errorText(r *http.Request, err error) string {
	if err == nil {
		return ""
	}
	var pkErr pkFieldError
	if errors.As(err, &pkErr) {
		return ui2.T(s.Host.PageContext(r), pkErr.Key, pkErr.Args...)
	}
	for _, e := range errorKeys {
		if errors.Is(err, e.err) {
			return s.text(r, e.key)
		}
	}
	return err.Error()
}

// EmbedRequested is whether the page asked for the chrome-less view a desk
// window frames (?embed=1). For an htmx request it is the page that sent it.
func EmbedRequested(r *http.Request) bool {
	if r.URL.Query().Get("embed") == "1" {
		return true
	}
	cur, err := url.Parse(r.Header.Get("HX-Current-URL"))
	return err == nil && cur.Query().Get("embed") == "1"
}

// embedLocation is loc with embed=1 added when r is chrome-less.
func embedLocation(r *http.Request, loc string) string {
	if !EmbedRequested(r) {
		return loc
	}
	u, err := url.Parse(loc)
	if err != nil || u.Query().Get("embed") == "1" {
		return loc
	}
	q := u.Query()
	q.Set("embed", "1")
	u.RawQuery = q.Encode()
	return u.String()
}
