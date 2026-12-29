//go:build cxfx

package graphics

import (
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
)

// browserLibraryMissing ends a program that calls sys/al in a browser. al
// needs OpenAL, which the js/wasm build does not have.
func browserLibraryMissing(prgrm *ast.CXProgram) {
	ast.RuntimeFaultRaise(prgrm, "sys/al is not in the browser build of cx, which draws sys/gl on WebGL2")
}

// OpAlCloseDevice ends the program, see browserLibraryMissing.
func OpAlCloseDevice(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	browserLibraryMissing(prgrm)
}

// OpAlDeleteBuffers ends the program, see browserLibraryMissing.
func OpAlDeleteBuffers(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	browserLibraryMissing(prgrm)
}

// OpAlDeleteSources ends the program, see browserLibraryMissing.
func OpAlDeleteSources(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	browserLibraryMissing(prgrm)
}

// OpAlDeviceError ends the program, see browserLibraryMissing.
func OpAlDeviceError(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	browserLibraryMissing(prgrm)
}

// OpAlError ends the program, see browserLibraryMissing.
func OpAlError(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	browserLibraryMissing(prgrm)
}

// OpAlExtensions ends the program, see browserLibraryMissing.
func OpAlExtensions(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	browserLibraryMissing(prgrm)
}

// OpAlOpenDevice ends the program, see browserLibraryMissing.
func OpAlOpenDevice(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	browserLibraryMissing(prgrm)
}

// OpAlPauseSources ends the program, see browserLibraryMissing.
func OpAlPauseSources(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	browserLibraryMissing(prgrm)
}

// OpAlPlaySources ends the program, see browserLibraryMissing.
func OpAlPlaySources(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	browserLibraryMissing(prgrm)
}

// OpAlRenderer ends the program, see browserLibraryMissing.
func OpAlRenderer(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	browserLibraryMissing(prgrm)
}

// OpAlRewindSources ends the program, see browserLibraryMissing.
func OpAlRewindSources(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	browserLibraryMissing(prgrm)
}

// OpAlStopSources ends the program, see browserLibraryMissing.
func OpAlStopSources(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	browserLibraryMissing(prgrm)
}

// OpAlVendor ends the program, see browserLibraryMissing.
func OpAlVendor(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	browserLibraryMissing(prgrm)
}

// OpAlVersion ends the program, see browserLibraryMissing.
func OpAlVersion(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	browserLibraryMissing(prgrm)
}

// OpAlGenBuffers ends the program, see browserLibraryMissing.
func OpAlGenBuffers(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	browserLibraryMissing(prgrm)
}

// OpAlBufferData ends the program, see browserLibraryMissing.
func OpAlBufferData(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	browserLibraryMissing(prgrm)
}

// OpAlGenSources ends the program, see browserLibraryMissing.
func OpAlGenSources(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	browserLibraryMissing(prgrm)
}

// OpAlSourceBuffersProcessed ends the program, see browserLibraryMissing.
func OpAlSourceBuffersProcessed(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	browserLibraryMissing(prgrm)
}

// OpAlSourceBuffersQueued ends the program, see browserLibraryMissing.
func OpAlSourceBuffersQueued(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	browserLibraryMissing(prgrm)
}

// OpAlSourceQueueBuffers ends the program, see browserLibraryMissing.
func OpAlSourceQueueBuffers(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	browserLibraryMissing(prgrm)
}

// OpAlSourceState ends the program, see browserLibraryMissing.
func OpAlSourceState(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	browserLibraryMissing(prgrm)
}

// OpAlSourceUnqueueBuffers ends the program, see browserLibraryMissing.
func OpAlSourceUnqueueBuffers(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	browserLibraryMissing(prgrm)
}
