// Package spec pkg/dmsg/dmsgc/spec/spec_native.go c1-net-dmsg
//
// DmsgConfig's JSON codec, tagged off WASM because encoding/json needs reflect helpers
// TinyGo lacks.
package spec

import (
	"bytes"
	"encoding/json"
)

// deploymentWithServer is the single-object wire shape, a Deployment plus visor-wide keys.
// The array shape cannot carry them.
type deploymentWithServer struct {
	Deployment
	Server *DmsgServerConfig `json:"server,omitempty"`
	// Visor-wide too. The codec drops any field not listed here.
	DirectOnly      bool `json:"direct_only,omitempty"`
	RelayMaxStreams int  `json:"relay_max_streams,omitempty"`
	// LocalRelay is visor-wide too. Without this key the codec drops it on read and write.
	LocalRelay *DmsgLocalRelayConfig `json:"local_relay,omitempty"`
}

// UnmarshalJSON accepts one Deployment object or an array and fills Deployments and the
// mirror fields.
func (c *DmsgConfig) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimLeft(data, " \t\n\r")
	if len(trimmed) > 0 && trimmed[0] == '[' {
		if err := json.Unmarshal(data, &c.Deployments); err != nil {
			return err
		}
	} else {
		var single deploymentWithServer
		if err := json.Unmarshal(data, &single); err != nil {
			return err
		}
		c.Deployments = []Deployment{single.Deployment}
		c.Server = single.Server
		c.DirectOnly = single.DirectOnly
		c.RelayMaxStreams = single.RelayMaxStreams
		c.LocalRelay = single.LocalRelay
	}
	c.mirrorPrimary()
	return nil
}

// MarshalJSON emits an object for one deployment, else an array, building one from the
// mirror fields if Deployments is empty.
func (c DmsgConfig) MarshalJSON() ([]byte, error) {
	deployments := c.Deployments
	if len(deployments) == 0 && (c.Discovery != "" || c.DiscoveryDmsg != "" || len(c.Servers) > 0 || c.SessionsCount != 0 || c.ConnectedServersType != "" || c.Protocol != "" || len(c.Carriers) > 0 || len(c.LANServers) > 0 || c.HypervisorDiscovery != "" || c.Server != nil || c.LocalRelay != nil) {
		deployments = []Deployment{c.toDeployment()}
	}
	if len(deployments) == 1 {
		return json.Marshal(deploymentWithServer{
			Deployment:      deployments[0],
			Server:          c.Server,
			DirectOnly:      c.DirectOnly,
			RelayMaxStreams: c.RelayMaxStreams,
			LocalRelay:      c.LocalRelay,
		})
	}
	return json.Marshal(deployments)
}
