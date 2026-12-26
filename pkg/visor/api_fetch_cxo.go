// Package visor pkg/visor/api_fetch_cxo.go c3-vis-core
// FetchCXO returns a feed path's cached CXO payload or a miss reason. Add a feed with a
// subscriber in api_*_subscriber.go and a case below.
package visor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

// FetchCXO implements API.
func (v *Visor) FetchCXO(args visorapi.FetchCXOArgs) (*visorapi.FetchCXOResult, error) {
	switch args.Feed {
	case "tpd-metrics":
		// Path is "metrics/days/<n>".
		days := daysFromPath(args.Path, "metrics/days/")
		if days <= 0 {
			return &visorapi.FetchCXOResult{Reason: "invalid path for tpd-metrics: " + args.Path}, nil
		}
		body, ts, err := v.FetchTransportMetricsCXO(days)
		if err != nil {
			if errors.Is(err, ErrTPDMetricsNotReady) {
				return &visorapi.FetchCXOResult{Reason: "tpd-metrics: cache miss"}, nil
			}
			return &visorapi.FetchCXOResult{Reason: "tpd-metrics: " + err.Error()}, nil
		}
		return &visorapi.FetchCXOResult{Hit: true, Body: body, LastRootAt: ts}, nil

	case "tpd-uptime":
		days := daysFromPath(args.Path, "uptimes/days/")
		if days <= 0 {
			return &visorapi.FetchCXOResult{Reason: "invalid path for tpd-uptime: " + args.Path}, nil
		}
		body, ts, err := v.FetchVisorUptimeCXO(days)
		if err != nil {
			if errors.Is(err, ErrTPDUptimeNotReady) {
				return &visorapi.FetchCXOResult{Reason: "tpd-uptime: cache miss"}, nil
			}
			return &visorapi.FetchCXOResult{Reason: "tpd-uptime: " + err.Error()}, nil
		}
		return &visorapi.FetchCXOResult{Hit: true, Body: body, LastRootAt: ts}, nil

	case "sd-services":
		// Path is "type/<typeName>", matching SD's /api/services?type= and served from
		// FeedSDServices.
		const prefix = "type/"
		if !strings.HasPrefix(args.Path, prefix) {
			return &visorapi.FetchCXOResult{Reason: "invalid path for sd-services: " + args.Path}, nil
		}
		serviceType := args.Path[len(prefix):]
		if serviceType == "" {
			return &visorapi.FetchCXOResult{Reason: "sd-services: missing service type"}, nil
		}
		// AcquireFor FeedSDServices so its sync runs, or a visor with no other consumer always
		// misses.
		if mgr := v.CXOSubMgr(); mgr != nil {
			mgr.AcquireFor(TabCLIServices)
			defer mgr.ReleaseFor(TabCLIServices)
			// On a cold snapshot, wait briefly for the first sync, or a short-lived CLI caller always
			// falls back to dmsg-http.
			if _, ok := v.servicesFromCXO(serviceType, "", ""); !ok {
				ctx, cancel := context.WithTimeout(context.Background(), feedFirstSyncTimeout(FeedSDServices))
				_, _ = mgr.RefreshNow(ctx, FeedSDServices) //nolint:errcheck
				cancel()
			}
		}
		services, ok := v.servicesFromCXO(serviceType, "", "")
		if !ok {
			return &visorapi.FetchCXOResult{Reason: "sd-services: cache miss"}, nil
		}
		body, err := json.Marshal(services)
		if err != nil {
			return &visorapi.FetchCXOResult{Reason: "sd-services: marshal: " + err.Error()}, nil
		}
		return &visorapi.FetchCXOResult{Hit: true, Body: body, LastRootAt: time.Now()}, nil

	case "tpd-all-transports":
		// Path is "with-self" or "without-self".
		var withSelf bool
		switch args.Path {
		case "with-self":
			withSelf = true
		case "without-self":
			withSelf = false
		default:
			return &visorapi.FetchCXOResult{Reason: "invalid path for tpd-all-transports: " + args.Path}, nil
		}
		body, err := v.FetchAllTransportsCXO(context.Background(), withSelf, 20*time.Second)
		if err != nil {
			if errors.Is(err, ErrTPDAllTransportsNotReady) {
				return &visorapi.FetchCXOResult{Reason: "tpd-all-transports: cache miss"}, nil
			}
			return &visorapi.FetchCXOResult{Reason: "tpd-all-transports: " + err.Error()}, nil
		}
		return &visorapi.FetchCXOResult{Hit: true, Body: body, LastRootAt: time.Now()}, nil

	case "tpd-stats":
		// Path is "network", "versions" or "daily". These are republished on a timer, so LastRootAt
		// is a real freshness signal.
		if _, ok := statsPathForKind(args.Path); !ok {
			return &visorapi.FetchCXOResult{Reason: "invalid path for tpd-stats: " + args.Path}, nil
		}
		body, ts, err := v.FetchTPDStatsCXO(args.Path)
		if err != nil {
			if errors.Is(err, ErrTPDStatsNotReady) {
				return &visorapi.FetchCXOResult{Reason: "tpd-stats: cache miss"}, nil
			}
			return &visorapi.FetchCXOResult{Reason: "tpd-stats: " + err.Error()}, nil
		}
		return &visorapi.FetchCXOResult{Hit: true, Body: body, LastRootAt: ts}, nil

	case "tpd-perkey":
		// Path is "keys": the /all-transports/per-key-stats body.
		if args.Path != "keys" {
			return &visorapi.FetchCXOResult{Reason: "invalid path for tpd-perkey: " + args.Path}, nil
		}
		body, ts, err := v.FetchTPDPerKeyCXO()
		if err != nil {
			if errors.Is(err, ErrTPDPerKeyNotReady) {
				return &visorapi.FetchCXOResult{Reason: "tpd-perkey: cache miss"}, nil
			}
			return &visorapi.FetchCXOResult{Reason: "tpd-perkey: " + err.Error()}, nil
		}
		return &visorapi.FetchCXOResult{Hit: true, Body: body, LastRootAt: ts}, nil

	default:
		return &visorapi.FetchCXOResult{Reason: "unknown feed: " + args.Feed}, nil
	}
}

