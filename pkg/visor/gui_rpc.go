//go:build !withoutsystray && !tinygo

// Package visor pkg/visor/gui_rpc.go c3-vis-core
package visor

import (
	"errors"
	"net"
	"net/rpc"
	"sync"
	"time"

	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/servicedisc"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

const (
	trayRPCPoll        = 2 * time.Second
	trayRPCDialTimeout = 2 * time.Second
	trayServersPoll    = 15 * time.Second
)

// trayRPC is the connection of the tray to the visor. The visor can be restarted while the
// tray stays, so the connection is made again when it is lost.
type trayRPC struct {
	addr string
	log  *logging.Logger

	mx  sync.Mutex
	api visorapi.API
}

// trayRPCConnect waits until a visor answers at addr.
func trayRPCConnect(addr string, log *logging.Logger) *trayRPC {
	r := &trayRPC{addr: addr, log: log}
	r.connect()
	return r
}

func (r *trayRPC) connect() {
	r.log.Info("Connecting to RPC")
	for r.dial() != nil {
		r.log.Warn("RPC connection failed. Try again in 2 seconds.")
		time.Sleep(trayRPCPoll)
	}
}

// client is nil until the first connection.
func (r *trayRPC) client() visorapi.API {
	r.mx.Lock()
	defer r.mx.Unlock()
	return r.api
}

func (r *trayRPC) dial() error {
	conn, err := net.DialTimeout("tcp", r.addr, trayRPCDialTimeout)
	if err != nil {
		return err
	}
	r.mx.Lock()
	old := r.api
	r.api = visorapi.NewRPCClient(r.log, conn, visorapi.RPCPrefix, 0)
	r.mx.Unlock()
	if old != nil {
		_ = old.Close() //nolint:errcheck
	}
	r.log.Info("RPC Connection established")
	return nil
}

// suspended asks the visor whether it is suspended. An error that the visor did not send
// means that the connection is gone, and a new one is tried.
func (r *trayRPC) suspended() (bool, error) {
	suspended, err := r.client().Suspended()
	if _, answered := errors.AsType[rpc.ServerError](err); err == nil || answered {
		return suspended, err
	}
	if dialErr := r.dial(); dialErr != nil {
		return false, dialErr
	}
	return r.client().Suspended()
}

// trayServersWait asks the visor for the servers until it has some. A visor that just
// started has no list yet.
func trayServersWait(visor *trayRPC, services func(visorapi.API, string, string) ([]servicedisc.Service, error), poll time.Duration) []servicedisc.Service {
	for {
		found, err := services(visor.client(), "", "")
		if err == nil && len(found) > 0 {
			return found
		}
		if err != nil {
			visor.log.WithError(err).Warn("The visor gave no list of servers. Try again later.")
		}
		time.Sleep(poll)
	}
}

func trayServerTitle(service *servicedisc.Service) string {
	country := "NA"
	if service.Geo != nil {
		country = service.Geo.Country
	}
	return service.Addr.PubKey().String() + " | " + country
}
