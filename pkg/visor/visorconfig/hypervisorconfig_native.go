// Package visorconfig pkg/visor/visorconfig/hypervisorconfig_native.go c3-vis-core
// Non-wasm HypervisorConfig methods that touch disk or use net/http or encoding/json, kept
// off js/wasm to stay small and TinyGo compatible.
package visorconfig

import (
	"encoding/json"
	"log"
	"net/http"
	"os"
	"path/filepath"
)

// SameSite gets cookie's `SameSite` value.
func (c *CookieConfig) SameSite() http.SameSite {
	// Lax keeps the session off cross-site POSTs and subrequests in every
	// browser, not only the ones that default to it.
	return http.SameSiteLaxMode
}

// Parse parses the file at path into c. It is !js because encoding/json needs reflect
// helpers TinyGo lacks.
func (c *HypervisorConfig) Parse(path string) error {
	var err error
	if path, err = filepath.Abs(path); err != nil {
		return err
	}

	f, err := os.Open(filepath.Clean(path))
	if err != nil {
		return err
	}

	defer func() {
		if err := f.Close(); err != nil {
			log.Fatalf("Failed to close file %s: %v", f.Name(), err)
		}
	}()

	return json.NewDecoder(f).Decode(c)
}
