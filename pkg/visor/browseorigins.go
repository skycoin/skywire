// Package visor pkg/visor/browseorigins.go c3-vis-core
// Which app origins a browse origin accepts content from, untagged so CI tests it. A mistake
// only shows as a handshake timeout.
package visor

import (
	"fmt"
	"net/url"
	"slices"
	"strings"
)

// normalizeVOrigins validates browse_v_origin, origins or "*", the only check on who may
// inject content. "*" suits a browse domain shared by apps.
func normalizeVOrigins(raw string) (string, error) {
	var out []string
	open := false
	for part := range strings.SplitSeq(raw, ",") {
		o := strings.TrimSpace(part)
		switch {
		case o == "":
			continue
		case o == "*":
			open = true
			continue
		}
		u, err := url.Parse(o)
		if err != nil || u.Scheme == "" || u.Host == "" {
			return "", fmt.Errorf("browse_v_origin: %q is not an origin (want scheme://host[:port], or *)", o)
		}
		if u.Path != "" && u.Path != "/" {
			return "", fmt.Errorf("browse_v_origin: %q has a path; an origin is scheme://host[:port]", o)
		}
		if u.RawQuery != "" || u.Fragment != "" {
			return "", fmt.Errorf("browse_v_origin: %q has a query or fragment; an origin is scheme://host[:port]", o)
		}
		origin := u.Scheme + "://" + u.Host
		if !hasOrigin(out, origin) {
			out = append(out, origin)
		}
	}
	if open {
		// One "*" settles it; listing origins beside it would read as a
		// restriction that is not being applied.
		return "*", nil
	}
	if len(out) == 0 {
		return "", fmt.Errorf("browse_v_origin: no origin given")
	}
	return strings.Join(out, ","), nil
}

func hasOrigin(ss []string, s string) bool {
	return slices.Contains(ss, s)
}
