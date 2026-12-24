//go:build !windows && !plan9

package shell

import (
	"math"

	"github.com/0magnet/u-root/pkg/ls"
)

// fileOwnerUnknown reports whether fi has no owner, which u-root marks with
// uid MaxUint32.
func fileOwnerUnknown(fi ls.FileInfo) bool {
	return fi.UID == math.MaxUint32
}
