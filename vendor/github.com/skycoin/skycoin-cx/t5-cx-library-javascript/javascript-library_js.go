// VIOLATION HOST-134: P, runs JavaScript of the page without a limit once enabled. It needs the new command
// cx-host-abi.javascript_function-call.

package javascript

import (
	"math"
	"syscall/js"

	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
	"github.com/skycoin/skycoin-cx/t2-cx-core-runstate"
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
	"github.com/skycoin/skycoin-cx/t4-cx-runtime-extension"
)

// LibraryName is the name --enable takes for sys/js.
const LibraryName = "js"

// Library is sys/js for a js/wasm host to register with
// extension.LibraryRegister or cx.MainWithLibraries.
func Library() extension.Library {
	return extension.Library{
		LibraryName:   LibraryName,
		LibraryRunEnd: valueReferenceTableReset,
		LibraryFunctions: []extension.Function{
			{FunctionName: "js.Global", FunctionOutputs: "i32", FunctionRun: opGlobal},
			{FunctionName: "js.PropertyGet", FunctionInputs: "i32 str", FunctionOutputs: "i32", FunctionRun: opPropertyGet},
			{FunctionName: "js.PropertySet", FunctionInputs: "i32 str i32", FunctionRun: opPropertySet},
			{FunctionName: "js.IndexGet", FunctionInputs: "i32 i32", FunctionOutputs: "i32", FunctionRun: opIndexGet},
			{FunctionName: "js.IndexSet", FunctionInputs: "i32 i32 i32", FunctionRun: opIndexSet},
			{FunctionName: "js.MethodCall", FunctionInputs: "i32 str []i32", FunctionOutputs: "i32 bool", FunctionRun: opMethodCall},
			{FunctionName: "js.FunctionInvoke", FunctionInputs: "i32 []i32", FunctionOutputs: "i32 bool", FunctionRun: opFunctionInvoke},
			{FunctionName: "js.ConstructorNew", FunctionInputs: "i32 []i32", FunctionOutputs: "i32 bool", FunctionRun: opConstructorNew},
			{FunctionName: "js.ValueRelease", FunctionInputs: "i32", FunctionRun: opValueRelease},
			{FunctionName: "js.ValueOfF64", FunctionInputs: "f64", FunctionOutputs: "i32", FunctionRun: opValueOfF64},
			{FunctionName: "js.ValueOfI32", FunctionInputs: "i32", FunctionOutputs: "i32", FunctionRun: opValueOfI32},
			{FunctionName: "js.ValueOfStr", FunctionInputs: "str", FunctionOutputs: "i32", FunctionRun: opValueOfStr},
			{FunctionName: "js.ValueOfBool", FunctionInputs: "bool", FunctionOutputs: "i32", FunctionRun: opValueOfBool},
			{FunctionName: "js.ValueOfF32Slice", FunctionInputs: "[]f32", FunctionOutputs: "i32", FunctionRun: opValueOfF32Slice},
			{FunctionName: "js.ValueOfUI8Slice", FunctionInputs: "[]ui8", FunctionOutputs: "i32", FunctionRun: opValueOfUI8Slice},
			{FunctionName: "js.ValueF64", FunctionInputs: "i32", FunctionOutputs: "f64", FunctionRun: opValueF64},
			{FunctionName: "js.ValueI32", FunctionInputs: "i32", FunctionOutputs: "i32", FunctionRun: opValueI32},
			{FunctionName: "js.ValueStr", FunctionInputs: "i32", FunctionOutputs: "str", FunctionRun: opValueStr},
			{FunctionName: "js.ValueBool", FunctionInputs: "i32", FunctionOutputs: "bool", FunctionRun: opValueBool},
			{FunctionName: "js.ValueTypeCode", FunctionInputs: "i32", FunctionOutputs: "i32", FunctionRun: opValueTypeCode},
			{FunctionName: "js.ValueLengthCount", FunctionInputs: "i32", FunctionOutputs: "i32", FunctionRun: opValueLengthCount},
			{FunctionName: "js.ValueF32Slice", FunctionInputs: "i32", FunctionOutputs: "[]f32", FunctionRun: opValueF32Slice},
			{FunctionName: "js.ValueUI8Slice", FunctionInputs: "i32", FunctionOutputs: "[]ui8", FunctionRun: opValueUI8Slice},
			{FunctionName: "js.ValueEqual", FunctionInputs: "i32 i32", FunctionOutputs: "bool", FunctionRun: opValueEqual},
			{FunctionName: "js.FunctionMake", FunctionOutputs: "i32", FunctionRun: opFunctionMake},
			{FunctionName: "js.FunctionCallNext", FunctionInputs: "i32", FunctionOutputs: "i32 bool", FunctionRun: opFunctionCallNext},
			{FunctionName: "js.PromiseAwait", FunctionInputs: "i32", FunctionOutputs: "i32 bool", FunctionRun: opPromiseAwait},
			{FunctionName: "js.FrameWait", FunctionOutputs: "f64", FunctionRun: opFrameWait},
			{FunctionName: "js.WebglContext", FunctionOutputs: "i32", FunctionRun: opWebglContext},
			{FunctionName: "js.WebglTexture", FunctionInputs: "i32", FunctionOutputs: "i32", FunctionRun: opWebglTexture},
		},
	}
}

