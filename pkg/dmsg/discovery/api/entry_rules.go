// Package api pkg/dmsg/discovery/api/entry_rules.go c3-net-discovery
package api

import (
	"errors"
	"net/http"

	"github.com/skycoin/skywire/pkg/dmsg/disc"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/httpauth"
)

// serverAddressAllowed refuses a server entry that points at this machine.
func (a *API) serverAddressAllowed(server *disc.Server) bool {
	if server == nil || a.testMode {
		return true
	}
	loopback, err := isLoopbackAddr(server.Address)
	if err != nil {
		log.WithError(err).Warn("Failed to parse a server's address")
	}
	return !loopback
}

// assignServerType decides whether a server is official. The type in the
// entry is only a passphrase from the server and is never stored as sent.
func (a *API) assignServerType(entry *disc.Entry) {
	if entry.Server == nil {
		return
	}
	knowsPassphrase := a.authPassphrase != "" && entry.Server.ServerType == a.authPassphrase
	if knowsPassphrase || a.OfficialServers[entry.Static.Hex()] {
		entry.Server.ServerType = dmsg.DefaultOfficialDmsgServerType
		return
	}
	entry.Server.ServerType = dmsg.DefaultCommunityDmsgServerType
}

// authorizeDelete lets only the holder of an entry's key delete it. Anyone can
// read the stored entry with its signature, so that alone proves nothing.
func (a *API) authorizeDelete(r *http.Request, entry *disc.Entry) error {
	if a.enableLoadTesting {
		return nil
	}
	if caller, ok := httpauth.RemotePK(r); ok && caller == entry.Static {
		return nil
	}
	if err := entry.Validate(true); err != nil {
		return err
	}
	stored, err := a.db.Entry(r.Context(), entry.Static)
	if errors.Is(err, disc.ErrKeyNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	return stored.ValidateIteration(entry)
}
