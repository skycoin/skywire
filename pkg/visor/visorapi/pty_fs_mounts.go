// Package visorapi pkg/visor/visorapi/pty_fs_mounts.go c3-vis-core
// Read and edit pty_fs_mounts over the config calls, for `skywire cli pty fs mounts` and
// the ui2 terminal tab.
package visorapi

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

// PtyFsMountsRead returns the visor's pty_fs_mounts.
func PtyFsMountsRead(c API) ([]visorconfig.PtyFsMount, error) {
	raw, err := c.GetRuntimeConfig()
	if err != nil {
		return nil, fmt.Errorf("read the visor config: %w", err)
	}
	var conf struct {
		PtyFsMounts []visorconfig.PtyFsMount `json:"pty_fs_mounts"`
	}
	if err := json.Unmarshal(raw, &conf); err != nil {
		return nil, fmt.Errorf("parse the visor config: %w", err)
	}
	return conf.PtyFsMounts, nil
}

// PtyFsMountsWrite replaces pty_fs_mounts. The visor starts and stops mounts
// to match.
func PtyFsMountsWrite(c API, mounts []visorconfig.PtyFsMount) error {
	if mounts == nil {
		mounts = []visorconfig.PtyFsMount{}
	}
	raw, err := json.Marshal(mounts)
	if err != nil {
		return err
	}
	if _, err := c.SetConfigFields(map[string]json.RawMessage{"pty_fs_mounts": raw}); err != nil {
		return fmt.Errorf("save pty_fs_mounts: %w", err)
	}
	return nil
}

// PtyFsMountsUpsert returns mounts with m added, or replacing the one at m.Dir.
func PtyFsMountsUpsert(mounts []visorconfig.PtyFsMount, m visorconfig.PtyFsMount) []visorconfig.PtyFsMount {
	out := make([]visorconfig.PtyFsMount, 0, len(mounts))
	for _, e := range mounts {
		if e.Dir != m.Dir {
			out = append(out, e)
		}
	}
	return append(out, m)
}

// PtyFsMountsRemove returns mounts without the one at dir.
func PtyFsMountsRemove(mounts []visorconfig.PtyFsMount, dir string) ([]visorconfig.PtyFsMount, error) {
	out := make([]visorconfig.PtyFsMount, 0, len(mounts))
	for _, e := range mounts {
		if e.Dir != dir {
			out = append(out, e)
		}
	}
	if len(out) == len(mounts) {
		return nil, fmt.Errorf("no saved mount at %s", dir)
	}
	return out, nil
}

// ErrPtyFsMountsNotKept is returned for a new mount on a system where the visor
// cannot keep one, such as Windows.
var ErrPtyFsMountsNotKept = errors.New("the visor cannot keep mounts on this system; run 'skywire cli pty fs mount' in a terminal there")

// ErrPtyFsMountDirTaken is returned by PtyFsMountsReplace when the new dir is
// the dir of another saved mount.
var ErrPtyFsMountDirTaken = errors.New("another saved mount uses that dir")

// PtyFsMountsReplace returns mounts with the one at oldDir replaced by m, in
// the same position. A dir used by another saved mount is refused.
func PtyFsMountsReplace(mounts []visorconfig.PtyFsMount, oldDir string, m visorconfig.PtyFsMount) ([]visorconfig.PtyFsMount, error) {
	at := -1
	for i, e := range mounts {
		switch e.Dir {
		case oldDir:
			at = i
		case m.Dir:
			return nil, fmt.Errorf("%w: %s", ErrPtyFsMountDirTaken, m.Dir)
		}
	}
	if at < 0 {
		return nil, fmt.Errorf("no saved mount at %s", oldDir)
	}
	out := append([]visorconfig.PtyFsMount(nil), mounts...)
	out[at] = m
	return out, nil
}
