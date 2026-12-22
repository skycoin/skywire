//go:build cxfx

package graphics

import (
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
)

// browserLibraryMissing ends a program that calls sys/al in a browser. al
// needs OpenAL, which the js/wasm build does not have.
func browserLibraryMissing() {
	panic("sys/al is not in the browser build of cx, which draws sys/gl on WebGL2")
}

// OpAlCloseDevice ends the program, see browserLibraryMissing.
func OpAlCloseDevice(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	browserLibraryMissing()
}

// OpAlDeleteBuffers ends the program, see browserLibraryMissing.
func OpAlDeleteBuffers(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	browserLibraryMissing()
}

// OpAlDeleteSources ends the program, see browserLibraryMissing.
func OpAlDeleteSources(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	browserLibraryMissing()
}

// OpAlDeviceError ends the program, see browserLibraryMissing.
func OpAlDeviceError(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	browserLibraryMissing()
}

// OpAlError ends the program, see browserLibraryMissing.
func OpAlError(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	browserLibraryMissing()
}

// OpAlExtensions ends the program, see browserLibraryMissing.
func OpAlExtensions(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	browserLibraryMissing()
}

// OpAlOpenDevice ends the program, see browserLibraryMissing.
func OpAlOpenDevice(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	browserLibraryMissing()
}

// OpAlPauseSources ends the program, see browserLibraryMissing.
func OpAlPauseSources(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	browserLibraryMissing()
}

// OpAlPlaySources ends the program, see browserLibraryMissing.
func OpAlPlaySources(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	browserLibraryMissing()
}

// OpAlRenderer ends the program, see browserLibraryMissing.
func OpAlRenderer(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	browserLibraryMissing()
}

// OpAlRewindSources ends the program, see browserLibraryMissing.
func OpAlRewindSources(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	browserLibraryMissing()
}

// OpAlStopSources ends the program, see browserLibraryMissing.
func OpAlStopSources(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	browserLibraryMissing()
}

// OpAlVendor ends the program, see browserLibraryMissing.
func OpAlVendor(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	browserLibraryMissing()
}

// OpAlVersion ends the program, see browserLibraryMissing.
func OpAlVersion(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	browserLibraryMissing()
}

// OpAlGenBuffers ends the program, see browserLibraryMissing.
func OpAlGenBuffers(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	browserLibraryMissing()
}

// OpAlBufferData ends the program, see browserLibraryMissing.
func OpAlBufferData(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	browserLibraryMissing()
}

// OpAlGenSources ends the program, see browserLibraryMissing.
func OpAlGenSources(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	browserLibraryMissing()
}

// OpAlSourceBuffersProcessed ends the program, see browserLibraryMissing.
func OpAlSourceBuffersProcessed(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	browserLibraryMissing()
}

// OpAlSourceBuffersQueued ends the program, see browserLibraryMissing.
func OpAlSourceBuffersQueued(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	browserLibraryMissing()
}

// OpAlSourceQueueBuffers ends the program, see browserLibraryMissing.
func OpAlSourceQueueBuffers(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	browserLibraryMissing()
}

// OpAlSourceState ends the program, see browserLibraryMissing.
func OpAlSourceState(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	browserLibraryMissing()
}

// OpAlSourceUnqueueBuffers ends the program, see browserLibraryMissing.
func OpAlSourceUnqueueBuffers(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	browserLibraryMissing()
}
