package extension

import (
	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
)

// The adapters wrap a plain Go function of a common shape as a Binding, so a
// library binds it with Bind and writes no handler. Each is named after the
// CX types it takes and returns: None for no value, Str for str and Go
// string, Bytes for []ui8 and Go []byte, Err for a Go error, which CX gets as
// a str that is "" when there is none. A function of another shape gets a
// handler written by hand. They use no reflection and no generics, so a cx
// built with TinyGo binds the same way.

// Binding is a Go function as a CX function: its CX input and output types
// and the handler that converts its values.
type Binding struct {
	BindingInputs  string
	BindingOutputs string
	BindingRun     ast.OpcodeGoFunction
}

// Bind returns the Function functionName, such as strings.ToUpper, that
// runs binding.
func Bind(functionName string, binding Binding) Function {
	return Function{FunctionName: functionName, FunctionInputs: binding.BindingInputs, FunctionOutputs: binding.BindingOutputs, FunctionRun: binding.BindingRun}
}

func strInput(prgrm *ast.CXProgram, input *ast.CXValue) string {
	return string(input.StrBytesGet(prgrm))
}

func strOutput(prgrm *ast.CXProgram, output *ast.CXValue, text string) {
	output.StrBytesSet(prgrm, []byte(text))
}

// errorOutput writes the text of err to output, "" when err is nil.
func errorOutput(prgrm *ast.CXProgram, output *ast.CXValue, err error) {
	if err == nil {
		output.StrBytesSet(prgrm, nil)
		return
	}
	strOutput(prgrm, output, err.Error())
}

// bytesInput copies the []ui8 of input, so the Go function may keep it.
func bytesInput(prgrm *ast.CXProgram, input *ast.CXValue) []byte {
	return append([]byte(nil), ast.SliceElementsGet(prgrm, input.PtrGet(prgrm), 1)...)
}

// bytesOutput writes a new []ui8 holding content to output.
// GCREACH: allocates the output byte slice, which adds to the GC pressure,
// see docs/GarbageCollector.md.
func bytesOutput(prgrm *ast.CXProgram, output *ast.CXValue, content []byte) {
	slice := ast.SliceResizeEx(prgrm, 0, valuetypes.IntToPtrCast(len(content)), 1)
	if prgrm.RuntimeFaultRaised() {
		return
	}
	copy(ast.SliceElementsGet(prgrm, slice, 1), content)
	output.PtrSet(prgrm, slice)
}

// NoneToNone binds a func().
func NoneToNone(goFunction func()) Binding {
	return Binding{"", "", func(*ast.CXProgram, []ast.CXValue, []ast.CXValue) { goFunction() }}
}

// NoneToErr binds a func() error.
func NoneToErr(goFunction func() error) Binding {
	return Binding{"", "str", func(prgrm *ast.CXProgram, _ []ast.CXValue, outputs []ast.CXValue) {
		errorOutput(prgrm, &outputs[0], goFunction())
	}}
}

// NoneToBool binds a func() bool.
func NoneToBool(goFunction func() bool) Binding {
	return Binding{"", "bool", func(prgrm *ast.CXProgram, _ []ast.CXValue, outputs []ast.CXValue) {
		outputs[0].BoolSet(prgrm, goFunction())
	}}
}

// NoneToI32 binds a func() int32.
func NoneToI32(goFunction func() int32) Binding {
	return Binding{"", "i32", func(prgrm *ast.CXProgram, _ []ast.CXValue, outputs []ast.CXValue) {
		outputs[0].I32Set(prgrm, goFunction())
	}}
}

// NoneToI64 binds a func() int64.
func NoneToI64(goFunction func() int64) Binding {
	return Binding{"", "i64", func(prgrm *ast.CXProgram, _ []ast.CXValue, outputs []ast.CXValue) {
		outputs[0].I64Set(prgrm, goFunction())
	}}
}

// NoneToStr binds a func() string.
func NoneToStr(goFunction func() string) Binding {
	return Binding{"", "str", func(prgrm *ast.CXProgram, _ []ast.CXValue, outputs []ast.CXValue) {
		strOutput(prgrm, &outputs[0], goFunction())
	}}
}

// NoneToI32I32 binds a func() (int32, int32).
func NoneToI32I32(goFunction func() (int32, int32)) Binding {
	return Binding{"", "i32 i32", func(prgrm *ast.CXProgram, _ []ast.CXValue, outputs []ast.CXValue) {
		first, second := goFunction()
		outputs[0].I32Set(prgrm, first)
		outputs[1].I32Set(prgrm, second)
	}}
}

// NoneToBoolStr binds a func() (bool, string).
func NoneToBoolStr(goFunction func() (bool, string)) Binding {
	return Binding{"", "bool str", func(prgrm *ast.CXProgram, _ []ast.CXValue, outputs []ast.CXValue) {
		flag, text := goFunction()
		outputs[0].BoolSet(prgrm, flag)
		strOutput(prgrm, &outputs[1], text)
	}}
}