func opGlobal(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].I32Set(prgrm, ValueReferenceGlobal)
}

func opPropertyGet(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	targetObject := valueOfReference(inputs[0].I32Get(prgrm))
	if !objectUsable(targetObject) {
		outputs[0].I32Set(prgrm, ValueReferenceUndefined)
		return
	}
	outputs[0].I32Set(prgrm, valueReferenceAdd(targetObject.Get(string(inputs[1].StrBytesGet(prgrm)))))
}

func opPropertySet(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	if targetObject := valueOfReference(inputs[0].I32Get(prgrm)); objectUsable(targetObject) {
		targetObject.Set(string(inputs[1].StrBytesGet(prgrm)), valueOfReference(inputs[2].I32Get(prgrm)))
	}
}

func opIndexGet(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	targetObject := valueOfReference(inputs[0].I32Get(prgrm))
	if !objectUsable(targetObject) {
		outputs[0].I32Set(prgrm, ValueReferenceUndefined)
		return
	}
	outputs[0].I32Set(prgrm, valueReferenceAdd(targetObject.Index(int(inputs[1].I32Get(prgrm)))))
}

func opIndexSet(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	if targetObject := valueOfReference(inputs[0].I32Get(prgrm)); objectUsable(targetObject) {
		targetObject.SetIndex(int(inputs[1].I32Get(prgrm)), valueOfReference(inputs[2].I32Get(prgrm)))
	}
}

// argumentsArray returns a JavaScript array of the values of references.
func argumentsArray(references []int32) js.Value {
	values := make([]any, len(references))
	for index, reference := range references {
		values[index] = valueOfReference(reference)
	}
	return js.Global().Get("Array").Call("of", values...)
}

// VIOLATION: state outside a value passed in. Owner: t5-cx-library-javascript;
// made once, the JavaScript function that turns an exception into a result.
var exceptionCatchingApply js.Value

// callCatching runs kind 0, a call of function with thisValue, or kind 1, a
// new of function, and returns the result, or the exception and false. A Go
// panic from an exception would end the run, so the try is in JavaScript.
func callCatching(kind int, function, thisValue js.Value, arguments js.Value) (js.Value, bool) {
	if exceptionCatchingApply.IsUndefined() {
		exceptionCatchingApply = js.Global().Get("Function").New("kind", "callee", "self", "args",
			"try { return [true, kind === 1 ? Reflect.construct(callee, args) : Reflect.apply(callee, self, args)]; } catch (e) { return [false, e]; }")
	}
	outcome := exceptionCatchingApply.Invoke(kind, function, thisValue, arguments)
	return outcome.Index(1), outcome.Index(0).Bool()
}

func outcomeSet(prgrm *ast.CXProgram, outputs []ast.CXValue, callResult js.Value, completed bool) {
	outputs[0].I32Set(prgrm, valueReferenceAdd(callResult))
	outputs[1].BoolSet(prgrm, !completed)
}

// opMethodCall calls the method of an object. Its second output is true when
// the call threw, and the first is then the exception.
func opMethodCall(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	targetObject := valueOfReference(inputs[0].I32Get(prgrm))
	var method js.Value
	if objectUsable(targetObject) {
		method = targetObject.Get(string(inputs[1].StrBytesGet(prgrm)))
	}
	callResult, completed := callCatching(0, method, targetObject, argumentsArray(inputs[2].SliceI32Get(prgrm)))
	outcomeSet(prgrm, outputs, callResult, completed)
}

func opFunctionInvoke(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	callResult, completed := callCatching(0, valueOfReference(inputs[0].I32Get(prgrm)), js.Undefined(), argumentsArray(inputs[1].SliceI32Get(prgrm)))
	outcomeSet(prgrm, outputs, callResult, completed)
}

func opConstructorNew(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	callResult, completed := callCatching(1, valueOfReference(inputs[0].I32Get(prgrm)), js.Undefined(), argumentsArray(inputs[1].SliceI32Get(prgrm)))
	outcomeSet(prgrm, outputs, callResult, completed)
}

func opValueRelease(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	valueReferenceRelease(inputs[0].I32Get(prgrm))
}

