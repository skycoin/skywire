// Package visorconfig pkg/visor/visorconfig/common_native.go c3-vis-core
// Common.flush writes the config back to disk. It has no build tag, since the browser visor
// writes to its tab's virtual filesystem.
package visorconfig

import (
	"bytes"
	"encoding/json"
	"os"
	"reflect"

	"github.com/skycoin/skywire/pkg/util/pathutil"
)

func (c *Common) flush(v any) (err error) {
	switch c.path {
	case "":
		return ErrNoConfigPath
	case Stdin:
		return nil
	}

	log := c.log.
		PackageLogger("visor:config").
		WithField("filepath", c.path).
		WithField("config_version", c.Version)
	log.Info("Flushing config to file.")
	defer func() {
		if err != nil {
			log.WithError(err).Error("Failed to flush config to file.")
		}
	}()

	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	// Read before writing to keep keys this binary has no field for, or an older build would
	// erase settings. See preserve.go.
	if prior, rErr := os.ReadFile(c.path); rErr == nil { //nolint:gosec // the config's own path
		if residue := captureUnknown(prior, reflect.TypeOf(v)); residue != nil {
			merged, mErr := mergeUnknown(raw, residue)
			if mErr != nil {
				log.WithError(mErr).Warn("Could not preserve unrecognized config keys; writing known fields only.")
			} else {
				raw = merged
			}
		}
	}
	// json.MarshalIndent is defined as Marshal followed by this, so the
	// on-disk formatting is byte-for-byte what it has always been.
	var indented bytes.Buffer
	if err = json.Indent(&indented, raw, "", "\t"); err != nil {
		return err
	}
	// 0640 because the file holds the visor's secret key. An existing file keeps its mode,
	// so old 0644 files must be tightened elsewhere.
	const filePerm = 0640
	if err = pathutil.FileReplace(c.path, indented.Bytes(), filePerm); err != nil {
		return err
	}
	if c.afterFlush != nil {
		c.afterFlush()
	}
	return nil
}