// BoolToNone binds a func(bool).
func BoolToNone(goFunction func(bool)) Binding {
	return Binding{"bool", "", func(prgrm *ast.CXProgram, inputs []ast.CXValue, _ []ast.CXValue) {
		goFunction(inputs[0].BoolGet(prgrm))
	}}
}

// I32ToNone binds a func(int32).
func I32ToNone(goFunction func(int32)) Binding {
	return Binding{"i32", "", func(prgrm *ast.CXProgram, inputs []ast.CXValue, _ []ast.CXValue) {
		goFunction(inputs[0].I32Get(prgrm))
	}}
}

// I32ToI32 binds a func(int32) int32.
func I32ToI32(goFunction func(int32) int32) Binding {
	return Binding{"i32", "i32", func(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
		outputs[0].I32Set(prgrm, goFunction(inputs[0].I32Get(prgrm)))
	}}
}

// I32ToBool binds a func(int32) bool.
func I32ToBool(goFunction func(int32) bool) Binding {
	return Binding{"i32", "bool", func(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
		outputs[0].BoolSet(prgrm, goFunction(inputs[0].I32Get(prgrm)))
	}}
}

// I32ToStr binds a func(int32) string.
func I32ToStr(goFunction func(int32) string) Binding {
	return Binding{"i32", "str", func(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
		strOutput(prgrm, &outputs[0], goFunction(inputs[0].I32Get(prgrm)))
	}}
}

// I32I32ToNone binds a func(int32, int32).
func I32I32ToNone(goFunction func(int32, int32)) Binding {
	return Binding{"i32 i32", "", func(prgrm *ast.CXProgram, inputs []ast.CXValue, _ []ast.CXValue) {
		goFunction(inputs[0].I32Get(prgrm), inputs[1].I32Get(prgrm))
	}}
}

// I32I32ToI32 binds a func(int32, int32) int32.
func I32I32ToI32(goFunction func(int32, int32) int32) Binding {
	return Binding{"i32 i32", "i32", func(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
		outputs[0].I32Set(prgrm, goFunction(inputs[0].I32Get(prgrm), inputs[1].I32Get(prgrm)))
	}}
}

// I32I32ToBoolStr binds a func(int32, int32) (bool, string).
func I32I32ToBoolStr(goFunction func(int32, int32) (bool, string)) Binding {
	return Binding{"i32 i32", "bool str", func(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
		flag, text := goFunction(inputs[0].I32Get(prgrm), inputs[1].I32Get(prgrm))
		outputs[0].BoolSet(prgrm, flag)
		strOutput(prgrm, &outputs[1], text)
	}}
}

// I32I32I32ToNone binds a func(int32, int32, int32).
func I32I32I32ToNone(goFunction func(int32, int32, int32)) Binding {
	return Binding{"i32 i32 i32", "", func(prgrm *ast.CXProgram, inputs []ast.CXValue, _ []ast.CXValue) {
		goFunction(inputs[0].I32Get(prgrm), inputs[1].I32Get(prgrm), inputs[2].I32Get(prgrm))
	}}
}

// I64ToI64 binds a func(int64) int64.
func I64ToI64(goFunction func(int64) int64) Binding {
	return Binding{"i64", "i64", func(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
		outputs[0].I64Set(prgrm, goFunction(inputs[0].I64Get(prgrm)))
	}}
}

// I64I64ToI64 binds a func(int64, int64) int64.
func I64I64ToI64(goFunction func(int64, int64) int64) Binding {
	return Binding{"i64 i64", "i64", func(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
		outputs[0].I64Set(prgrm, goFunction(inputs[0].I64Get(prgrm), inputs[1].I64Get(prgrm)))
	}}
}

// F64ToF64 binds a func(float64) float64, such as math.Sqrt.
func F64ToF64(goFunction func(float64) float64) Binding {
	return Binding{"f64", "f64", func(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
		outputs[0].F64Set(prgrm, goFunction(inputs[0].F64Get(prgrm)))
	}}
}

// F64F64ToF64 binds a func(float64, float64) float64, such as math.Hypot.
func F64F64ToF64(goFunction func(float64, float64) float64) Binding {
	return Binding{"f64 f64", "f64", func(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
		outputs[0].F64Set(prgrm, goFunction(inputs[0].F64Get(prgrm), inputs[1].F64Get(prgrm)))
	}}
}

// StrToNone binds a func(string).
func StrToNone(goFunction func(string)) Binding {
	return Binding{"str", "", func(prgrm *ast.CXProgram, inputs []ast.CXValue, _ []ast.CXValue) {
		goFunction(strInput(prgrm, &inputs[0]))
	}}
}

