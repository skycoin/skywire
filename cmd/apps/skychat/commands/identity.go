// Package commands cmd/apps/skychat/commands/identity.go c4-app-chat
//
// Files for state that belongs to the identity are named for it, so a change of visor key does
// not inherit the old contacts, blocks or history.
package commands

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/skycoin/skywire/pkg/skyenv"
)

// stateDir is the work dir every store file lives under.
func stateDir() string {
	workDir := ""
	if appCl != nil {
		workDir = appCl.Config().ProcWorkDir
	}
	if workDir == "" {
		workDir = skyenv.LocalPath
	}
	return workDir
}

// identityScope is the visor's public key hex, or empty in --standalone, which has no visor
// and keeps the shared files.
func identityScope() string {
	if appCl == nil {
		return ""
	}
	return appCl.Config().VisorPK.Hex()
}

// identityStatePath picks the identity's file for name under dir. The first identity adopts
// the old unscoped file, and later ones or a failed rename start fresh.
func identityStatePath(dir, scope, name string) string {
	if scope == "" {
		return filepath.Join(dir, name)
	}
	scoped := filepath.Join(dir, scopedName(name, scope))
	if info, err := os.Stat(scoped); err == nil && !info.IsDir() {
		return scoped
	}
	legacy := filepath.Join(dir, name)
	if info, err := os.Stat(legacy); err == nil && !info.IsDir() {
		if err := os.Rename(legacy, scoped); err != nil && appLog != nil {
			appLog("state: adopt %s for %s: %v", name, scope, err)
		}
	}
	return scoped
}

// scopedName puts the identity before the extension:
// skychat-contacts.json → skychat-contacts-<pk>.json.
func scopedName(name, scope string) string {
	if ext := filepath.Ext(name); ext != "" {
		return strings.TrimSuffix(name, ext) + "-" + scope + ext
	}
	return name + "-" + scope
}
