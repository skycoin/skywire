package clirewards

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/deployment"
	"github.com/skycoin/skywire/pkg/cipher"
)

func TestDeploymentMismatch(t *testing.T) {
	own, _ := cipher.GenerateKeyPair()
	for name, tc := range map[string]struct {
		change func(*deployment.Services)
		want   string
	}{
		"as deployed":                 {func(*deployment.Services) {}, ""},
		"own setup node added":        {func(s *deployment.Services) { s.RouteSetupNodes = append(s.RouteSetupNodes, own) }, ""},
		"from before a key was added": {func(s *deployment.Services) { s.TransportSetupPKs = s.TransportSetupPKs[:1] }, ""},
		"own discovery":               {func(s *deployment.Services) { s.TransportDiscovery = "dmsg://" + own.Hex() + ":80" }, "transport discovery"},
		"only own setup nodes":        {func(s *deployment.Services) { s.RouteSetupNodes = []cipher.PubKey{own} }, "route setup nodes"},
		"survey keys removed":         {func(s *deployment.Services) { s.SurveyWhitelist = nil }, "survey whitelist"},
	} {
		p := deployment.Prod
		// What pkg/visor/survey.go reports.
		s := deployment.Services{
			DmsgDiscovery: p.DmsgDiscovery, TransportDiscovery: p.TransportDiscovery, AddressResolver: p.AddressResolver,
			RouteFinder: p.RouteFinder, ServiceDiscovery: p.ServiceDiscovery, StunServers: p.StunServers,
			RouteSetupNodes:   append([]cipher.PubKey(nil), p.RouteSetupNodes...),
			TransportSetupPKs: append([]cipher.PubKey(nil), p.TransportSetupPKs...),
			SurveyWhitelist:   append([]cipher.PubKey(nil), p.SurveyWhitelist...),
		}
		tc.change(&s)
		raw, err := json.Marshal(s)
		require.NoError(t, err)
		require.Equal(t, tc.want, deploymentMismatch(raw), name)
	}
	require.NotEmpty(t, deploymentMismatch(nil))
	require.NotEmpty(t, deploymentMismatch(json.RawMessage(`"x"`)))
}

// surveyServicesProd is the services part of a survey from the production deployment.
func surveyServicesProd(t *testing.T) string {
	t.Helper()
	raw, err := json.Marshal(deployment.Prod)
	require.NoError(t, err)
	return string(raw)
}
