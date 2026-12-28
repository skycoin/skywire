//go:build !mobile

// Package ogcard pkg/ogcard/image.go c0-com-http
package ogcard

import _ "embed"

// SkywireJPEG is the Skywire link preview image, 1280x640.
//
//go:embed skywire-card.jpg
var SkywireJPEG []byte
