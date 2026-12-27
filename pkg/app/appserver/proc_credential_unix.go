//go:build !windows && !js

// Package appserver pkg/app/appserver/proc_credential_unix.go c2-vis-appsvc
//
// Sets the cmd's credentials (UID/GID) before exec on POSIX systems.
// Looked up from the system's user database via os/user; the spawned
// process drops to that identity via the kernel's setuid/setgid
// during exec. Requires the visor itself to be allowed to switch
// users — i.e. running as root, or with CAP_SETUID / CAP_SETGID
// granted on the binary.
package appserver

import (
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"strconv"
	"syscall"
)

// applyProcCredentials sets cmd.SysProcAttr.Credential to the
// resolved UID/GID for username/group. Empty username = no-op (the
// spawned process inherits the visor's identity). When username is
// set but group is empty, the user's primary GID is used.
//
// Returns an error if the user/group can't be resolved — the caller
// should treat this as a hard fail since "couldn't drop privileges"
// is exactly the security boundary the operator asked for.
func applyProcCredentials(cmd *exec.Cmd, username, group string) error {
	if username == "" {
		return nil
	}
	u, err := user.Lookup(username)
	if err != nil {
		return fmt.Errorf("user lookup %q: %w", username, err)
	}
	uid, err := strconv.ParseUint(u.Uid, 10, 32)
	if err != nil {
		return fmt.Errorf("parse uid %q: %w", u.Uid, err)
	}
	gid, err := strconv.ParseUint(u.Gid, 10, 32)
	if err != nil {
		return fmt.Errorf("parse gid %q: %w", u.Gid, err)
	}
	if group != "" {
		g, err := user.LookupGroup(group)
		if err != nil {
			return fmt.Errorf("group lookup %q: %w", group, err)
		}
		ggid, err := strconv.ParseUint(g.Gid, 10, 32)
		if err != nil {
			return fmt.Errorf("parse gid %q: %w", g.Gid, err)
		}
		gid = ggid
	}

	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	credential := &syscall.Credential{Uid: uint32(uid), Gid: uint32(gid)}
	if os.Geteuid() != 0 {
		// setgroups(2) needs a right that a visor without root lacks.
		credential.NoSetGroups = true
	} else if groups, err := u.GroupIds(); err == nil {
		// Without this the app keeps the groups of root.
		for _, group := range groups {
			if id, err := strconv.ParseUint(group, 10, 32); err == nil {
				credential.Groups = append(credential.Groups, uint32(id))
			}
		}
	}
	cmd.SysProcAttr.Credential = credential
	return nil
}
