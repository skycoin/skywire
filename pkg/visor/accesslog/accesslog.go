// Package accesslog pkg/visor/accesslog/accesslog.go c1-vis-core
//
// accesslog writes who visits the ports and sites a visor forwards.
package accesslog

import (
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/logging"
)

// Module is the module name of the access lines in the visor's log.
const Module = "forward_access"

// A port or site may write linesBurst lines at once and one more every
// lineInterval. The runtime log holds 300 entries for the whole visor.
const (
	linesBurst      = 20
	lineInterval    = 10 * time.Second
	summaryInterval = time.Minute
)

// textMax bounds a path or a Host name, both chosen by the visitor.
const textMax = 200

// Log writes the access lines. A nil Log writes nothing.
type Log struct {
	log     logging.FieldLogger
	mu      sync.Mutex
	budgets map[site]*budget
}

// Visit is one visitor's use of a forwarded port or a site on port 80.
type Visit struct {
	Port int
	// Vhost is the configured name of a site on port 80, empty for a port.
	Vhost string
	// Host is the site name the visitor asked for, when Vhost takes any name.
	Host      string
	Peer      string // public key in hex, or PeerUnknown
	Transport string // dmsg, skynet, or self for the visor's own proxy
}

// PeerUnknown stands for a visitor without an authenticated key.
const PeerUnknown = "unknown"

// site is what has its own line budget. It holds no text from a visitor.
type site struct {
	port  int
	vhost string
}

// budget is a token bucket, full at linesBurst.
type budget struct {
	lines   float64
	at      time.Time
	leftOut int
	refused int // of leftOut
}

// New returns a Log that writes to log, a logger of module Module.
func New(log logging.FieldLogger) *Log {
	return &Log{log: log, budgets: make(map[site]*budget)}
}

// PeerName is a visitor's key as the lines show it.
func PeerName(pk cipher.PubKey, known bool) string {
	if !known || pk.Null() {
		return PeerUnknown
	}
	return pk.Hex()
}

func (v Visit) fields() logging.Fields {
	f := logging.Fields{"peer": v.Peer, "port": v.Port}
	if v.Transport != "" {
		f["transport"] = v.Transport
	}
	switch {
	case v.Host != "":
		f["vhost"] = textCut(v.Host)
	case v.Vhost != "":
		f["vhost"] = v.Vhost
	}
	return f
}

// ConnEnded writes the line of a connection that carried bytesIn from the
// visitor and bytesOut to it.
func (l *Log) ConnEnded(v Visit, bytesIn, bytesOut int64, duration time.Duration) {
	if l == nil || !l.lineAllowed(v, false) {
		return
	}
	l.log.WithFields(v.fields()).WithFields(logging.Fields{
		"bytes_in": bytesIn, "bytes_out": bytesOut, "duration": durationText(duration),
	}).Info("connection")
}

// Refused writes the line of a visitor a whitelist kept out.
func (l *Log) Refused(v Visit) {
	if l == nil || !l.lineAllowed(v, true) {
		return
	}
	l.log.WithFields(v.fields()).Warn("refused: not on the whitelist")
}

// RequestServe answers req with next and writes the request's line. The query
// string, the headers and the bodies stay out of it.
func (l *Log) RequestServe(v Visit, w http.ResponseWriter, req *http.Request, next http.Handler) {
	if l == nil {
		next.ServeHTTP(w, req)
		return
	}
	start := time.Now()
	method, path := req.Method, pathText(req.URL)
	rw := &responseWriter{ResponseWriter: w}
	returned := false
	// Deferred, as a reverse proxy panics when the visitor leaves early.
	defer func() {
		if !l.lineAllowed(v, false) {
			return
		}
		l.log.WithFields(v.fields()).WithFields(logging.Fields{
			"method": method, "path": path, "status": rw.statusSent(returned),
			"bytes": rw.bytes.Load(), "duration": durationText(time.Since(start)),
		}).Info("request")
	}()
	next.ServeHTTP(rw, req)
	returned = true
}

// RequestHandler is next with a line for each request of v.
func (l *Log) RequestHandler(v Visit, next http.Handler) http.Handler {
	if l == nil {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		l.RequestServe(v, w, req, next)
	})
}

// lineAllowed takes one line from the budget of v's port or site, or counts
// the line for the next summary.
func (l *Log) lineAllowed(v Visit, refusal bool) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	s := site{port: v.Port, vhost: v.Vhost}
	now := time.Now()
	b := l.budgets[s]
	if b == nil {
		b = &budget{lines: linesBurst, at: now}
		l.budgets[s] = b
	}
	b.lines = min(linesBurst, b.lines+float64(now.Sub(b.at))/float64(lineInterval))
	b.at = now
	if b.lines >= 1 {
		b.lines--
		return true
	}
	if b.leftOut == 0 {
		time.AfterFunc(summaryInterval, func() { l.summaryWrite(s) })
	}
	b.leftOut++
	if refusal {
		b.refused++
	}
	return false
}

// summaryWrite writes how many lines of s were left out since the first one.
func (l *Log) summaryWrite(s site) {
	l.mu.Lock()
	b := l.budgets[s]
	leftOut, refused := b.leftOut, b.refused
	b.leftOut, b.refused = 0, 0
	l.mu.Unlock()
	f := logging.Fields{"port": s.port, "left_out": leftOut, "refused": refused}
	if s.vhost != "" {
		f["vhost"] = s.vhost
	}
	l.log.WithFields(f).Info("more visits, not listed one by one")
}

// pathText is the escaped path, so it holds no control characters.
func pathText(u *url.URL) string { return textCut(u.EscapedPath()) }

func textCut(s string) string {
	if len(s) > textMax {
		return s[:textMax] + "..."
	}
	return s
}

func durationText(d time.Duration) string {
	if d < time.Second {
		return d.Round(10 * time.Microsecond).String()
	}
	return d.Round(time.Millisecond).String()
}
