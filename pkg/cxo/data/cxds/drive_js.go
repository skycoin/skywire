//go:build js

// Package cxds pkg/cxo/data/cxds/drive_js.go c2-net-cxo
//
// js/wasm stubs so skyobject compiles, as bbolt does not build there. They return an
// error, and wasm uses the in-memory CXDS.
package cxds

import (
	"errors"

	"github.com/skycoin/skywire/pkg/cxo/data"
)

// errNoDiskDB is returned by the on-disk constructors on js/wasm.
var errNoDiskDB = errors.New("cxds: on-disk (bbolt) datastore is unavailable under js/wasm — use InMemoryDB")

// DriveOptions mirrors the non-js type so callers (skyobject/container.go) compile
// unchanged. Only NoSync is referenced; it has no effect here.
type DriveOptions struct {
	NoSync bool
}

// NewDriveCXDS is a js/wasm stub — always errors (no on-disk DB under js/wasm).
func NewDriveCXDS(string) (data.CXDS, error) { return nil, errNoDiskDB }

// NewDriveCXDSWithOptions is a js/wasm stub — always errors.
func NewDriveCXDSWithOptions(string, DriveOptions) (data.CXDS, error) { return nil, errNoDiskDB }
