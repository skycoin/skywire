// Package appserver pkg/app/appserver/stderr.go c2-vis-appsvc
package appserver

import (
	"bufio"
	"io"
	"strings"

	"github.com/skycoin/skywire/pkg/logging"
)

// printStdErr logs app stderr lines as errors, skipping the harmless OS and library noise
// listed by getIgnoreErrs.
func printStdErr(stderr io.ReadCloser, errorLog *logging.Entry) {
	cmdStderr := bufio.NewScanner(stderr)
	iErrs := getIgnoreErrs()
	go func() {
		for cmdStderr.Scan() {
			err := cmdStderr.Text()
			if !contains(iErrs, err) {
				if err != "" {
					errorLog.Error(err)
				}
			}
		}
		// The scanner gives up on a very long line. The app must still be able to write.
		_, _ = io.Copy(io.Discard, stderr) //nolint:errcheck
	}()
}

func contains(iErrs []string, err string) bool {
	for _, iErr := range iErrs {
		if strings.Contains(err, iErr) {
			return true
		}
	}
	return false
}
