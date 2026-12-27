// Package cliutil cmd/skywire-cli/cliutil/service_filter.go c4-vis-cli
package cliutil

import (
	"encoding/json"
	"fmt"

	"github.com/blang/semver/v4"

	"github.com/skycoin/skywire/pkg/servicedisc"
)

// ServiceFilter holds the filter flags that `proxy list` and `vpn list` share.
// An empty field does not filter.
type ServiceFilter struct {
	PK         string
	Country    string
	Version    string
	MinVersion string
	MaxVersion string
}

// Matching returns the services in body, the answer of the service discovery,
// that pass the filter.
func (f ServiceFilter) Matching(body string) ([]servicedisc.Service, error) {
	var list []servicedisc.Service
	if err := json.Unmarshal([]byte(body), &list); err != nil {
		return nil, fmt.Errorf("failed to parse service discovery response: %w", err)
	}
	var lowest, highest semver.Version
	var err error
	if f.MinVersion != "" {
		if lowest, err = semver.ParseTolerant(f.MinVersion); err != nil {
			return nil, fmt.Errorf("invalid minimum version %q: %w", f.MinVersion, err)
		}
	}
	if f.MaxVersion != "" {
		if highest, err = semver.ParseTolerant(f.MaxVersion); err != nil {
			return nil, fmt.Errorf("invalid maximum version %q: %w", f.MaxVersion, err)
		}
	}
	matching := []servicedisc.Service{}
	for _, svc := range list {
		if f.PK != "" && svc.Addr.PubKey().String() != f.PK {
			continue
		}
		if f.Country != "" && (svc.Geo == nil || svc.Geo.Country != f.Country) {
			continue
		}
		if f.Version != "" && svc.Version != f.Version {
			continue
		}
		if f.MinVersion != "" || f.MaxVersion != "" {
			v, err := semver.ParseTolerant(svc.Version)
			if err != nil || f.MinVersion != "" && v.LT(lowest) || f.MaxVersion != "" && v.GT(highest) {
				continue
			}
		}
		matching = append(matching, svc)
	}
	return matching, nil
}

// Listed returns the matching services that are online, as the plain list does, or only the
// offline ones, or all. A service looked up by key is returned whatever its status.
func (f ServiceFilter) Listed(body string, offline, all bool, uptimes func() string) ([]servicedisc.Service, error) {
	list, err := f.Matching(body)
	if err != nil || (!offline && (all || f.PK != "")) {
		return list, err
	}
	return ServicesByStatus(list, uptimes(), !offline)
}

// ServicesByStatus keeps the services whose visor is online, or offline, by
// the answer of the uptime tracker.
func ServicesByStatus(list []servicedisc.Service, uptimes string, online bool) ([]servicedisc.Service, error) {
	var rows []struct {
		PK string `json:"pk"`
		On bool   `json:"on"`
	}
	if err := json.Unmarshal([]byte(uptimes), &rows); err != nil {
		return nil, fmt.Errorf("failed to parse uptime data: %w", err)
	}
	onlinePKs := make(map[string]bool)
	for _, row := range rows {
		onlinePKs[row.PK] = row.On
	}
	kept := []servicedisc.Service{}
	for _, svc := range list {
		if onlinePKs[svc.Addr.PubKey().String()] == online {
			kept = append(kept, svc)
		}
	}
	return kept, nil
}
