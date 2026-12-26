// Package visor pkg/visor/geo_summary.go c3-vis-core
package visor

import (
	"sync"

	"github.com/oschwald/geoip2-golang/v2"

	"github.com/skycoin/skywire/pkg/geoip"
)

// geoSummary is a shared, lazily opened handle to the embedded geoip db, so summaries do
// not reopen it. It matches the db that policy_provider.go uses.
var geoSummary struct {
	once sync.Once
	mu   sync.Mutex
	db   *geoip2.Reader // nil when OpenEmbedded failed
	// byIP caches each lookup, since every Summary poll asks again for
	// the same transport IPs and a City lookup allocates.
	byIP map[string]string
}

// geoCountryForIP returns the ISO country code for ip, or "" if unknown. It is safe for
// concurrent use.
func geoCountryForIP(ip string) string {
	if ip == "" {
		return ""
	}
	geoSummary.once.Do(func() {
		if db, err := geoip.Shared(); err == nil {
			geoSummary.db = db
		}
	})
	if geoSummary.db == nil {
		return ""
	}
	geoSummary.mu.Lock()
	defer geoSummary.mu.Unlock()
	if cc, ok := geoSummary.byIP[ip]; ok {
		return cc
	}
	cc := ""
	if res, err := geoip.Lookup(geoSummary.db, ip); err == nil && res != nil {
		cc = res.CountryCode
	}
	if geoSummary.byIP == nil || len(geoSummary.byIP) >= geoSummaryCacheMax {
		geoSummary.byIP = make(map[string]string)
	}
	geoSummary.byIP[ip] = cc
	return cc
}

// geoSummaryCacheMax bounds the cache. It is reset when full, which only
// costs a fresh lookup per IP.
const geoSummaryCacheMax = 4096
