// Package visor pkg/visor/api_skyenv.go c3-vis-core
// Reads and edits /etc/skywire.conf, which survives autoconfig regeneration, unlike the
// json. It uses the same writer as `skywire autoconfig`.
package visor

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"github.com/skycoin/skywire/pkg/skywireconfig/autoconfigcmd"
	"github.com/skycoin/skywire/pkg/skywireconfig/skyenvfile"
)

// skyenvMu serializes SetSkyenv: Update is a read-modify-rename, and two
// interleaved calls would each drop the other's edit.
var skyenvMu sync.Mutex

// skyenvRefused are flags a remote edit may not set. The SK is the visor's identity, so
// change it on the host with `skywire autoconfig --sk`.
var skyenvRefused = map[string]string{
	"sk": "the secret key is the visor's identity; change it on the host with `skywire autoconfig --sk`",
}

// Skyenv implements visorapi.API.
func (v *Visor) Skyenv() (autoconfigcmd.SkyenvState, error) {
	path := v.skyenvPath()
	st := autoconfigcmd.SkyenvState{Path: path, Values: map[string]string{}, Flags: autoconfigcmd.Describe()}
	vals, err := skyenvfile.Values(path)
	switch {
	case err == nil:
		st.Exists = true
		for k := range vals {
			if autoconfigcmd.SkyenvSecret(k) && vals[k] != "" {
				vals[k] = autoconfigcmd.SkyenvRedacted
			}
		}
		st.Values = vals
		st.Writable = skyenvWritable(path)
	case errors.Is(err, os.ErrNotExist):
	default:
		return st, err
	}
	return st, nil
}

// SetSkyenv implements visorapi.API.
func (v *Visor) SetSkyenv(req autoconfigcmd.SkyenvEdits) (autoconfigcmd.SkyenvState, error) {
	var edits []skyenvfile.Edit
	for flag, val := range req.Set {
		if why, ok := skyenvRefused[flag]; ok {
			return autoconfigcmd.SkyenvState{}, fmt.Errorf("--%s: %s", flag, why)
		}
		e, err := autoconfigcmd.EditFor(flag, val)
		if err != nil {
			return autoconfigcmd.SkyenvState{}, err
		}
		if autoconfigcmd.SkyenvSecret(e.Key) && val == autoconfigcmd.SkyenvRedacted {
			continue // a form echoing back what Skyenv showed it: leave the secret alone
		}
		edits = append(edits, e)
	}
	for _, flag := range req.Unset {
		if why, ok := skyenvRefused[flag]; ok {
			return autoconfigcmd.SkyenvState{}, fmt.Errorf("--%s: %s", flag, why)
		}
		key, ok := autoconfigcmd.KeyFor(flag)
		if !ok {
			return autoconfigcmd.SkyenvState{}, fmt.Errorf("%q is not an autoconfig flag that writes skywire.conf", flag)
		}
		edits = append(edits, skyenvfile.Edit{Key: key, Unset: true})
	}

	skyenvMu.Lock()
	defer skyenvMu.Unlock()
	path := v.skyenvPath()
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		return autoconfigcmd.SkyenvState{}, fmt.Errorf("%s does not exist yet; `skywire autoconfig` creates it", path)
	}
	if err := skyenvfile.Update(path, edits); err != nil {
		return autoconfigcmd.SkyenvState{}, err
	}
	return v.Skyenv()
}

// skyenvWritable reports whether Update could replace path: it writes a temp
// file beside it and renames it over, so what matters is the directory.
func skyenvWritable(path string) bool {
	f, err := os.CreateTemp(filepath.Dir(path), ".skywire.conf.probe-")
	if err != nil {
		return false
	}
	name := f.Name()
	_ = f.Close()       //nolint:errcheck
	_ = os.Remove(name) //nolint:errcheck
	return true
}

// skyenvPath is the skywire.conf this visor's config was generated from, or
// the default one when the config records none.
func (v *Visor) skyenvPath() string {
	if v.conf != nil && v.conf.Skyenv != "" {
		return v.conf.Skyenv
	}
	return skyenvfile.Path()
}
