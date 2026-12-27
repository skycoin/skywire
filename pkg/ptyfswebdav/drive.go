// Package ptyfswebdav pkg/ptyfswebdav/drive.go c3-vis-pty
//
// Serves a peer's files as a WebDAV drive, which Windows and macOS mount without a driver.
package ptyfswebdav

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"golang.org/x/net/webdav"

	"github.com/skycoin/skywire/pkg/ptyfsdocuments"
)

// Drive is the HTTP handler of one provider root.
type Drive struct {
	secret   string
	readOnly bool
	dav      *webdav.Handler
	// Logger, when set, is called after each request that reached the files.
	Logger func(*http.Request, error)
}

// NewDrive serves the root rootID of provider. Its address holds a random
// secret, since any program or web page on this computer can reach the port.
func NewDrive(provider *ptyfsdocuments.Provider, rootID string, readOnly bool) *Drive {
	d := &Drive{secret: strings.ToLower(rand.Text()), readOnly: readOnly}
	d.dav = &webdav.Handler{
		Prefix:     "/" + d.secret,
		FileSystem: &peerFiles{provider: provider, rootID: rootID, started: time.Now()},
		LockSystem: webdav.NewMemLS(),
		Logger: func(r *http.Request, err error) {
			if d.Logger != nil {
				d.Logger(r, err)
			}
		},
	}
	return d
}

// URL is the drive's address when it is served at the listener address addr.
func (d *Drive) URL(addr net.Addr) string {
	return (&url.URL{Scheme: "http", Host: addr.String(), Path: d.dav.Prefix}).String()
}

// Listen opens a listener for a drive. It refuses an address that other
// computers can reach, as requests are neither encrypted nor signed in.
func Listen(addr string) (net.Listener, error) {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	if !hostLocal(host) {
		return nil, fmt.Errorf("%s is not an address of this computer only; use 127.0.0.1:<port>", addr)
	}
	return net.Listen("tcp", addr)
}

// Serve answers on l until ctx ends.
func (d *Drive) Serve(ctx context.Context, l net.Listener) error {
	srv := &http.Server{Handler: d, ReadHeaderTimeout: 30 * time.Second}
	stop := context.AfterFunc(ctx, func() { _ = srv.Close() }) //nolint:errcheck
	defer stop()
	if err := srv.Serve(l); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func hostLocal(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// requestLocal reports whether r names this computer as its host and does not
// come from a web page of another site.
func requestLocal(r *http.Request) bool {
	host := r.Host
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	if !hostLocal(strings.Trim(host, "[]")) {
		return false
	}
	if origin := r.Header.Get("Origin"); origin != "" && origin != "http://"+r.Host {
		return false
	}
	switch r.Header.Get("Sec-Fetch-Site") {
	case "", "none", "same-origin":
		return true
	}
	return false
}

// downloadKey marks the context of a GET, see peerFiles.OpenFile.
type downloadKey struct{}

// topListing answers a PROPFIND of "/", which clients send before that of the
// drive itself. It names no files.
const topListing = `<?xml version="1.0" encoding="UTF-8"?><D:multistatus xmlns:D="DAV:"><D:response><D:href>/</D:href><D:propstat><D:prop><D:resourcetype><D:collection/></D:resourcetype></D:prop><D:status>HTTP/1.1 200 OK</D:status></D:propstat></D:response></D:multistatus>`

// ServeHTTP implements http.Handler.
func (d *Drive) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !requestLocal(r) {
		http.Error(w, "this drive is for programs on this computer", http.StatusForbidden)
		return
	}
	if r.Method == http.MethodOptions {
		d.optionsWrite(w)
		return
	}
	if r.Method == "PROPFIND" && r.URL.Path == "/" {
		w.Header().Set("Content-Type", "text/xml; charset=utf-8")
		w.WriteHeader(webdav.StatusMulti)
		_, _ = w.Write([]byte(topListing)) //nolint:errcheck
		return
	}
	first, _, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	if subtle.ConstantTimeCompare([]byte(first), []byte(d.secret)) != 1 {
		http.NotFound(w, r)
		return
	}
	switch r.Method {
	case http.MethodGet:
		r = r.WithContext(context.WithValue(r.Context(), downloadKey{}, true))
	case http.MethodHead:
	case "PROPFIND":
		// No depth means the whole tree (RFC 4918 section 9.1), which on a
		// peer's "/" would never end.
		if depth := r.Header.Get("Depth"); depth != "0" && depth != "1" {
			w.Header().Set("Content-Type", "text/xml; charset=utf-8")
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><D:error xmlns:D="DAV:"><D:propfind-finite-depth/></D:error>`)) //nolint:errcheck
			return
		}
	default:
		if d.readOnly {
			if d.Logger != nil {
				d.Logger(r, fs.ErrPermission)
			}
			http.Error(w, "the drive is read only", http.StatusForbidden)
			return
		}
	}
	d.dav.ServeHTTP(w, r)
}

// optionsWrite names the methods. Without class 2, which is locking, macOS
// mounts the drive read only.
func (d *Drive) optionsWrite(w http.ResponseWriter) {
	class, allow := "1, 2", "OPTIONS, GET, HEAD, PROPFIND, PUT, DELETE, MKCOL, COPY, MOVE, PROPPATCH, LOCK, UNLOCK"
	if d.readOnly {
		class, allow = "1", "OPTIONS, GET, HEAD, PROPFIND"
	}
	w.Header().Set("DAV", class)
	w.Header().Set("Allow", allow)
	// Windows looks for this header (MS-WDV section 2.2.4).
	w.Header().Set("MS-Author-Via", "DAV")
}
