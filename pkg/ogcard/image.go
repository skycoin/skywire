//go:build !mobile

// Package ogcard pkg/ogcard/image.go c3-vis-core
package ogcard

import _ "embed"

// SkywireJPEG is the Skywire link preview image, 1280x640.
//
//go:embed skywire-card.jpg
var SkywireJPEG []byte
