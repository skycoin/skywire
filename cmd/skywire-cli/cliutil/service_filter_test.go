// Package cliutil cmd/skywire-cli/cliutil/service_filter_test.go c4-vis-cli
package cliutil

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/servicedisc"
)

func TestServiceFilter(t *testing.T) {
	const one = "02a49bc0aa1b5b78f638e9189be4ed095bac5d6839c828465a8350f80ac07629c0"
	const two = "03717576ada5b1744e395c66c2bb11cea73b0e23d0dcd54422139b1a7f12e962c4"
	body := `[{"address":"` + one + `:3","geo":{"country":"US"},"version":"v1.3.10"},{"address":"` + two + `:3","version":"v1.3.9"}]`
	keys := func(list []servicedisc.Service) []string {
		found := []string{}
		for _, svc := range list {
			found = append(found, svc.Addr.PubKey().String())
		}
		return found
	}
	for name, tc := range map[string]struct {
		filter ServiceFilter
		want   []string
	}{
		"none":    {ServiceFilter{}, []string{one, two}},
		"pk":      {ServiceFilter{PK: two}, []string{two}},
		"country": {ServiceFilter{Country: "US"}, []string{one}},
		"version": {ServiceFilter{Version: "v1.3.9"}, []string{two}},
		"minimum": {ServiceFilter{MinVersion: "1.3.10"}, []string{one}},
		"maximum": {ServiceFilter{MaxVersion: "1.3.9"}, []string{two}},
	} {
		list, err := tc.filter.Matching(body)
		require.NoError(t, err, name)
		require.Equal(t, tc.want, keys(list), name)
	}
	_, err := ServiceFilter{}.Matching("")
	require.Error(t, err, "no answer is not an empty network")
	_, err = ServiceFilter{MinVersion: "x"}.Matching(body)
	require.Error(t, err)

	all, err := ServiceFilter{}.Matching(body)
	require.NoError(t, err)
	uptimes := `[{"pk":"` + one + `","on":true}]`
	online, err := ServicesByStatus(all, uptimes, true)
	require.NoError(t, err)
	require.Equal(t, []string{one}, keys(online))
	offline, err := ServicesByStatus(all, uptimes, false)
	require.NoError(t, err)
	require.Equal(t, []string{two}, keys(offline))
}

// The JSON list shows the servers that the plain list shows.
func TestServicesListed(t *testing.T) {
	const up = "02a49bc0aa1b5b78f638e9189be4ed095bac5d6839c828465a8350f80ac07629c0"
	const down = "03717576ada5b1744e395c66c2bb11cea73b0e23d0dcd54422139b1a7f12e962c4"
	body := `[{"address":"` + up + `:3"},{"address":"` + down + `:3"}]`
	for name, tc := range map[string]struct {
		filter       ServiceFilter
		offline, all bool
		want         []string
		asked        bool
	}{
		"default":           {want: []string{up}, asked: true},
		"noton":             {all: true, want: []string{up, down}},
		"offline":           {offline: true, want: []string{down}, asked: true},
		"offline and noton": {offline: true, all: true, want: []string{down}, asked: true},
		"by key":            {filter: ServiceFilter{PK: down}, want: []string{down}},
	} {
		asked := false
		list, err := tc.filter.Listed(body, tc.offline, tc.all, func() string {
			asked = true
			return `[{"pk":"` + up + `","on":true},{"pk":"` + down + `","on":false}]`
		})
		require.NoError(t, err, name)
		keys := []string{}
		for _, svc := range list {
			keys = append(keys, svc.Addr.PubKey().String())
		}
		require.Equal(t, tc.want, keys, name)
		require.Equal(t, tc.asked, asked, name)
	}
}
