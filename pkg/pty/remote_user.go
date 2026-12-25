// Package pty pkg/pty/remote_user.go c3-vis-pty
package pty

import (
	"context"
	"fmt"
	"net/url"
	"path"
	"slices"
	"strings"
)

// uriUserInfix joins a subsystem URI and the user a client asks for:
// "dmsgpty/sftp" for alice is "dmsgpty/sftp-as/alice". A host that predates
// it has no handler for that path, so it refuses the request instead of
// serving it as its own user.
const uriUserInfix = "-as/"

// SubsystemURIForUser returns the URI that asks the host to serve base as
// user. An empty user returns base.
func SubsystemURIForUser(base, user string) string {
	if user == "" {
		return base
	}
	return base + uriUserInfix + user
}

// subsystemURIUser returns the user a request URI asks for, or "".
func subsystemURIUser(uri *url.URL) string {
	if uri == nil {
		return ""
	}
	p := uri.EscapedPath()
	i := strings.Index(p, uriUserInfix)
	if i < 0 {
		return ""
	}
	return p[i+len(uriUserInfix):]
}

// RemoteUserNameValid reports whether name can be asked for as a remote
// user: 1 to 32 letters, digits, '.', '_' or '-', not starting with '-'.
func RemoteUserNameValid(name string) bool {
	if name == "" || len(name) > 32 || name[0] == '-' {
		return false
	}
	for _, c := range name {
		ok := c == '.' || c == '_' || c == '-' || (c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
		if !ok {
			return false
		}
	}
	return true
}

// keyAccessUserAllowed reports whether pk may ask to run as requested. The
// key's own user and the users its entry lists are allowed. The visor's own
// user is allowed to a key whose entry names no user, since such a key
// already runs as the visor's user.
func keyAccessUserAllowed(entry KeyAccess, found bool, requested string) bool {
	if found && (requested == entry.User || slices.Contains(entry.Users, requested)) {
		return true
	}
	if found && entry.User != "" {
		return false
	}
	own, err := runAsResolve(requested)
	return err == nil && own == nil
}

// keyAccessAdmit refuses a raw-conn request before the host accepts it, so
// the client learns why.
func (h *Host) keyAccessAdmit(ctx context.Context, uri *url.URL) error {
	pk := remotePKFromCtx(ctx)
	if strings.HasPrefix(path.Clean(uri.EscapedPath()), ExecStreamURI) {
		if refusal := h.keyAccessShellRefusal(pk); refusal != nil {
			h.log().WithField("remote_pk", pk.String()).WithError(refusal).Info("Refused a pty request by pty.key_access.")
			return refusal
		}
	}
	_, err := h.keyRunAs(pk, subsystemURIUser(uri))
	if err != nil {
		h.log().WithField("remote_pk", pk.String()).WithError(err).Info("Refused a pty request by pty.key_access.")
		return err
	}
	return h.rsyncAdmit(uri)
}

func remoteUserRefusal(requested string) error {
	return fmt.Errorf("this key may not run as user %q on this visor", requested)
}

// RemoteUserRefused explains a refused request that asked for user. The
// response carries no reason, so it names both causes.
func RemoteUserRefused(user string, err error) error {
	return fmt.Errorf("the remote refused to serve this key as user %q: its pty.key_access does not allow that user for this key, or it predates --remote-user: %w", user, err)
}
