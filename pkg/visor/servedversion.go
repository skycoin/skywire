// Package visor pkg/visor/servedversion.go c3-vis-core
package visor

import (
	"github.com/skycoin/skywire/pkg/wasmhv/execwasm"

	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"sync"

	"github.com/skycoin/skywire/pkg/buildinfo"
	"github.com/skycoin/skywire/pkg/wasmhv"
)

// servedVersionToken is the page placeholder filled per request, since the command module on
// disk can be rebuilt while the server runs.
const servedVersionToken = "__SKYWIRE_SERVED_VERSION__"

// deskAssetsStamp fingerprints the embedded desk client and binary version, once, so an open
// desk reloads only when they change.
var deskAssetsStamp = sync.OnceValue(func() string {
	h := sha256.New()
	h.Write(wasmhv.DeskBootJS())
	h.Write(wasmhv.BrowseJS)
	h.Write(wasmhv.ExecWorkerJS())
	h.Write(wasmhv.AutoUpdateJS)
	h.Write([]byte(buildinfo.Version()))
	return hex.EncodeToString(h.Sum(nil))[:16]
})

// servedVersion is the build fingerprint a desk page boots with and polls, plus the command
// module's stamp. It changes iff a reload would load something else.
func servedVersion(build, execWasmPath string) string {
	if s := execwasm.Stamp(execWasmPath); s != "" {
		return build + "-" + s
	}
	return build
}

// renderServedVersion fills the token, which sits in a JS string literal and needs no
// quoting.
func renderServedVersion(page []byte, version string) []byte {
	return bytes.ReplaceAll(page, []byte(servedVersionToken), []byte(version))
}
