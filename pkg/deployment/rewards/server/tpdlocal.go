// Package rewardsserver pkg/deployment/rewards/server/tpdlocal.go c3-app-rewards
//
// When TPD runs in the reward service's process, its records are read directly, else over
// dmsg and CXO.
package rewardsserver

import (
	"context"

	tpdstore "github.com/skycoin/skywire/pkg/deployment/tpd/store"
)

// TransportDiscoveryLocal reads transport discovery's records in this
// process. pkg/services/tpd implements it.
type TransportDiscoveryLocal interface {
	// TransportMetricsRead returns what GET /metrics answers for query.
	TransportMetricsRead(ctx context.Context, query tpdstore.MetricsQuery) ([]tpdstore.TransportMetric, error)
	// MetricsDaysRead returns the dates of the metrics feed's day leaves,
	// newest first.
	MetricsDaysRead() []string
	// MetricsDayPartsRead returns the parts of one day leaf of the metrics
	// feed, the bytes a subscriber receives.
	MetricsDayPartsRead(date string) ([][]byte, bool)
}

// TransportDiscoveryLookup returns this process's TPD or nil. It is asked on each use,
// since the service can be restarted.
type TransportDiscoveryLookup func() TransportDiscoveryLocal

// local returns transport discovery in this process, or nil.
func (l TransportDiscoveryLookup) local() TransportDiscoveryLocal {
	if l == nil {
		return nil
	}
	return l()
}
