//go:build !js

// Package noise pkg/dmsg/noise/dh_pool_native.go c1-net-dmsg
package noise

// Native pool sizing, for hundreds of peers redialing at once after a deployment restart.
const (
	keypairPoolSize   = 512
	keypairGenerators = 4
)
