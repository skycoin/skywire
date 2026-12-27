// Package clirpc cmd/skywire-cli/commands/rpc/routingsession.go c4-vis-cli
package clirpc

import (
	"errors"
	"fmt"

	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

// RoutingSessionOpts holds routing options shared by the app-start commands. A nil field
// leaves that visor setting untouched.
type RoutingSessionOpts struct {
	ExistingTP *bool   // SetExistingTPOnly
	LocalRoute *bool   // SetForceLocalRoutes
	MuxMode    *string // SetMuxMode — "" / "auto" skipped (router default)
	MinHops    *uint16 // SetMinHops — 0 is rejected (disables routing)
}

// ApplyRoutingSession applies the non-nil options (min-hops 0 is an error). There is no
// route count because that is the routing policy's job and it would persist visor-wide.
func ApplyRoutingSession(rc visorapi.API, o RoutingSessionOpts) error {
	if o.ExistingTP != nil {
		if err := rc.SetExistingTPOnly(*o.ExistingTP); err != nil {
			return fmt.Errorf("failed to set existing-transport-only mode: %w", err)
		}
	}
	if o.LocalRoute != nil {
		if err := rc.SetForceLocalRoutes(*o.LocalRoute); err != nil {
			return fmt.Errorf("failed to set force-local-routes mode: %w", err)
		}
	}
	if o.MuxMode != nil && *o.MuxMode != "" && *o.MuxMode != "auto" {
		if err := rc.SetMuxMode(*o.MuxMode); err != nil {
			return fmt.Errorf("failed to set mux mode: %w", err)
		}
	}
	if o.MinHops != nil {
		if *o.MinHops == 0 {
			return errors.New("--min-hops=0 disables routing; pick at least 1")
		}
		if err := rc.SetMinHops(*o.MinHops); err != nil {
			return fmt.Errorf("failed to set min-hops: %w", err)
		}
	}
	return nil
}
