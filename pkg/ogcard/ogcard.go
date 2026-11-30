// Package ogcard pkg/ogcard/ogcard.go c3-vis-core
package ogcard

import _ "embed"

// SkywireJPEG is the Skywire link preview image, 1280x640.
//
//go:embed skywire-card.jpg
var SkywireJPEG []byte

// SkywirePath is where a site serves SkywireJPEG.
const SkywirePath = "/og-skywire-card.jpg"
