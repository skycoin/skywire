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
	"github.com/skycoin/skywire/pkg/visor/visorapi"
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
func (v *Visor) Skyenv() (visorapi.SkyenvState, error) {
	path := v.skyenvPath()
	st := visorapi.SkyenvState{Path: path, Values: map[string]string{}, Flags: autoconfigcmd.Describe()}
	vals, err := skyenvfile.Values(path)
	switch {
	case err == nil:
		st.Exists = true
		for k := range vals {
			if visorapi.SkyenvSecret(k) && vals[k] != "" {
				vals[k] = visorapi.SkyenvRedacted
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
func (v *Visor) SetSkyenv(req visorapi.SkyenvEdits) (visorapi.SkyenvState, error) {
	var edits []skyenvfile.Edit
	for flag, val := range req.Set {
		if why, ok := skyenvRefused[flag]; ok {
			return visorapi.SkyenvState{}, fmt.Errorf("--%s: %s", flag, why)
		}
		e, err := autoconfigcmd.EditFor(flag, val)
		if err != nil {
			return visorapi.SkyenvState{}, err
		}
		if visorapi.SkyenvSecret(e.Key) && val == visorapi.SkyenvRedacted {
			continue // a form echoing back what Skyenv showed it: leave the secret alone
		}
		edits = append(edits, e)
	}
	for _, flag := range req.Unset {
		if why, ok := skyenvRefused[flag]; ok {
			return visorapi.SkyenvState{}, fmt.Errorf("--%s: %s", flag, why)
		}
		key, ok := autoconfigcmd.KeyFor(flag)
		if !ok {
			return visorapi.SkyenvState{}, fmt.Errorf("%q is not an autoconfig flag that writes skywire.conf", flag)
		}
		edits = append(edits, skyenvfile.Edit{Key: key, Unset: true})
	}

	skyenvMu.Lock()
	defer skyenvMu.Unlock()
	path := v.skyenvPath()
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		return visorapi.SkyenvState{}, fmt.Errorf("%s does not exist yet; `skywire autoconfig` creates it", path)
	}
	if err := skyenvfile.Update(path, edits); err != nil {
		return visorapi.SkyenvState{}, err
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