// CXOStatus returns each feed's state for `cli visor cxo status`, empty without a manager.
// No feeds yet is not an error.
func (v *Visor) CXOStatus() ([]visorapi.FeedStatus, error) {
	mgr := v.CXOSubMgr()
	if mgr == nil {
		return []visorapi.FeedStatus{}, nil
	}
	return mgr.Status(), nil
}

// CXORefreshFeed forces a fresh sync of a feed, blocking until success or timeout, and
// returns the status after it.
func (v *Visor) CXORefreshFeed(args visorapi.CXORefreshArgs) (*visorapi.FeedStatus, error) {
	mgr := v.CXOSubMgr()
	if mgr == nil {
		return nil, errors.New("CXO subscription manager not initialized (no DMSG client?)")
	}
	feed, ok := CXOFeedFromString(args.Feed)
	if !ok {
		return nil, fmt.Errorf("unknown feed %q (valid: tpd-metrics, tpd-uptime, sd-services, dmsgd-clients-by-server, tpd-all-transports, tpd-stats, tpd-perkey)", args.Feed)
	}
	timeout := args.Timeout
	if timeout <= 0 {
		timeout = feedFirstSyncTimeout(feed) + 5*time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	st, err := mgr.RefreshNow(ctx, feed)
	return &st, err
}

// daysFromPath returns the trailing integer of "<prefix>N", or 0 on a parse miss.
func daysFromPath(path, prefix string) int {
	if len(path) <= len(prefix) || path[:len(prefix)] != prefix {
		return 0
	}
	rest := path[len(prefix):]
	n := 0
	for _, c := range rest {
		if c < '0' || c > '9' {
			return 0
		}
		n = n*10 + int(c-'0')
	}
	return n
}
