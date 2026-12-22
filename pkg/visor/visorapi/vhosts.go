// Package visorapi pkg/visor/visorapi/vhosts.go c3-vis-core
package visorapi

import (
	"fmt"
	"net"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// VhostsPort is the port whose entry holds the vhosts.
const VhostsPort = 80

// VhostAny is the name of the vhost that takes every name no other has.
const VhostAny = "*"

var vhostNameRE = regexp.MustCompile(`^[a-z0-9]([a-z0-9._-]*[a-z0-9])?$`)

// VhostNameError is a name a vhost cannot have.
type VhostNameError struct{ Name string }

func (e *VhostNameError) Error() string { return fmt.Sprintf("%q is not a site name", e.Name) }

// VhostNameTakenError is a name that another vhost, Owner, already has.
type VhostNameTakenError struct{ Name, Owner string }

func (e *VhostNameTakenError) Error() string {
	return fmt.Sprintf("%s is already a name of vhost %s", e.Name, e.Owner)
}

// VhostsWith returns vs with vh in place of the vhost of that name, or added
// at the end. It fails when another vhost has one of its names.
func VhostsWith(vs []Vhost, vh Vhost) ([]Vhost, error) {
	names := vh.Names()
	for _, n := range names {
		if n != VhostAny && !vhostNameRE.MatchString(n) {
			return nil, &VhostNameError{Name: n}
		}
	}
	out := slices.Clone(vs)
	at := -1
	for i, v := range vs {
		if v.Name == vh.Name {
			at = i
			continue
		}
		for _, n := range v.Names() {
			if slices.Contains(names, n) {
				return nil, &VhostNameTakenError{Name: n, Owner: v.Name}
			}
		}
	}
	if at < 0 {
		return append(out, vh), nil
	}
	out[at] = vh
	return out, nil
}

// VhostsWithout returns vs without the vhost called name, and whether it had one.
func VhostsWithout(vs []Vhost, name string) ([]Vhost, bool) {
	out := slices.DeleteFunc(slices.Clone(vs), func(v Vhost) bool { return v.Name == name })
	return out, len(out) < len(vs)
}

// VhostProxyAddr reads a vhost's local service, host:port or a port on
// 127.0.0.1, as the address Vhost.ProxyAddr holds.
func VhostProxyAddr(s string) (string, error) {
	host, port := "", s
	if i := strings.LastIndex(s, ":"); i >= 0 {
		host, port = strings.Trim(s[:i], "[]"), s[i+1:]
	}
	p, err := strconv.Atoi(port)
	if err != nil || p < 1 || p > 65535 || strings.ContainsAny(host, "/@ ") {
		return "", fmt.Errorf("expected host:port or a port, got %q", s)
	}
	if host == "" {
		host = "127.0.0.1"
	}
	return net.JoinHostPort(host, strconv.Itoa(p)), nil
}

// WebsiteRemoved is p, the entry of VhostsPort, without its website: the
// vhosts share the entry and stay.
func (p ForwardedPort) WebsiteRemoved() ForwardedPort {
	return ForwardedPort{Port: p.Port, Vhosts: p.Vhosts, HideSites: p.HideSites}
}
