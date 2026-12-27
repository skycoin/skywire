//go:build !js

// Package cliwisp cmd/skywire-cli/commands/wisp/origin.go c4-vis-cli
//
// Refuses the WebSocket of a website that the user did not allow with --origin.
package cliwisp

import (
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
)

// originSet is the websites that may connect. A browser lets every page connect to this
// computer and only names the website in the Origin header (RFC 6455, section 10.2).
type originSet struct {
	all     bool
	origins map[string]bool
}

// originSetParse reads the values of --origin.
func originSetParse(values []string) (originSet, error) {
	set := originSet{origins: map[string]bool{}}
	for _, value := range values {
		if value == "*" {
			set.all = true
			continue
		}
		u, err := url.Parse(value)
		if err != nil || u.Scheme == "" || u.Host == "" || strings.Trim(u.Path, "/") != "" || u.RawQuery != "" || u.User != nil {
			return originSet{}, fmt.Errorf("--origin %q is not a website such as https://next.linuxontab.com", value)
		}
		set.origins[originName(u)] = true
	}
	return set, nil
}

func originName(u *url.URL) string {
	return strings.ToLower(u.Scheme + "://" + u.Host)
}

// allows reports whether r may connect. Programs send no Origin, and a page from this
// computer or from the IP address that r asks for is as trusted as the server.
func (set originSet) allows(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" || set.all {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil {
		return false
	}
	if set.origins[originName(u)] {
		return true
	}
	ip := net.ParseIP(u.Hostname())
	if ip == nil {
		return strings.EqualFold(u.Hostname(), "localhost")
	}
	// A name is not compared, since a website can point its own name here.
	return ip.IsLoopback() || ip.Equal(net.ParseIP(hostWithoutPort(r.Host)))
}

func hostWithoutPort(hostPort string) string {
	host, _, err := net.SplitHostPort(hostPort)
	if err != nil {
		host = hostPort
	}
	return strings.Trim(host, "[]")
}

// originCheck passes on to next what set allows and calls onRefuse for the rest.
func originCheck(set originSet, next http.Handler, onRefuse func(origin string)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !set.allows(r) {
			onRefuse(r.Header.Get("Origin"))
			http.Error(w, "this website is not allowed, start wisp serve with --origin", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}
