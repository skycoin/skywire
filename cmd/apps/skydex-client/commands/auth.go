// Package commands cmd/apps/skydex-client/commands/auth.go c4-app-wallet
//
// Basic auth for the SkyDEX trading UI, needed on Android where any app can reach 127.0.0.1.
// It is a reverse proxy, so the engine's own loopback port stays reachable by a port scan.
package commands

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/logging"
)

var (
	authMu           sync.RWMutex
	authPasswordSalt []byte
	authPasswordHash cipher.SHA256
	authPasswordSet  bool
)

// loadUIPassword reads "<hex-salt>:<hex-hash>" from path. No path, no file or an empty one
// means no auth. On other errors the caller logs them and leaves the gate off.
func loadUIPassword(path string) error {
	authMu.Lock()
	defer authMu.Unlock()
	authPasswordSet = false
	if path == "" {
		return nil
	}
	data, err := os.ReadFile(path) //nolint:gosec
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}
	line := strings.TrimSpace(string(data))
	if line == "" {
		return nil
	}
	parts := strings.SplitN(line, ":", 2)
	if len(parts) != 2 {
		return nil // malformed — treat as no auth, log-handled by caller
	}
	salt, err := hex.DecodeString(parts[0])
	if err != nil {
		return err
	}
	hashBytes, err := hex.DecodeString(parts[1])
	if err != nil {
		return err
	}
	if len(hashBytes) != len(authPasswordHash) {
		return nil
	}
	copy(authPasswordHash[:], hashBytes)
	authPasswordSalt = salt
	authPasswordSet = true
	return nil
}

// uiPasswordSet reports whether a usable password was loaded — i.e. whether
// there is anything to put a gate in front of.
func uiPasswordSet() bool {
	authMu.RLock()
	defer authMu.RUnlock()
	return authPasswordSet
}

// requireAuth wraps a handler with HTTP basic auth and ignores the username. With no
// password configured the handler runs unchanged, so it is safe to install unconditionally.
func requireAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authMu.RLock()
		set := authPasswordSet
		salt := authPasswordSalt
		hash := authPasswordHash
		authMu.RUnlock()

		if !set {
			next.ServeHTTP(w, r)
			return
		}

		_, password, ok := r.BasicAuth()
		if !ok {
			unauthorized(w, "authentication required")
			return
		}
		if cipher.SumSHA256(append([]byte(password), salt...)) != hash {
			unauthorized(w, "invalid credentials")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func unauthorized(w http.ResponseWriter, reason string) {
	w.Header().Set("WWW-Authenticate", `Basic realm="skydex-client"`)
	http.Error(w, "skydex-client: "+reason, http.StatusUnauthorized)
}

// gatedServer puts the password gate on uiAddr and returns the fresh loopback port the
// engine should serve on. With no password it returns uiAddr unchanged and starts nothing.
func gatedServer(ctx context.Context, uiAddr string, log logging.FieldLogger) (string, error) {
	if !uiPasswordSet() {
		return uiAddr, nil
	}

	engineAddr, err := reserveLoopbackAddr()
	if err != nil {
		return "", fmt.Errorf("reserve a private UI port: %w", err)
	}
	gate, err := net.Listen("tcp", uiAddr)
	if err != nil {
		return "", fmt.Errorf("listen on %s: %w", uiAddr, err)
	}

	engine := &url.URL{Scheme: "http", Host: engineAddr}
	proxy := &httputil.ReverseProxy{
		Rewrite: func(r *httputil.ProxyRequest) {
			r.SetURL(engine)
			// The credential belongs to this gate; the engine has no use for
			// it and it should travel no further than it must.
			r.Out.Header.Del("Authorization")
		},
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, err error) {
			// This is nearly always the engine not having bound yet, since the gate listens first.
			log.Debugf("skydex-client: trading UI not reachable yet: %v", err)
			http.Error(w, "skydex-client: trading UI not ready", http.StatusBadGateway)
		},
	}

	srv := &http.Server{Handler: requireAuth(proxy), ReadHeaderTimeout: 5 * time.Second}
	go func() { //nolint
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdownCtx) //nolint:errcheck
	}()
	go func() { //nolint
		if err := srv.Serve(gate); err != nil && err != http.ErrServerClosed {
			log.Errorf("skydex-client: UI gate stopped: %v", err)
		}
	}()

	log.Infof("skydex-client: trading UI is password-gated on %s", uiAddr)
	return engineAddr, nil
}

// reserveLoopbackAddr picks a free loopback port by binding and closing it. Another process
// could take it first, but then the engine fails to bind and the app reports stopping.
func reserveLoopbackAddr() (string, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	return l.Addr().String(), l.Close()
}
