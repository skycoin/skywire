// Package cliconfig cmd/skywire-cli/commands/config/envfile_template.go c4-vis-cli
//
// Lets `skywire autoconfig` write the SKYENV template once if it is missing, since installs
// with no package hook never get /etc/skywire.conf and then have nothing to edit.
package cliconfig

import (
	"strings"
)

// EnvFileTemplate returns the SKYENV template for this OS with only PKGENV or USRENV
// uncommented, which decides where every other path resolves.
func EnvFileTemplate(pkgEnv bool) string {
	tpl := envfileTemplate
	key := "PKGENV"
	if !pkgEnv {
		key = "USRENV"
	}
	return uncommentLine(tpl, "#"+key+"=")
}

// uncommentLine strips the leading '#' from the first line starting with prefix. If none
// matches, the template is returned unchanged and not corrupted.
func uncommentLine(tpl, prefix string) string {
	lines := strings.Split(tpl, "\n")
	for i, line := range lines {
		if strings.HasPrefix(strings.TrimSpace(line), prefix) {
			lines[i] = strings.Replace(line, "#", "", 1)
			return strings.Join(lines, "\n")
		}
	}
	return tpl
}
