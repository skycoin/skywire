// Package clirpc cmd/skywire-cli/commands/rpc/appargs.go c4-vis-cli
package clirpc

import (
	"errors"
	"fmt"

	"github.com/skycoin/skywire/pkg/visor/visorapi"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

// AppArgsMerge sets the given flags, strings or bools, in the stored args of an app and keeps
// the others. A port other than 0 becomes the app's routing port.
func AppArgsMerge(rc visorapi.API, appName string, given map[string]any, port uint16) error {
	state, err := rc.App(appName)
	if err != nil {
		return err
	}
	args := append([]string{}, state.Args...)
	for name, value := range given {
		if args, err = visorconfig.AppArgsSet(args, name, value); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
	}
	var portErr error
	if port != 0 {
		// This call drops the stored args, so they are written after it, also when it fails.
		portErr = rc.DoCustomSetting(appName, map[string]any{"appPort": port})
	}
	return errors.Join(portErr, rc.SetAppArgs(appName, args))
}
