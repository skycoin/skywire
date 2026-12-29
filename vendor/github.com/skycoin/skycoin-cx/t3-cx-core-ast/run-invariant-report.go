package ast

import (
	assert "github.com/skycoin/skycoin-cx/t0-cx-core-assert"
)

// RunInvariantErrorReport ends the run of cxprogram for a lookup that cannot
// fail in a sound program and failed with err.
// STRHOT REPORTER: builds the assert text of err, #412.
//
//go:noinline
func (cxprogram *CXProgram) RunInvariantErrorReport(err error) {
	assert.RunInvariantTrue(&cxprogram.CxIrState.CxIrStateRunInvariant, false, assert.ViolationText(err.Error()))
}

// RunInvariantTypeReport ends the run of cxprogram for a type code outside
// the known types.
// STRHOT REPORTER: gives the assert its text, #412.
//
//go:noinline
func (cxprogram *CXProgram) RunInvariantTypeReport() {
	assert.RunInvariantTrue(&cxprogram.CxIrState.CxIrStateRunInvariant, false, "type is not known")
}
