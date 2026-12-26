// Package visor pkg/visor/init_router_listener.go c3-vis-core
package visor

import (
	"context"

	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/skyenv"
)

// initRouterListener opens DmsgAwaitSetupPort (136) before initRouter, so early dials
// find a listener. On failure initRouter opens its own.
func initRouterListener(_ context.Context, v *Visor, log *logging.Logger) error {
	if v.dmsgC == nil {
		return nil
	}
	lis, err := v.dmsgC.Listen(skyenv.DmsgAwaitSetupPort)
	if err != nil {
		log.WithError(err).
			WithField("port", skyenv.DmsgAwaitSetupPort).
			Debug("Pre-open of await-setup listener failed; router will open it")
		return nil
	}
	v.initLock.Lock()
	v.awaitSetupListener = lis
	v.initLock.Unlock()
	return nil
}
