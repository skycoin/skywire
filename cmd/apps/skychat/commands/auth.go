// Package commands cmd/apps/skychat/commands/auth.go c4-app-chat
//
// Optional HTTP basic-auth gate for skychat, hashed like the hypervisor's user store. The visor
// proxy bypasses it with X-Skychat-Internal-Token, while the :8001 surface stays gated.
package commands

import (
	"encoding/hex"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"strings"
	"sync"

	"github.com/skycoin/skywire/pkg/cipher"
)

var (
	authMu           sync.RWMutex
	authPasswordSalt []byte
	authPasswordHash cipher.SHA256
	authPasswordSet  bool
	// authPasswordDamaged: a password was set, but its file cannot be used.
	authPasswordDamaged bool
	authInternalToken   string
)

var errPasswordFileMalformed = errors.New("the password file is not in the form <hex-salt>:<hex-hash>")

// loadSkychatPassword reads "<hex-salt>:<hex-hash>" from path. An empty or missing file means
// no auth, and a file that cannot be used is an error that refuses requests until replaced.
func loadSkychatPassword(path string) (err error) {
	authMu.Lock()
	defer authMu.Unlock()
	authPasswordSet = false
	defer func() { authPasswordDamaged = err != nil }()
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
		return errPasswordFileMalformed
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
		return errPasswordFileMalformed
	}
	copy(authPasswordHash[:], hashBytes)
	authPasswordSalt = salt
	authPasswordSet = true
	return nil
}

// setSkychatInternalToken records the per-startup token the hypervisor proxy uses to bypass
// the password gate. An empty token disables the bypass.
func setSkychatInternalToken(t string) {
	authMu.Lock()
	defer authMu.Unlock()
	authInternalToken = strings.TrimSpace(t)
}

// requireAuth wraps next with basic auth, which the visor proxy's X-Skychat-Internal-Token
// also passes. With no password configured, next runs unchanged.
func requireAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authMu.RLock()
		set := authPasswordSet
		damaged := authPasswordDamaged
		salt := authPasswordSalt
		hash := authPasswordHash
		token := authInternalToken
		authMu.RUnlock()

		if (!set && !damaged) || pageCall(r) {
			next.ServeHTTP(w, r)
			return
		}

		if token != "" && r.Header.Get("X-Skychat-Internal-Token") == token {
			next.ServeHTTP(w, r)
			return
		}

		if damaged {
			http.Error(w, "skychat: the password file is damaged, set the password again", http.StatusServiceUnavailable)
			return
		}

		_, password, ok := r.BasicAuth()
		if !ok {
			w.Header().Set("WWW-Authenticate", `Basic realm="skychat"`)
			http.Error(w, "skychat: authentication required", http.StatusUnauthorized)
			return
		}
		got := cipher.SumSHA256(append([]byte(password), salt...))
		if got != hash {
			w.Header().Set("WWW-Authenticate", `Basic realm="skychat"`)
			http.Error(w, "skychat: invalid credentials", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// requireAuthFunc is the http.HandlerFunc-shaped equivalent for
// HandleFunc-style registrations.
func requireAuthFunc(h http.HandlerFunc) http.HandlerFunc {
	wrapped := requireAuth(h)
	return func(w http.ResponseWriter, r *http.Request) {
		wrapped.ServeHTTP(w, r)
	}
}
