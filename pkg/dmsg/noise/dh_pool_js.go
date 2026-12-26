//go:build js

// Package noise pkg/dmsg/noise/dh_pool_js.go c1-net-dmsg
package noise

// Browser pool sizing is small. js/wasm has GOMAXPROCS=1 and slow keygen, so a large pool
// competes with visor boot. A tab needs only a few sessions.
const (
	keypairPoolSize   = 8
	keypairGenerators = 1
)
