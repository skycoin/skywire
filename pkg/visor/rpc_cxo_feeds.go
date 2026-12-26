// Package visor pkg/visor/rpc_cxo_feeds.go c3-vis-core
//
// RPC adapter for the CXO user-feed registry. Feed lifecycle is in cxo_user_feeds.go.
package visor

import (
	"fmt"

	"github.com/skycoin/skywire/pkg/util/rpcutil"
	"github.com/skycoin/skywire/pkg/visor/logserver"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

// RegisterCXOFeed creates a user CXO TreeStore feed on dmsgPort under the visor's PK.
func (r *RPC) RegisterCXOFeed(req *visorapi.RegisterCXOFeedRequest, _ *struct{}) (err error) {
	defer rpcutil.LogCall(r.log, "RegisterCXOFeed", req)(nil, &err)
	if req == nil {
		return fmt.Errorf("nil request")
	}
	return r.visor.RegisterCXOFeed(req.Name, req.DmsgPort, req.Description)
}

// UnregisterCXOFeed stops the named user feed (no-op for unknown
// names). The reserved system feed name "stats" cannot be removed.
func (r *RPC) UnregisterCXOFeed(name *string, _ *struct{}) (err error) {
	defer rpcutil.LogCall(r.log, "UnregisterCXOFeed", name)(nil, &err)
	if name == nil {
		return fmt.Errorf("nil request")
	}
	return r.visor.UnregisterCXOFeed(*name)
}

// ListCXOFeeds returns system and user feeds, like the logserver's /feeds.
func (r *RPC) ListCXOFeeds(_ *struct{}, out *[]logserver.CXOFeedEntry) (err error) {
	defer rpcutil.LogCall(r.log, "ListCXOFeeds", nil)(out, &err)
	*out = r.visor.ListCXOFeeds()
	return nil
}
