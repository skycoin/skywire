//go:build js

// Package idxdb pkg/cxo/data/idxdb/drive_js.go c2-net-cxo
//
// js/wasm stubs so skyobject compiles, as bbolt does not build there. A wasm visor uses
// the in-memory index instead.
package idxdb

import (
	"errors"

	"github.com/skycoin/skywire/pkg/cxo/data"
)

// errNoDiskDB is returned by the on-disk constructors on js/wasm.
var errNoDiskDB = errors.New("idxdb: on-disk (bbolt) index is unavailable under js/wasm — use InMemoryDB")

// DriveOptions mirrors the non-js type so callers compile unchanged.
type DriveOptions struct {
	NoSync bool
}

// NewDriveIdxDB is a js/wasm stub — always errors (no on-disk DB under js/wasm).
func NewDriveIdxDB(string) (data.IdxDB, error) { return nil, errNoDiskDB }

// NewDriveIdxDBWithOptions is a js/wasm stub — always errors.
func NewDriveIdxDBWithOptions(string, DriveOptions) (data.IdxDB, error) { return nil, errNoDiskDB }
