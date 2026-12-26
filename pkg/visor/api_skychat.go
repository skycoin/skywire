// Package visor pkg/visor/api_skychat.go c3-vis-core
// Skychat password management and reverse proxy. The proxy adds a per-startup internal token
// so hvui sessions bypass the standalone password.
package visor

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/skycoin/skywire/pkg/app/launcher"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/skyenv"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

const (
	skychatPasswordFile = "skychat-password"
	skychatPasswordArg  = "--password-file"
	skychatTokenArg     = "--internal-token"
	skychatAddrArg      = "--addr"
	skychatPortlessArg  = "--portless"

	// passwordSaltLen matches the hypervisor user store so both hash the same way.
	skychatPasswordSaltLen = 16
	skychatMinPasswordLen  = 6
	skychatMaxPasswordLen  = 64
)

var (
	// skychatTokenOnce guards the per-process token for the hvui proxy bypass, which lasts the
	// visor's lifetime.
	skychatTokenOnce sync.Once
	skychatToken     string
)

// SkychatPasswordIsSet reports whether a non-empty password file
// exists for the skychat app on this visor.
func (v *Visor) SkychatPasswordIsSet() (bool, error) {
	path := v.skychatPasswordPath()
	st, err := os.Stat(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	return st.Size() > 0, nil
}

// SetSkychatPassword writes a salted SHA256 hash and launches skychat with --password-file.
// oldPassword must verify if one is set.
func (v *Visor) SetSkychatPassword(oldPassword, newPassword string) error {
	if v.appL == nil {
		return ErrAppLauncherNotAvailable
	}
	if err := checkSkychatPassword(newPassword); err != nil {
		return err
	}

	path := v.skychatPasswordPath()
	if hadPrev, err := readSkychatPassword(path); err != nil {
		return err
	} else if hadPrev != nil {
		// A password is already set — require the old one.
		if !verifySkychatPassword(hadPrev, oldPassword) {
			return errors.New("incorrect current skychat password")
		}
	}

	salt := cipher.RandByte(skychatPasswordSaltLen)
	hash := cipher.SumSHA256(append([]byte(newPassword), salt...))
	line := hex.EncodeToString(salt) + ":" + hex.EncodeToString(hash[:])
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil { //nolint:gosec
		return err
	}
	if err := os.WriteFile(path, []byte(line), 0o600); err != nil { //nolint:gosec
		return err
	}

	return v.applySkychatLaunchArgs(path)
}

// ClearSkychatPassword removes the password file and re-launches
// skychat without --password-file so the gate goes back to off.
func (v *Visor) ClearSkychatPassword(oldPassword string) error {
	if v.appL == nil {
		return ErrAppLauncherNotAvailable
	}
	path := v.skychatPasswordPath()
	if cur, err := readSkychatPassword(path); err != nil {
		return err
	} else if cur != nil {
		if !verifySkychatPassword(cur, oldPassword) {
			return errors.New("incorrect current skychat password")
		}
	}
	// path is visor-controlled, so the G703 path traversal flag is a false positive.
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) { //nolint:gosec
		return err
	}
	// An empty --password-file clears the arg and restarts skychat.
	return v.conf.UpdateAppArg(v.appL, skyenv.SkychatName, skychatPasswordArg, "")
}