// StrToErr binds a func(string) error, such as os.Chdir.
func StrToErr(goFunction func(string) error) Binding {
	return Binding{"str", "str", func(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
		errorOutput(prgrm, &outputs[0], goFunction(strInput(prgrm, &inputs[0])))
	}}
}

// StrToBool binds a func(string) bool.
func StrToBool(goFunction func(string) bool) Binding {
	return Binding{"str", "bool", func(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
		outputs[0].BoolSet(prgrm, goFunction(strInput(prgrm, &inputs[0])))
	}}
}

// StrToI32 binds a func(string) int32.
func StrToI32(goFunction func(string) int32) Binding {
	return Binding{"str", "i32", func(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
		outputs[0].I32Set(prgrm, goFunction(strInput(prgrm, &inputs[0])))
	}}
}

// StrToStr binds a func(string) string, such as strings.ToUpper.
func StrToStr(goFunction func(string) string) Binding {
	return Binding{"str", "str", func(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
		strOutput(prgrm, &outputs[0], goFunction(strInput(prgrm, &inputs[0])))
	}}
}

// StrToStrErr binds a func(string) (string, error), such as os.Readlink.
func StrToStrErr(goFunction func(string) (string, error)) Binding {
	return Binding{"str", "str str", func(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
		text, err := goFunction(strInput(prgrm, &inputs[0]))
		strOutput(prgrm, &outputs[0], text)
		errorOutput(prgrm, &outputs[1], err)
	}}
}

// StrToI64Err binds a func(string) (int64, error).
func StrToI64Err(goFunction func(string) (int64, error)) Binding {
	return Binding{"str", "i64 str", func(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
		integer, err := goFunction(strInput(prgrm, &inputs[0]))
		outputs[0].I64Set(prgrm, integer)
		errorOutput(prgrm, &outputs[1], err)
	}}
}

// StrStrToStr binds a func(string, string) string.
func StrStrToStr(goFunction func(string, string) string) Binding {
	return Binding{"str str", "str", func(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
		strOutput(prgrm, &outputs[0], goFunction(strInput(prgrm, &inputs[0]), strInput(prgrm, &inputs[1])))
	}}
}

// StrStrToBool binds a func(string, string) bool, such as strings.Contains.
func StrStrToBool(goFunction func(string, string) bool) Binding {
	return Binding{"str str", "bool", func(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
		outputs[0].BoolSet(prgrm, goFunction(strInput(prgrm, &inputs[0]), strInput(prgrm, &inputs[1])))
	}}
}

// StrStrToErr binds a func(string, string) error, such as os.Rename.
func StrStrToErr(goFunction func(string, string) error) Binding {
	return Binding{"str str", "str", func(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
		errorOutput(prgrm, &outputs[0], goFunction(strInput(prgrm, &inputs[0]), strInput(prgrm, &inputs[1])))
	}}
}

// StrToBytesErr binds a func(string) ([]byte, error), such as os.ReadFile.
func StrToBytesErr(goFunction func(string) ([]byte, error)) Binding {
	return Binding{"str", "[]ui8 str", func(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
		content, err := goFunction(strInput(prgrm, &inputs[0]))
		bytesOutput(prgrm, &outputs[0], content)
		errorOutput(prgrm, &outputs[1], err)
	}}
}

// BytesToStr binds a func([]byte) string, such as hex.EncodeToString.
func BytesToStr(goFunction func([]byte) string) Binding {
	return Binding{"[]ui8", "str", func(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
		strOutput(prgrm, &outputs[0], goFunction(bytesInput(prgrm, &inputs[0])))
	}}
}

// BytesToBytes binds a func([]byte) []byte.
func BytesToBytes(goFunction func([]byte) []byte) Binding {
	return Binding{"[]ui8", "[]ui8", func(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
		bytesOutput(prgrm, &outputs[0], goFunction(bytesInput(prgrm, &inputs[0])))
	}}
}

// BytesToBytesErr binds a func([]byte) ([]byte, error).
func BytesToBytesErr(goFunction func([]byte) ([]byte, error)) Binding {
	return Binding{"[]ui8", "[]ui8 str", func(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
		content, err := goFunction(bytesInput(prgrm, &inputs[0]))
		bytesOutput(prgrm, &outputs[0], content)
		errorOutput(prgrm, &outputs[1], err)
	}}
}

// StrBytesToErr binds a func(string, []byte) error.
func StrBytesToErr(goFunction func(string, []byte) error) Binding {
	return Binding{"str []ui8", "str", func(prgrm *ast.CXProgram, inputs []ast.CXValue, outputs []ast.CXValue) {
		errorOutput(prgrm, &outputs[0], goFunction(strInput(prgrm, &inputs[0]), bytesInput(prgrm, &inputs[1])))
	}}
}
