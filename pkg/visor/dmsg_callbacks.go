// Package visor pkg/visor/dmsg_callbacks.go c3-vis-core
package visor

import (
	"context"

	"github.com/skycoin/skywire/pkg/app/appevent"
	dmsg "github.com/skycoin/skywire/pkg/dmsg/dmsg"
)

// dmsgSessionCallbacks tells the apps about each dmsg session that starts or ends.
func dmsgSessionCallbacks(events *appevent.Broadcaster) *dmsg.ClientCallbacks {
	return &dmsg.ClientCallbacks{
		OnSessionDial: func(network, addr string) error {
			data := appevent.TCPDialData{RemoteNet: network, RemoteAddr: addr}
			_ = events.Broadcast(context.Background(), appevent.NewEvent(appevent.TCPDial, data)) //nolint:errcheck
			// An error returned here would cancel the session dial.
			return nil
		},
		OnSessionDisconnect: func(network, addr string, _ error) {
			data := appevent.TCPCloseData{RemoteNet: network, RemoteAddr: addr}
			_ = events.Broadcast(context.Background(), appevent.NewEvent(appevent.TCPClose, data)) //nolint:errcheck
		},
	}
}
