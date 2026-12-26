//go:build js

// Package dmsgc pkg/dmsg/dmsgc/dmsgc_js.go c2-net-dmsg
package dmsgc

// browserRelayOnly means a browser visor on its hypervisor's relay holds no server session
// or discovery entry. Off the LAN it behaves normally. #4484
const browserRelayOnly = true
