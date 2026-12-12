//go:build !android

// Package cliptyfs cmd/skywire-cli/commands/ptyfs/documents_other.go c4-vis-cli
package cliptyfs

import "github.com/skycoin/skywire/pkg/ptyfsdocuments"

// Documents is nil where mounts are FUSE mounts rather than document
// provider roots (visor.Options.PtyFsDocuments).
var Documents *ptyfsdocuments.Provider
