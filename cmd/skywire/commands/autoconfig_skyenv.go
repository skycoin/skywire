// Package commands cmd/skywire/commands/autoconfig_skyenv.go c4-vis-cli
//
// Thin aliases over pkg/skywireconfig/skyenvfile, which edits the skyenv file. The visor
// shares it so a paired hypervisor survives the next autoconfig run.
package commands

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	cliconfig "github.com/skycoin/skywire/cmd/skywire-cli/commands/config"
	"github.com/skycoin/skywire/pkg/skywireconfig/skyenvfile"
)

type skyenvEdit = skyenvfile.Edit

// ensureSkyenvFile writes the SKYENV template only if path is absent, never overwriting,
// so it is safe on every run. pkgEnv picks the uncommented mode line.
func ensureSkyenvFile(path string, pkgEnv bool) (created bool, err error) {
	if path == "" {
		return false, nil
	}
	if _, serr := os.Stat(path); serr == nil {
		return false, nil
	} else if !errors.Is(serr, fs.ErrNotExist) {
		return false, serr
	}
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0755); err != nil { //nolint:gosec // /etc is world-readable by design
			return false, err
		}
	}
	// 0644 so the operator and an unprivileged `config gen` can read it, matching
	// `config gen -Q`.
	if err := os.WriteFile(path, []byte(cliconfig.EnvFileTemplate(pkgEnv)+"\n"), 0644); err != nil { //nolint:gosec
		return false, err
	}
	return true, nil
}

func updateSkyenvFile(path string, edits []skyenvEdit) error { return skyenvfile.Update(path, edits) }

func formatSkyenvBool(b bool) string { return skyenvfile.FormatBool(b) }

func formatSkyenvString(s string) string { return skyenvfile.FormatString(s) }

func formatSkyenvBashArray(csv string) string { return skyenvfile.FormatBashArray(csv) }

func formatSkyenvInt(i int) string { return skyenvfile.FormatInt(i) }

func defaultSkyenvPath() string { return skyenvfile.DefaultPath() }