func opValueOfF64(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].I32Set(prgrm, valueReferenceAdd(js.ValueOf(inputs[0].F64Get(prgrm))))
}

func opValueOfI32(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].I32Set(prgrm, valueReferenceAdd(js.ValueOf(int(inputs[0].I32Get(prgrm)))))
}

func opValueOfStr(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].I32Set(prgrm, valueReferenceAdd(js.ValueOf(string(inputs[0].StrBytesGet(prgrm)))))
}

func opValueOfBool(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].I32Set(prgrm, valueReferenceAdd(js.ValueOf(inputs[0].BoolGet(prgrm))))
}

// sliceBytesInput returns the bytes of the elements of a slice input.
func sliceBytesInput(prgrm *ast.CXProgram, input *ast.CXValue, elementSizeBytes valuetypes.Pointer) []byte {
	return ast.SliceElementsGet(prgrm, input.PtrGet(prgrm), elementSizeBytes)
}

// typedArrayOfBytes returns a new typed array of the constructor named
// arrayName holding a copy of content, little endian as wasm memory is.
func typedArrayOfBytes(arrayName string, content []byte) js.Value {
	bytesArray := js.Global().Get("Uint8Array").New(len(content))
	js.CopyBytesToJS(bytesArray, content)
	if arrayName == "Uint8Array" {
		return bytesArray
	}
	return js.Global().Get(arrayName).New(bytesArray.Get("buffer"))
}

func opValueOfF32Slice(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].I32Set(prgrm, valueReferenceAdd(typedArrayOfBytes("Float32Array", sliceBytesInput(prgrm, &inputs[0], 4))))
}

func opValueOfUI8Slice(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].I32Set(prgrm, valueReferenceAdd(typedArrayOfBytes("Uint8Array", sliceBytesInput(prgrm, &inputs[0], 1))))
}

func opValueF64(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	javascriptValue := valueOfReference(inputs[0].I32Get(prgrm))
	numberRead := math.NaN()
	if javascriptValue.Type() == js.TypeNumber {
		numberRead = javascriptValue.Float()
	}
	outputs[0].F64Set(prgrm, numberRead)
}

// opValueI32 is the number truncated toward zero, 0 for a value that is not
// a number.
func opValueI32(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	javascriptValue := valueOfReference(inputs[0].I32Get(prgrm))
	var numberRead int32
	if javascriptValue.Type() == js.TypeNumber {
		numberRead = int32(javascriptValue.Float())
	}
	outputs[0].I32Set(prgrm, numberRead)
}

// opValueStr is String(value) of JavaScript.
func opValueStr(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	javascriptValue := valueOfReference(inputs[0].I32Get(prgrm))
	text := ""
	if javascriptValue.Type() == js.TypeString {
		text = javascriptValue.String()
	} else {
		text = js.Global().Call("String", javascriptValue).String()
	}
	outputs[0].StrBytesSet(prgrm, []byte(text))
}

func opValueBool(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].BoolSet(prgrm, valueOfReference(inputs[0].I32Get(prgrm)).Truthy())
}

// opValueTypeCode is the js.Type of Go: 0 undefined, 1 null, 2 boolean,
// 3 number, 4 string, 5 symbol, 6 object and 7 function.
func opValueTypeCode(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].I32Set(prgrm, int32(valueOfReference(inputs[0].I32Get(prgrm)).Type()))
}

// opValueLengthCount is the length property, 0 when there is none.
func opValueLengthCount(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	javascriptValue := valueOfReference(inputs[0].I32Get(prgrm))
	var count int32
	if objectUsable(javascriptValue) {
		if lengthProperty := javascriptValue.Get("length"); lengthProperty.Type() == js.TypeNumber {
			count = int32(lengthProperty.Int())
		}
	}
	outputs[0].I32Set(prgrm, count)
}

// sliceOutputOfTypedArray writes a new CX slice with a copy of the elements
// of a typed array or array buffer view, elementSizeBytes each.
// GCREACH: allocates the output slice, which adds to the GC pressure, see
// docs/GarbageCollector.md.
func sliceOutputOfTypedArray(prgrm *ast.CXProgram, output *ast.CXValue, javascriptValue js.Value, elementSizeBytes int) {
	var count int
	var bytesView js.Value
	if objectUsable(javascriptValue) && javascriptValue.Get("buffer").Truthy() {
		byteCount := javascriptValue.Get("byteLength").Int()
		count = byteCount / elementSizeBytes
		bytesView = js.Global().Get("Uint8Array").New(javascriptValue.Get("buffer"), javascriptValue.Get("byteOffset"), count*elementSizeBytes)
	}
	slice := ast.SliceResizeEx(prgrm, 0, valuetypes.IntToPtrCast(count), valuetypes.IntToPtrCast(elementSizeBytes))
	if prgrm.RuntimeFaultRaised() {
		return
	}
	if count > 0 {
		js.CopyBytesToGo(ast.SliceElementsGet(prgrm, slice, valuetypes.IntToPtrCast(elementSizeBytes)), bytesView)
	}
	output.PtrSet(prgrm, slice)
}

