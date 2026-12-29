// VIOLATION HOST-135: P, holds objects of the page.
// It needs the new command cx-host-abi.javascript_function-call.

package javascript

import (
	"syscall/js"
)

// The references every run starts with. They are never released.
const (
	ValueReferenceUndefined  int32 = 0
	ValueReferenceNull       int32 = 1
	ValueReferenceGlobal     int32 = 2
	valueReferenceFixedCount       = 3
)

// functionCallQueueLimit is the most calls a function of FunctionMake keeps
// for FunctionCallNext. A call past it drops the oldest.
const functionCallQueueLimit = 1024

// ValueReferenceTable holds the JavaScript values a program has references to. A
// released reference is reused by the next value.
type ValueReferenceTable struct {
	ValueReferenceValues []js.Value
	ValueReferenceFree   []int32
	// ValueReferenceFunctions are the functions FunctionMake made, by reference,
	// which ValueRelease releases on the Go side too.
	ValueReferenceFunctions map[int32]js.Func
	// ValueReferenceCallQueues are the calls of each function of FunctionMake
	// that FunctionCallNext has not taken, each an array of its arguments.
	ValueReferenceCallQueues map[int32][]js.Value
}

// VIOLATION: state outside a value passed in. Owner: t5-cx-library-javascript;
// the referencers of t4-cx-runtime-extension take only the program.
var valueReferences ValueReferenceTable

// valueReferenceTableReset drops every reference but the fixed ones, at the start
// and the end of each run.
func valueReferenceTableReset() {
	for _, function := range valueReferences.ValueReferenceFunctions {
		function.Release()
	}
	valueReferences = ValueReferenceTable{
		ValueReferenceValues:     []js.Value{js.Undefined(), js.Null(), js.Global()},
		ValueReferenceFunctions:  map[int32]js.Func{},
		ValueReferenceCallQueues: map[int32][]js.Value{},
	}
}

// valueReferenceAdd keeps value and returns its reference. undefined and null get
// their fixed references.
func valueReferenceAdd(javascriptValue js.Value) int32 {
	if valueReferences.ValueReferenceValues == nil {
		valueReferenceTableReset()
	}
	switch {
	case javascriptValue.IsUndefined():
		return ValueReferenceUndefined
	case javascriptValue.IsNull():
		return ValueReferenceNull
	}
	if count := len(valueReferences.ValueReferenceFree); count > 0 {
		reference := valueReferences.ValueReferenceFree[count-1]
		valueReferences.ValueReferenceFree = valueReferences.ValueReferenceFree[:count-1]
		valueReferences.ValueReferenceValues[reference] = javascriptValue
		return reference
	}
	valueReferences.ValueReferenceValues = append(valueReferences.ValueReferenceValues, javascriptValue)
	return int32(len(valueReferences.ValueReferenceValues) - 1)
}

// valueOfReference returns the value of reference, undefined for a reference that
// was never given or was released.
func valueOfReference(reference int32) js.Value {
	if valueReferences.ValueReferenceValues == nil {
		valueReferenceTableReset()
	}
	if reference < 0 || int(reference) >= len(valueReferences.ValueReferenceValues) {
		return js.Undefined()
	}
	return valueReferences.ValueReferenceValues[reference]
}

// valueReferenceRelease forgets the value of reference so its reference is reused.
func valueReferenceRelease(reference int32) {
	if reference < valueReferenceFixedCount || int(reference) >= len(valueReferences.ValueReferenceValues) || valueReferences.ValueReferenceValues[reference].IsUndefined() {
		return
	}
	if function, found := valueReferences.ValueReferenceFunctions[reference]; found {
		function.Release()
		delete(valueReferences.ValueReferenceFunctions, reference)
		delete(valueReferences.ValueReferenceCallQueues, reference)
	}
	valueReferences.ValueReferenceValues[reference] = js.Undefined()
	valueReferences.ValueReferenceFree = append(valueReferences.ValueReferenceFree, reference)
}

// objectUsable reports whether a property of value can be read without an
// exception, which a Go panic would turn into the end of the run.
func objectUsable(javascriptValue js.Value) bool {
	return !javascriptValue.IsUndefined() && !javascriptValue.IsNull()
}
