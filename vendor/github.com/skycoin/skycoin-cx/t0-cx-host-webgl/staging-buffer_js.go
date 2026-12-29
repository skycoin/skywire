package webgl

import (
	"encoding/binary"
	"math"
	"syscall/js"
)

// stagingBytesEnsure grows the staging ArrayBuffer to sizeBytes and returns
// its Uint8Array. One buffer serves every upload, so a frame allocates no
// JavaScript array.
func stagingBytesEnsure(sizeBytes int) js.Value {
	if sizeBytes > webglState.WebglStagingCapacityBytes {
		capacity := 4096
		for capacity < sizeBytes {
			capacity *= 2
		}
		buffer := js.Global().Get("ArrayBuffer").New(capacity)
		webglState.WebglStagingBytes = js.Global().Get("Uint8Array").New(buffer)
		webglState.WebglStagingFloats = js.Global().Get("Float32Array").New(buffer)
		webglState.WebglStagingCapacityBytes = capacity
	}
	return webglState.WebglStagingBytes
}

// stagingBytesCopy copies values into the staging buffer and returns its
// Uint8Array, of which the first len(values) bytes are values.
func stagingBytesCopy(values []byte) js.Value {
	staging := stagingBytesEnsure(len(values))
	js.CopyBytesToJS(staging, values)
	return staging
}

// stagingPackedFloatsCopy copies the little endian float32 values a CX
// program packed into the staging buffer and returns a Float32Array of the
// whole floats among them. WebAssembly memory is little endian too.
func stagingPackedFloatsCopy(packed []byte) js.Value {
	floatCount := len(packed) / 4
	stagingBytesCopy(packed[:floatCount*4])
	return webglState.WebglStagingFloats.Call("subarray", 0, floatCount)
}

// stagingFloatsCopy copies values into the staging buffer and returns a
// Float32Array of exactly len(values) floats.
func stagingFloatsCopy(values []float32) js.Value {
	packedBytes := len(values) * 4
	if cap(webglState.WebglStagingPacked) < packedBytes {
		webglState.WebglStagingPacked = make([]byte, packedBytes)
	}
	packed := webglState.WebglStagingPacked[:packedBytes]
	for index, floatValue := range values {
		binary.LittleEndian.PutUint32(packed[index*4:], math.Float32bits(floatValue))
	}
	return stagingPackedFloatsCopy(packed)
}

// integersFromBytes reads the little endian int32 values a CX program packed.
func integersFromBytes(packed []byte) []int32 {
	integers := make([]int32, len(packed)/4)
	for index := range integers {
		integers[index] = int32(binary.LittleEndian.Uint32(packed[index*4:]))
	}
	return integers
}