func opValueF32Slice(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	sliceOutputOfTypedArray(prgrm, &outputs[0], valueOfReference(inputs[0].I32Get(prgrm)), 4)
}

func opValueUI8Slice(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	sliceOutputOfTypedArray(prgrm, &outputs[0], valueOfReference(inputs[0].I32Get(prgrm)), 1)
}

// opValueEqual is the === of JavaScript.
func opValueEqual(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	outputs[0].BoolSet(prgrm, valueOfReference(inputs[0].I32Get(prgrm)).Equal(valueOfReference(inputs[1].I32Get(prgrm))))
}

// opFunctionMake returns a JavaScript function that keeps the arguments of
// each call for FunctionCallNext and returns undefined. A CX program runs on
// one goroutine, so a call from the page waits until the program asks for
// it instead of running CX code in the middle of another call.
func opFunctionMake(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	var reference int32
	function := js.FuncOf(func(this js.Value, arguments []js.Value) any {
		values := make([]any, len(arguments))
		for index, argument := range arguments {
			values[index] = argument
		}
		queue := append(valueReferences.ValueReferenceCallQueues[reference], js.Global().Get("Array").Call("of", values...))
		if len(queue) > functionCallQueueLimit {
			queue = queue[1:]
		}
		valueReferences.ValueReferenceCallQueues[reference] = queue
		return nil
	})
	reference = valueReferenceAdd(function.Value)
	valueReferences.ValueReferenceFunctions[reference] = function
	outputs[0].I32Set(prgrm, reference)
}

// opFunctionCallNext takes the oldest call of a function of FunctionMake and
// returns the array of its arguments and true, or undefined and false.
func opFunctionCallNext(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	reference := inputs[0].I32Get(prgrm)
	queue := valueReferences.ValueReferenceCallQueues[reference]
	if len(queue) == 0 {
		outputs[0].I32Set(prgrm, ValueReferenceUndefined)
		outputs[1].BoolSet(prgrm, false)
		return
	}
	valueReferences.ValueReferenceCallQueues[reference] = queue[1:]
	outputs[0].I32Set(prgrm, valueReferenceAdd(queue[0]))
	outputs[1].BoolSet(prgrm, true)
}

// opPromiseAwait waits for a promise, or any value as Promise.resolve takes
// it, and returns its value and true, or the reason it was rejected and
// false. The page runs while the program waits.
func opPromiseAwait(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	settled := make(chan struct{})
	var callResult js.Value
	var fulfilled bool
	onFulfilled := js.FuncOf(func(this js.Value, arguments []js.Value) any {
		callResult, fulfilled = arguments[0], true
		close(settled)
		return nil
	})
	onRejected := js.FuncOf(func(this js.Value, arguments []js.Value) any {
		callResult = arguments[0]
		close(settled)
		return nil
	})
	js.Global().Get("Promise").Call("resolve", valueOfReference(inputs[0].I32Get(prgrm))).Call("then", onFulfilled, onRejected)
	previous := prgrm.CxRunState.CxRunStateCodeSet(runstate.CxRunStateCodeHostAnswerWait)
	<-settled
	prgrm.CxRunState.CxRunStateCodeSet(previous)
	onFulfilled.Release()
	onRejected.Release()
	outputs[0].I32Set(prgrm, valueReferenceAdd(callResult))
	outputs[1].BoolSet(prgrm, fulfilled)
}

// opFrameWait waits for the next animation frame, or 16 ms where there is
// none as in Node, so the page draws and runs its events, and returns the
// time of the frame in milliseconds.
func opFrameWait(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
	frame := make(chan float64, 1)
	callback := js.FuncOf(func(this js.Value, arguments []js.Value) any {
		milliseconds := js.Global().Get("performance").Call("now").Float()
		if len(arguments) > 0 && arguments[0].Type() == js.TypeNumber {
			milliseconds = arguments[0].Float()
		}
		frame <- milliseconds
		return nil
	})
	if requestFrame := js.Global().Get("requestAnimationFrame"); requestFrame.Type() == js.TypeFunction {
		requestFrame.Invoke(callback)
	} else {
		js.Global().Call("setTimeout", callback, 16)
	}
	previous := prgrm.CxRunState.CxRunStateCodeSet(runstate.CxRunStateCodeScreenFrameWait)
	milliseconds := <-frame
	prgrm.CxRunState.CxRunStateCodeSet(previous)
	callback.Release()
	outputs[0].F64Set(prgrm, milliseconds)
}
