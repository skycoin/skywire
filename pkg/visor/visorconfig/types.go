// Package visorconfig pkg/visor/visorconfig/types.go c3-vis-core
// Duration's JSON methods are in types_native.go (!js), because encoding/json needs reflect
// helpers TinyGo lacks and js never serializes V1.
package visorconfig

import (
	"time"
)

// LogStore types.
const (
	FileLogStore   = "file"
	MemoryLogStore = "memory"
)

const (
	// DefaultTimeout is used for default config generation and if it is not set in config.
	DefaultTimeout = Duration(10 * time.Second)
	// DefaultLogRotationInterval is used as default for RotationInterval and if it is not set in Log.
	DefaultLogRotationInterval = Duration(time.Hour * 24 * 7)
)

// Duration wraps time.Duration for JSON. Its Marshal and Unmarshal methods are in
// types_native.go (!js).
type Duration time.Duration