// SkychatProxy proxies to local skychat for /api/visors/<pk>/skychat/*, with path the suffix
// and the token attached.
func (v *Visor) SkychatProxy(method, path string, query string, headers http.Header, body io.Reader) (int, http.Header, []byte, error) {
	// Serve an in-process skychat from its registered handler. A separate process needs the TCP
	// proxy.
	if h := launcher.GetHTTPHandler(skyenv.SkychatName); h != nil {
		return v.serveSkychatInProcess(h, method, path, query, headers, body)
	}
	addr := skychatLocalAddr(v)
	if addr == "" {
		return 0, nil, nil, errors.New("skychat addr not configured")
	}
	url := "http://" + addr + "/" + strings.TrimPrefix(path, "/")
	if query != "" {
		url += "?" + query
	}
	// addr is the visor's own configured bind address, not user input, so no SSRF risk.
	req, err := http.NewRequest(method, url, body) //nolint:gosec // visor-controlled URL
	if err != nil {
		return 0, nil, nil, err
	}
	for k, vv := range headers {
		// Skip Host / Connection — net/http will manage them.
		if strings.EqualFold(k, "Host") || strings.EqualFold(k, "Connection") {
			continue
		}
		for _, h := range vv {
			req.Header.Add(k, h)
		}
	}
	req.Header.Set("X-Skychat-Internal-Token", v.skychatInternalToken())

	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(req) //nolint:gosec // visor-controlled URL
	if err != nil {
		return 0, nil, nil, err
	}
	defer resp.Body.Close() //nolint:errcheck,gosec
	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return resp.StatusCode, resp.Header, nil, err
	}
	return resp.StatusCode, resp.Header, respBody, nil
}

// serveSkychatInProcess runs the mux without TCP and buffers the response. SSE must use
// streamSkychatInProcess instead.
func (v *Visor) serveSkychatInProcess(h http.Handler, method, path, query string, headers http.Header, body io.Reader) (int, http.Header, []byte, error) {
	target := "/" + strings.TrimPrefix(path, "/")
	if query != "" {
		target += "?" + query
	}
	req, err := http.NewRequest(method, target, body) //nolint:gosec // in-process, visor-controlled target
	if err != nil {
		return 0, nil, nil, err
	}
	for k, vv := range headers {
		if strings.EqualFold(k, "Host") || strings.EqualFold(k, "Connection") {
			continue
		}
		for _, hval := range vv {
			req.Header.Add(k, hval)
		}
	}
	req.Header.Set("X-Skychat-Internal-Token", v.skychatInternalToken())
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	res := rec.Result()
	respBody, err := io.ReadAll(res.Body)
	_ = res.Body.Close() //nolint:errcheck
	if err != nil {
		return res.StatusCode, res.Header, nil, err
	}
	return res.StatusCode, res.Header, respBody, nil
}

// SkychatLocalAddr returns skychat's configured host:port, or "" if not configured.
func (v *Visor) SkychatLocalAddr() (string, error) {
	addr := skychatLocalAddr(v)
	if addr == "" {
		return "", errors.New("skychat not configured")
	}
	return addr, nil
}

// applySkychatLaunchArgs sets the password file and token args and restarts skychat.
func (v *Visor) applySkychatLaunchArgs(passwordFile string) error {
	if err := v.conf.UpdateAppArg(v.appL, skyenv.SkychatName, skychatTokenArg, v.skychatInternalToken()); err != nil {
		return err
	}
	if err := v.conf.UpdateAppArg(v.appL, skyenv.SkychatName, skychatPasswordArg, passwordFile); err != nil {
		return err
	}
	return nil
}

func (v *Visor) skychatPasswordPath() string {
	root := v.conf.LocalPath
	if root == "" {
		root = "."
	}
	return filepath.Join(root, skychatPasswordFile)
}

func (v *Visor) skychatInternalToken() string {
	skychatTokenOnce.Do(func() {
		// Skychat starts with the token saved in its args, so reuse that one
		// after a visor restart instead of minting a token it does not know.
		if t := readAppArg(v, skyenv.SkychatName, skychatTokenArg); t != "" {
			skychatToken = t
			return
		}
		var b [24]byte
		if _, err := rand.Read(b[:]); err != nil {
			// Fall back to a time-derived value — still unguessable
			// for the lifetime of the process, just less ideal.
			skychatToken = fmt.Sprintf("t-%d", time.Now().UnixNano())
			return
		}
		skychatToken = hex.EncodeToString(b[:])
	})
	return skychatToken
}

