//go:build !windows && !(js && wasm)

// Package pty pkg/pty/run_as_unix.go c3-vis-pty
package pty

import (
	"cmp"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"strconv"
	"strings"
	"syscall"
)

// runAs is the account a key's shell, exec and file mount run as.
type runAs struct {
	name   string
	home   string
	shell  string
	uid    uint32
	gid    uint32
	groups []uint32
}

// runAsResolve looks name up for a child process. It returns nil when name
// is the visor's own user, and an error when the visor cannot switch to it,
// which only root can do.
func runAsResolve(name string) (*runAs, error) {
	if name == "" {
		return nil, nil
	}
	current, err := user.Current()
	if err == nil && current.Username == name {
		return nil, nil
	}
	if os.Geteuid() != 0 {
		return nil, fmt.Errorf("this visor does not run as root, so it cannot run a key as user %q", name)
	}
	account, err := user.Lookup(name)
	if err != nil {
		return nil, err
	}
	uid, err := strconv.ParseUint(account.Uid, 10, 32)
	if err != nil {
		return nil, fmt.Errorf("user %q: uid %q: %w", name, account.Uid, err)
	}
	gid, err := strconv.ParseUint(account.Gid, 10, 32)
	if err != nil {
		return nil, fmt.Errorf("user %q: gid %q: %w", name, account.Gid, err)
	}
	r := &runAs{name: name, home: account.HomeDir, shell: passwdShellOf(account.Uid), uid: uint32(uid), gid: uint32(gid)}
	groupIDs, err := account.GroupIds()
	if err != nil {
		return nil, fmt.Errorf("user %q: groups: %w", name, err)
	}
	for _, groupID := range groupIDs {
		parsed, err := strconv.ParseUint(groupID, 10, 32)
		if err != nil {
			return nil, fmt.Errorf("user %q: group %q: %w", name, groupID, err)
		}
		r.groups = append(r.groups, uint32(parsed))
	}
	return r, nil
}

// apply makes cmd run as r, in r's home with r's HOME, USER and LOGNAME.
// A nil r leaves cmd as it is.
func (r *runAs) apply(cmd *exec.Cmd) {
	if r == nil {
		return
	}
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Credential = &syscall.Credential{Uid: r.uid, Gid: r.gid, Groups: r.groups}
	if info, err := os.Stat(r.home); err == nil && info.IsDir() { //nolint:gosec // home comes from the passwd entry the operator named
		cmd.Dir = r.home
	}
	cmd.Env = mergeEnv(cmd.Env, []string{"HOME=" + r.home, "USER=" + r.name, "LOGNAME=" + r.name, "SHELL=" + cmp.Or(r.shell, "/bin/sh")})
}

// envBase is the environment a child starts from. Another user's process gets
// only what describes the machine, because the visor's own may hold secrets.
func (r *runAs) envBase(env []string) []string {
	if r == nil {
		return env
	}
	var out []string
	for _, entry := range env {
		name, _, _ := strings.Cut(entry, "=")
		if name == "PATH" || name == "TERM" || name == "TZ" || name == "LANG" || strings.HasPrefix(name, "LC_") {
			out = append(out, entry)
		}
	}
	return out
}

// same reports whether r and other are the same account.
func (r *runAs) same(other *runAs) bool {
	if r == nil || other == nil {
		return r == other
	}
	return r.uid == other.uid
}
