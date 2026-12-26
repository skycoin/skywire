// Package visor pkg/visor/api_state_roles.go c3-vis-core
// The `roles` section of `visor state`, what the visor does for the network: dmsg server,
// dmsg relay (#4789) and transit (#4788).
package visor

import (
	"cmp"
	"slices"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/skyenv"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

// dmsgSessionView is the handful of fields the roles section needs from a live
// dmsg session, extracted so the assembly below is a pure function.
type dmsgSessionView struct {
	PK        cipher.PubKey
	Carrier   string
	Streams   int
	LatencyMS float64
}

// RolesSnapshot builds the roles section, leaving an uninitialized role at zero.
func (v *Visor) RolesSnapshot() *visorapi.RolesSnapshot {
	r := &visorapi.RolesSnapshot{DmsgServer: dmsgServerRole(v.conf, v.dmsgSrvRole.Load())}
	if srv := v.dmsgSrv.Load(); srv != nil {
		r.DmsgServer.SessionCount, r.DmsgServer.PeerCount, r.DmsgServer.Clients = dmsgServerSessions(srv)
	}
	if v.conf != nil {
		r.PK = confPK(v.conf)
		if v.conf.Routing != nil {
			r.NoTransit = v.conf.Routing.NoTransit
		}
	}

	if v.dmsgC == nil {
		return r
	}
	sessions := make([]dmsgSessionView, 0, 8)
	for _, s := range v.dmsgC.AllSessions() {
		sessions = append(sessions, dmsgSessionView{
			PK:        s.RemotePK(),
			Carrier:   s.Carrier(),
			Streams:   s.NumStreams(),
			LatencyMS: float64(s.LastPing()) / 1e6,
		})
	}
	r.DmsgRelay = dmsgRelayRole(
		v.dmsgC.RelayPeers(),
		sessions,
		v.dmsgC.RelaySessionStreams(),
		v.dmsgC.RelayedStreams(),
		v.dmsgC.MaxRelayedStreams(),
		v.dmsgC.RelayRefused(),
	)
	return r
}

// dmsgServerRole overlays what the running server recorded on the config, live nil meaning
// none started.
func dmsgServerRole(conf *visorconfig.V1, live *visorapi.DmsgServerRole) visorapi.DmsgServerRole {
	var role visorapi.DmsgServerRole
	if conf != nil && conf.Dmsg != nil && conf.Dmsg.Server != nil {
		s := conf.Dmsg.Server
		role.Enabled = s.Enabled
		role.ConfigPath = s.ConfigPath
		if s.Enabled {
			if s.ConfigPath != "" {
				role.Mode = dmsgServerModeConfigPath
			} else {
				role.Mode = dmsgServerModeOwnKey
				role.OwnKey = true
				role.PK = confPK(conf)
				role.LocalAddress = s.LocalAddress
				role.PublicAddress = s.PublicAddress
			}
		}
	}
	if live == nil {
		return role
	}
	// The running server is authoritative for address, key and start time.
	out := *live
	out.Enabled = true
	out.Running = true
	if out.ConfigPath == "" {
		out.ConfigPath = role.ConfigPath
	}
	return out
}

// confPK is the visor's public key, safe on a half-built config.
func confPK(conf *visorconfig.V1) cipher.PubKey {
	if conf == nil || conf.Common == nil {
		return cipher.PubKey{}
	}
	return conf.PK
}

// dmsgServer modes; see DmsgServerRole.Mode.
const (
	dmsgServerModeOwnKey     = "own_key"
	dmsgServerModeConfigPath = "config_path"
)

// dmsgRelayRole builds the relay role from the client's nominees and sessions, attached
// peers' stream counts and slot use.
func dmsgRelayRole(nominees []cipher.PubKey, sessions []dmsgSessionView,
	clientStreams map[cipher.PubKey]int, relayed, maxStreams, refused int) visorapi.DmsgRelayRole {

	role := visorapi.DmsgRelayRole{
		Port:              skyenv.DmsgRelayPort,
		RelayPeers:        sortedPKs(nominees),
		RelayedStreams:    relayed,
		MaxRelayedStreams: maxStreams,
		RelayRefused:      refused,
	}

	nominated := make(map[cipher.PubKey]struct{}, len(nominees))
	for _, pk := range nominees {
		nominated[pk] = struct{}{}
	}
	for _, s := range sessions {
		if _, ok := nominated[s.PK]; !ok {
			continue
		}
		role.Attached = append(role.Attached, visorapi.DmsgRelayAttachment(s))
	}
	slices.SortFunc(role.Attached, func(a, b visorapi.DmsgRelayAttachment) int {
		return cmp.Compare(a.PK.String(), b.PK.String())
	})

	for pk, n := range clientStreams {
		role.RelayClients = append(role.RelayClients, visorapi.DmsgRelayClient{PK: pk, Streams: n})
	}
	slices.SortFunc(role.RelayClients, func(a, b visorapi.DmsgRelayClient) int {
		return cmp.Compare(a.PK.String(), b.PK.String())
	})
	return role
}

// dmsgServerSessions returns the server's own view of sessions and streams. Discovery only
// has stale client claims.
func dmsgServerSessions(srv *dmsg.Server) (total, peers int, clients []visorapi.DmsgServerClient) {
	sessions := srv.GetSessions()
	clients = make([]visorapi.DmsgServerClient, 0, len(sessions))
	for pk, ses := range sessions {
		if ses == nil {
			continue
		}
		peer := srv.PeerServer(pk)
		if peer {
			peers++
		}
		clients = append(clients, visorapi.DmsgServerClient{
			PK:      pk,
			Streams: ses.NumStreams(),
			Peer:    peer,
		})
	}
	// Stable order: a caller diffing two snapshots must not see map iteration
	// masquerading as churn.
	slices.SortFunc(clients, func(a, b visorapi.DmsgServerClient) int {
		return cmp.Compare(a.PK.String(), b.PK.String())
	})
	return len(clients), peers, clients
}
