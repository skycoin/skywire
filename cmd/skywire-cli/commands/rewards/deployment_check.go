// Package clirewards cmd/skywire-cli/commands/rewards/deployment_check.go c4-vis-cli
package clirewards

import (
	"encoding/json"
	"slices"
	"strings"

	"github.com/skycoin/skywire/deployment"
	"github.com/skycoin/skywire/pkg/cipher"
)

// deploymentMismatch names what in the services of a survey is not the production
// deployment's, or returns "". An older survey may lack a key that was added since.
func deploymentMismatch(surveyServices json.RawMessage) string {
	var reported deployment.Services
	if len(surveyServices) == 0 || json.Unmarshal(surveyServices, &reported) != nil {
		return "no service configuration"
	}
	prod := deployment.Prod
	for _, service := range []struct{ name, reported, want string }{
		{"dmsg discovery", reported.DmsgDiscovery, prod.DmsgDiscovery},
		{"transport discovery", reported.TransportDiscovery, prod.TransportDiscovery},
		{"address resolver", reported.AddressResolver, prod.AddressResolver},
		{"route finder", reported.RouteFinder, prod.RouteFinder},
		{"service discovery", reported.ServiceDiscovery, prod.ServiceDiscovery},
	} {
		if strings.TrimSuffix(service.reported, "/") != service.want {
			return service.name
		}
	}
	for _, keys := range []struct {
		name           string
		reported, want []cipher.PubKey
	}{
		{"route setup nodes", reported.RouteSetupNodes, prod.RouteSetupNodes},
		{"transport setup nodes", reported.TransportSetupPKs, prod.TransportSetupPKs},
		{"survey whitelist", reported.SurveyWhitelist, prod.SurveyWhitelist},
	} {
		if !slices.ContainsFunc(keys.want, func(pk cipher.PubKey) bool { return slices.Contains(keys.reported, pk) }) {
			return keys.name
		}
	}
	return ""
}