// skychatLocalAddr returns the --addr host:port, with "*:PORT" as "0.0.0.0:PORT" and "" when
// --portless.
func skychatLocalAddr(v *Visor) string {
	if appHasFlag(v, skyenv.SkychatName, skychatPortlessArg) {
		return ""
	}
	addr := readAppArg(v, skyenv.SkychatName, skychatAddrArg)
	if addr == "" {
		addr = skyenv.SkychatAddr
	}
	switch {
	case strings.HasPrefix(addr, "*:"):
		return "127.0.0.1:" + strings.TrimPrefix(addr, "*:")
	case strings.HasPrefix(addr, ":"):
		return "127.0.0.1" + addr
	default:
		return addr
	}
}

// readAppArg returns the value of a "--name VALUE" launcher flag, or "".
func readAppArg(v *Visor, appName, flag string) string {
	if v.conf == nil || v.conf.Launcher == nil {
		return ""
	}
	for _, app := range v.conf.Launcher.Apps {
		if app.Name != appName {
			continue
		}
		args := app.Args
		for i := 0; i < len(args)-1; i++ {
			a := args[i]
			if a == flag || a == "-"+strings.TrimPrefix(flag, "--") {
				return args[i+1]
			}
		}
	}
	return ""
}

// appHasFlag reports a valueless launcher flag such as "--portless", which readAppArg
// cannot.
func appHasFlag(v *Visor, appName, flag string) bool {
	if v.conf == nil || v.conf.Launcher == nil {
		return false
	}
	short := "-" + strings.TrimPrefix(flag, "--")
	for _, app := range v.conf.Launcher.Apps {
		if app.Name != appName {
			continue
		}
		for _, a := range app.Args {
			if a == flag || a == short {
				return true
			}
		}
	}
	return false
}

// readSkychatPassword reads the on-disk password record. Returns
// nil with no error when the file is absent or empty.
type skychatPasswordRecord struct {
	salt []byte
	hash cipher.SHA256
}

func readSkychatPassword(path string) (*skychatPasswordRecord, error) {
	data, err := os.ReadFile(path) //nolint:gosec
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	line := strings.TrimSpace(string(data))
	if line == "" {
		return nil, nil
	}
	parts := strings.SplitN(line, ":", 2)
	if len(parts) != 2 {
		return nil, errors.New("malformed skychat password file")
	}
	salt, err := hex.DecodeString(parts[0])
	if err != nil {
		return nil, err
	}
	hashBytes, err := hex.DecodeString(parts[1])
	if err != nil {
		return nil, err
	}
	rec := &skychatPasswordRecord{salt: salt}
	if len(hashBytes) != len(rec.hash) {
		return nil, errors.New("malformed skychat password hash")
	}
	copy(rec.hash[:], hashBytes)
	return rec, nil
}

func verifySkychatPassword(rec *skychatPasswordRecord, password string) bool {
	if rec == nil {
		return password == ""
	}
	got := cipher.SumSHA256(append([]byte(password), rec.salt...))
	return got == rec.hash
}

func checkSkychatPassword(p string) error {
	if len(p) < skychatMinPasswordLen || len(p) > skychatMaxPasswordLen {
		return fmt.Errorf("skychat password length must be %d-%d chars", skychatMinPasswordLen, skychatMaxPasswordLen)
	}
	return nil
}

// SkychatHTTP is SkychatProxy for callers over RPC, such as the CLI when
// skychat runs portless.
func (v *Visor) SkychatHTTP(in visorapi.SkychatHTTPIn) (visorapi.SkychatHTTPOut, error) {
	status, hdr, body, err := v.SkychatProxy(in.Method, in.Path, in.Query, http.Header(in.Headers), bytes.NewReader(in.Body))
	if err != nil {
		return visorapi.SkychatHTTPOut{}, err
	}
	return visorapi.SkychatHTTPOut{Status: status, Headers: hdr, Body: body}, nil
}
