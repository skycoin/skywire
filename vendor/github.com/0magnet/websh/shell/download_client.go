//go:build !noinstall

package shell

import (
	"net/http"

	"mvdan.cc/sh/v3/expand"
)

// DownloadClient gives the HTTP client a download of rawURL uses.
type DownloadClient = func(rawURL string, env expand.Environ) *http.Client
