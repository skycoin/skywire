// Package visor pkg/visor/api_runtime_config.go c3-vis-core
// Replaces the on-disk config after strict decoding and SK/PK checks, refusing STDIN
// configs. There is no hot reload, so restart the visor.
package visor

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"

	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

// SetRuntimeConfig validates and writes the config. Restart the visor to apply it.
func (v *Visor) SetRuntimeConfig(rawJSON []byte) error {
	if v.conf == nil {
		return errors.New("visor has no current config")
	}
	path := v.conf.Path()
	if path == "" {
		return errors.New("visor config is not file-backed (STDIN or in-memory); refusing to write")
	}

	// Strict decode: catch typos in field names that would
	// silently drop data on the next visor start.
	var newConf visorconfig.V1
	dec := json.NewDecoder(bytes.NewReader(rawJSON))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&newConf); err != nil {
		return fmt.Errorf("invalid runtime config json: %w", err)
	}

	// The view hides the secrets, so put back the ones the editor left out.
	running, err := json.Marshal(v.conf)
	if err != nil {
		return err
	}
	withSecrets, preservedSK, err := restoreSecrets(rawJSON, running)
	if err != nil {
		return err
	}
	if preservedSK {
		newConf = visorconfig.V1{}
		if err := json.Unmarshal(withSecrets, &newConf); err != nil {
			return fmt.Errorf("invalid runtime config json: %w", err)
		}
	}

	// Identity is not editable, so reject a changed PK or an SK that derives a different one.
	if !newConf.PK.Null() && !v.conf.PK.Null() && newConf.PK != v.conf.PK {
		return errors.New("public key is not editable via runtime config")
	}

	// Keep the running SK when the editor sends a blank one, as the SK is redacted.
	if newConf.SK.Null() && !v.conf.SK.Null() {
		newConf.SK = v.conf.SK
		preservedSK = true
	}
	if preservedSK && newConf.PK.Null() {
		newConf.PK = v.conf.PK
	}

	// SK/PK consistency: whatever SK ends up configured must derive the current
	// public key (identity is immutable) and match the PK field when both present.
	if !newConf.SK.Null() {
		derivedPK, err := newConf.SK.PubKey()
		if err != nil {
			return fmt.Errorf("invalid sk: %w", err)
		}
		if !v.conf.PK.Null() && derivedPK != v.conf.PK {
			return errors.New("public key is not editable via runtime config")
		}
		if !newConf.PK.Null() && derivedPK != newConf.PK {
			return errors.New("pk does not match sk")
		}
	} else if !newConf.PK.Null() {
		return errors.New("pk is set but sk is empty; one without the other will fail at startup")
	}

	// Write the operator's bytes verbatim, but re-marshal if the SK was re-injected.
	toWrite := rawJSON
	if preservedSK {
		b, mErr := json.MarshalIndent(&newConf, "", "  ")
		if mErr != nil {
			return fmt.Errorf("re-marshal config: %w", mErr)
		}
		toWrite = b
	}
	if err := os.WriteFile(path, toWrite, 0o644); err != nil { //nolint:gosec
		return fmt.Errorf("write config to %s: %w", path, err)
	}

	v.MasterLogger().PackageLogger("visor:runtime-config").
		WithField("path", path).
		Info("Runtime config replaced via API; visor restart required for changes to take effect.")
	return nil
}
