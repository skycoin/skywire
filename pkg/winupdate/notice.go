// Package winupdate pkg/winupdate/notice.go c3-vis-update
package winupdate

import (
	"fmt"
	"net/http"
	"regexp"
	"strings"

	"github.com/skycoin/skywire/pkg/releasesig"
)

// NoticeNew returns an updater that only finds newer releases, for a system
// such as linux or darwin where a package manager or the user installs them.
func NoticeNew(version, system string) (*Updater, error) {
	trusted, err := releasesig.TrustedKeys()
	if err != nil {
		return nil, err
	}
	return &Updater{
		Version:      version,
		NoticeSystem: system,
		ReleasesURL:  ReleasesURL,
		Trusted:      trusted,
		HTTP:         &http.Client{},
	}, nil
}

var archiveLine = regexp.MustCompile(`^[0-9A-Fa-f]{64} [ *]skywire-(v\d+\.\d+\.\d+)-([a-z0-9]+)-[a-z0-9-]+\.tar\.xz$`)

// releaseOf finds the release of a checksums file that has an archive for
// system. It has no installer.
func releaseOf(checksums, system string) (installer, error) {
	for line := range strings.Lines(checksums) {
		m := archiveLine.FindStringSubmatch(strings.TrimSpace(line))
		if m != nil && m[2] == system {
			return installer{release: m[1]}, nil
		}
	}
	return installer{}, fmt.Errorf("the newest release has no archive for %s", system)
}
