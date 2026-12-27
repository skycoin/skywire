// Package app pkg/app/dial_errors.go c2-vis-appsvc
package app

import (
	"errors"
	"strings"

	"github.com/skycoin/skywire/pkg/router"
)

// IsNoDisjointFirstHop means stop dialing, or cause a setup-node storm (#4325). It
// matches the text because net/rpc flattens errors.
func IsNoDisjointFirstHop(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, router.ErrNoDisjointFirstHop) {
		return true
	}
	return strings.Contains(err.Error(), router.ErrNoDisjointFirstHop.Error())
}
