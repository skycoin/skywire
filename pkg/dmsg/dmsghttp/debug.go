// Package dmsghttp pkg/dmsg/dmsghttp/debug.go c1-net-dmsg
package dmsghttp

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	dmsg "github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/logging"
)

// DefaultDebugPort is the old separate dmsg port for pprof. Prefer WithDebug, which serves
// the same endpoints on the service's dmsg :80 handler.
const DefaultDebugPort = uint16(81)

// DebugMux returns a mux with the pprof endpoints, plus /debug/log from the in-memory
// logSource when it is non-nil.
func DebugMux(logSource func() []byte) *http.ServeMux {
	mux := http.NewServeMux()
	registerPprof(mux)
	if logSource != nil {
		mux.HandleFunc("/debug/log", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			_, _ = w.Write(logSource()) //nolint:errcheck
		})
	}
	return mux
}

// WithDebug serves /debug/* on next's listener and passes other paths to next. Only /debug/*
// is whitelist gated.
func WithDebug(next http.Handler, whitelistPKs []cipher.PubKey, logSource func() []byte) http.Handler {
	debug := WhitelistMiddleware(whitelistPKs, DebugMux(logSource))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/debug/") {
			debug.ServeHTTP(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// RemoteIsWhitelisted reports whether the caller's key is whitelisted, for handlers that give
// others a reduced view. An empty list or unparseable RemoteAddr means no.
func RemoteIsWhitelisted(r *http.Request, whitelistedPKs []cipher.PubKey) bool {
	if len(whitelistedPKs) == 0 || r == nil {
		return false
	}
	remotePK, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return false
	}
	for _, pk := range whitelistedPKs {
		if pk.String() == remotePK {
			return true
		}
	}
	return false
}

// WhitelistMiddleware restricts access by public key, with RemoteAddr as "<pk>:<port>". An
// empty whitelist denies all with 401, since pprof must not fail open.
func WhitelistMiddleware(whitelistedPKs []cipher.PubKey, next http.Handler) http.Handler {
	allowed := make(map[string]struct{}, len(whitelistedPKs))
	for _, pk := range whitelistedPKs {
		allowed[pk.String()] = struct{}{}
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if len(allowed) == 0 {
			http.Error(w, "401 Unauthorized", http.StatusUnauthorized)
			return
		}
		remotePK, _, err := net.SplitHostPort(r.RemoteAddr)
		if err != nil {
			http.Error(w, "500 Internal Server Error", http.StatusInternalServerError)
			return
		}
		if _, ok := allowed[remotePK]; !ok {
			http.Error(w, "401 Unauthorized", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// Deprecated: prefer WithDebug. ServeDebug serves pprof on DefaultDebugPort until ctx ends,
// and an empty whitelist rejects every request.
func ServeDebug(ctx context.Context, dmsgC *dmsg.Client, log *logging.Logger, whitelistPKs []cipher.PubKey) error {
	if len(whitelistPKs) == 0 {
		log.Warn("ServeDebug: empty whitelist — pprof endpoint will reject all requests (set survey_whitelist in services config to allow callers)")
	} else {
		log.WithField("whitelisted_pks", len(whitelistPKs)).Info("ServeDebug: pprof access restricted to whitelisted PKs")
	}
	handler := WhitelistMiddleware(whitelistPKs, DebugMux(nil))

	lis, err := dmsgC.Listen(DefaultDebugPort)
	if err != nil {
		return fmt.Errorf("debug dmsg listen on port %d: %w", DefaultDebugPort, err)
	}

	log.WithField("dmsg_addr", fmt.Sprintf("dmsg://%v", lis.Addr().String())).
		Info("Serving debug/pprof over dmsg")

	srv := &http.Server{
		ReadTimeout:       5 * time.Second,
		WriteTimeout:      60 * time.Second, // pprof profile collection takes 30s
		IdleTimeout:       30 * time.Second,
		ReadHeaderTimeout: 5 * time.Second,
		MaxHeaderBytes:    1 << 14, // 16KB
		Handler:           handler,
	}

	done := make(chan struct{})
	go func() { //nolint:gosec
		select {
		case <-ctx.Done():
			shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second) //nolint:gosec
			defer cancel()
			if shutdownErr := srv.Shutdown(shutdownCtx); shutdownErr != nil {
				log.WithError(shutdownErr).Error("debug server shutdown error")
			}
		case <-done:
		}
	}()

	err = srv.Serve(lis)
	close(done)
	return err
}
