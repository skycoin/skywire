// Package llvm turns an ir.Image into textual LLVM IR, the LLVM target of
// cx build, decisions D8, D9 and D10. It is pure Go and links no LLVM.
//
// A scalar opcode becomes its template from the generated opcode table, or a
// call of its runtime function when it has none. Prints, test and stops call
// the runtime too. A frame variable whose address is never taken becomes an
// alloca that LLVM keeps in registers, with its extent from ImageLocals. A
// variable whose address is taken stays in a shadow stack inside cx_mem at
// its vm offset, so every pointer keeps its vm value. An indexed array whose
// address stays in its function is an alloca too, and a global whose address
// is never taken is its own LLVM global, see address-region-analyze.go. A load of a literal of
// ImageReadOnly becomes a constant. Stack, index, address and divide checks
// stop the run with the exit code and message of the vm. A recursive function
// compiles like C, with no depth or stack check: the stack limit of the host
// stops a runaway. Options.StackGuard adds the native stack pointer check of
// decision D143 (requirement 14).
package llvm

import (
	_ "embed"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
	"github.com/skycoin/skycoin-cx/t2-cx-runtime-ir"
)

// RuntimeC is the C runtime every emitted module links with. A native build
// compiles it with the module.
//
//go:embed runtime.c.txt
var RuntimeC []byte

// RuntimeFileName is the name the runtime source is written under.
const RuntimeFileName = "cx_runtime.c"

const pointerSizeBytes = uint32(valuetypes.PointerSizeBytes)

// llvmOperand is typ followed by operandValue.
func llvmOperand(typ llvmTypeText, operandValue llvmValueText) llvmOperandText {
	return llvmOperandText(string(typ) + " " + string(operandValue))
}

// llvmListJoin joins the parameters, arguments or types of a list with
// commas.
func llvmListJoin[Text llvmOperandText | llvmTypeText](list []Text) string {
	parts := make([]string, len(list))
	for i, part := range list {
		parts[i] = string(part)
	}
	return strings.Join(parts, ", ")
}

// Emit returns the LLVM IR module of image, or an error for an instruction
// the target does not compile. Every function of image that has code is
// compiled, and main runs *init and then main as the vm does.
func Emit(image *ir.Image, options Options) ([]byte, Stats, error) {
	e := &emitter{
		image:        image,
		options:      options,
		declarations: map[SymbolName]llvmDeclarationText{},
		strs:         map[llvmStringConstantText]llvmValueText{},
		dataEnd:      ir.ImageDataEnd(image),
		stats:        Stats{StatsInline: map[ir.Opcode]int{}, StatsFallback: map[ir.Opcode]int{}},
	}
	e.readOnlyMark()
	if options.Debug {
		e.debug = debugMetadataNew()
	}
	e.layouts = make([]funcLayout, len(image.ImageFuncs))
	for funcIndex := range image.ImageFuncs {
		fn := &image.ImageFuncs[funcIndex]
		if len(fn.FuncCode) == 0 {
			continue
		}
		if err := e.analyze(fn); err != nil {
			return nil, e.stats, fmt.Errorf("%s: %w", image.ImageFuncNames[funcIndex], err)
		}
		e.layouts[funcIndex] = funcLayout{funcLayoutFrame: e.frame, funcLayoutScratch: e.scratch}
	}
	e.globalsPartition()
	for funcIndex := range image.ImageFuncs {
		if len(image.ImageFuncs[funcIndex].FuncCode) > 0 {
			e.addressAnalyze(&image.ImageFuncs[funcIndex], &e.layouts[funcIndex])
		}
	}
	for funcIndex := range image.ImageFuncs {
		if len(image.ImageFuncs[funcIndex].FuncCode) > 0 {
			e.regionsName(&image.ImageFuncs[funcIndex], &e.layouts[funcIndex])
		}
	}
	e.framePointerPlan()
	for funcIndex := range image.ImageFuncs {
		fn := &image.ImageFuncs[funcIndex]
		if len(fn.FuncCode) == 0 {
			continue
		}
		if err := e.emitFunction(uint32(funcIndex), fn); err != nil {
			return nil, e.stats, fmt.Errorf("%s: %w", image.ImageFuncNames[funcIndex], err)
		}
	}
	if options.RefusalLine != "" {
		e.str(llvmStringConstantText(options.RefusalLine))
	}
	e.header()
	e.out.Write(e.body.Bytes())
	e.entry()
	symbols := make([]SymbolName, 0, len(e.declarations))
	for symbol := range e.declarations {
		symbols = append(symbols, symbol)
	}
	slices.Sort(symbols)
	for _, symbol := range symbols {
		e.out.WriteString(string(e.declarations[symbol]) + "\n")
	}
	e.out.WriteString("\n!0 = !{!\"branch_weights\", i32 1, i32 1048576}\n")
	e.debugModule()
	return e.out.Bytes(), e.stats, nil
}

func llvmBytes(raw []byte) llvmValueText {
	var b strings.Builder
	b.WriteString("c\"")
	for _, c := range raw {
		if c >= 0x20 && c < 0x7f && c != '"' && c != '\\' {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "\\%02X", c)
		}
	}
	b.WriteString("\"")
	return llvmValueText(b.String())
}

// valueType is the LLVM type that carries a slot of sizeBytes bytes.
func valueType(sizeBytes uint32) llvmTypeText {
	switch sizeBytes {
	case 1, 2, 4, 8, 16:
		return llvmTypeText("i" + strconv.Itoa(int(sizeBytes*8)))
	}
	return llvmTypeText(fmt.Sprintf("[%d x i8]", sizeBytes))
}

func zeroValue(sizeBytes uint32) llvmValueText {
	switch sizeBytes {
	case 1, 2, 4, 8, 16:
		return "0"
	}
	return "zeroinitializer"
}

// typeLlvm is the LLVM type of a scalar type code, i8 for a bool.
func typeLlvm(code valuetypes.Code) llvmTypeText {
	switch code {
	case valuetypes.F32:
		return "float"
	case valuetypes.F64:
		return "double"
	}
	return valueType(typeSize(code))
}

func typeSize(code valuetypes.Code) uint32 {
	switch code {
	case valuetypes.BOOL, valuetypes.I8, valuetypes.UI8:
		return 1
	case valuetypes.I16, valuetypes.UI16:
		return 2
	case valuetypes.I32, valuetypes.UI32, valuetypes.F32:
		return 4
	case valuetypes.I64, valuetypes.UI64, valuetypes.F64:
		return 8
	}
	return 0
}

func typeSigned(code valuetypes.Code) bool {
	return code == valuetypes.I8 || code == valuetypes.I16 || code == valuetypes.I32 || code == valuetypes.I64
}

func typeFloat(code valuetypes.Code) bool { return code == valuetypes.F32 || code == valuetypes.F64 }

// accesses lists the operands of in with their sizes.
func accesses(in *ir.Instr) []access {
	n, m := in.InstrN, in.InstrM
	switch in.InstrOpcode {
	case ir.OpcodeJumpIf:
		return []access{{0, 1, false}}
	case ir.OpcodeZero:
		return []access{{0, n, false}}
	case ir.OpcodeMove:
		return []access{{0, n, false}, {2, n, false}}
	case ir.OpcodeCallArg:
		return []access{{0, n, false}}
	case ir.OpcodeCallResult:
		return []access{{2, n, false}}
	case ir.OpcodeTestEqual:
		return []access{{0, n, false}, {1, m, false}, {2, pointerSizeBytes, false}}
	case ir.OpcodeAddressIndexStatic:
		return []access{{0, 0, true}, {1, 4, false}, {2, 4, false}}
	case ir.OpcodeAddressIndex:
		return []access{{0, 4, false}, {1, 4, false}, {2, 4, false}}
	case ir.OpcodeAddressDerefStatic:
		return []access{{0, pointerSizeBytes, false}, {2, 4, false}}
	case ir.OpcodeAddressDeref:
		return []access{{0, 4, false}, {2, 4, false}}
	case ir.OpcodeAddressLoad:
		return []access{{0, 4, false}, {2, n, false}}
	case ir.OpcodeAddressStore:
		return []access{{0, n, false}, {2, 4, false}}
	case ir.OpcodeAddressOf:
		return []access{{0, 0, true}, {2, pointerSizeBytes, false}}
	case ir.OpcodeAddressPointer:
		return []access{{0, 4, false}, {2, pointerSizeBytes, false}}
	case ir.OpcodePrintValue:
		return []access{{0, typeSize(valuetypes.Code(m)), false}}
	case ir.OpcodePrintStr:
		return []access{{0, pointerSizeBytes, false}}
	case ir.OpcodeI32Constant:
		return []access{{2, 4, false}}
	}
	fact := &opcodeFacts[in.InstrOpcode]
	if fact.OpcodeFactName == "" {
		return nil
	}
	list := []access{{0, typeSize(fact.OpcodeFactType), false}}
	if fact.OpcodeFactInputs == 2 {
		list = append(list, access{1, typeSize(fact.OpcodeFactType), false})
	}
	if fact.OpcodeFactResult != valuetypes.UNDEFINED {
		list = append(list, access{2, typeSize(fact.OpcodeFactResult), false})
	}
	return list
}

func operand(in *ir.Instr, which int) (uint32, bool) {
	switch which {
	case 0:
		return in.InstrA, in.InstrMode&ir.InstrModeFrameA != 0
	case 1:
		return in.InstrB, in.InstrMode&ir.InstrModeFrameB != 0
	case 2:
		return in.InstrC, in.InstrMode&ir.InstrModeFrameC != 0
	}
	return in.InstrD, in.InstrMode&ir.InstrModeFrameD != 0
}

// partition merges overlapping byte ranges into regions.
func partition(list []region) []region {
	sort.Slice(list, func(i, j int) bool { return list[i].regionStart < list[j].regionStart })
	var out []region
	for _, r := range list {
		if r.regionEnd <= r.regionStart {
			continue
		}
		if n := len(out); n > 0 && r.regionStart < out[n-1].regionEnd {
			out[n-1].regionEnd = max(out[n-1].regionEnd, r.regionEnd)
			continue
		}
		out = append(out, region{regionStart: r.regionStart, regionEnd: r.regionEnd})
	}
	return out
}

func find(regions []region, offset uint32) int {
	i := sort.Search(len(regions), func(i int) bool { return regions[i].regionEnd > offset })
	if i < len(regions) && regions[i].regionStart <= offset {
		return i
	}
	return -1
}

// fallbackStops reports whether the runtime function of an opcode can stop
// the run, an integer division or modulo. It takes the stop text last.
func fallbackStops(fact *OpcodeFact) bool {
	return !typeFloat(fact.OpcodeFactType) && (fact.OpcodeFactOperation == "div" || fact.OpcodeFactOperation == "mod")
}

// FallbackName is the runtime function a scalar opcode calls when it has
// no template, cx_rt_ and its language name with _ for the dot.
func FallbackName(op ir.Opcode) SymbolName {
	return SymbolName("cx_rt_" + strings.ReplaceAll(string(opcodeFacts[op].OpcodeFactName), ".", "_"))
}

// OpcodeName names an image opcode, by its language name for a scalar
// opcode.
func OpcodeName(op ir.Opcode) OpcodeDescriptionText {
	if op < ir.OpcodeCount && opcodeFacts[op].OpcodeFactName != "" {
		return OpcodeDescriptionText(opcodeFacts[op].OpcodeFactName)
	}
	return OpcodeDescriptionText("opcode " + strconv.Itoa(int(op)))
}

// extension is the attribute that widens a value of code passed to or
// returned from C, as the C calling conventions of the targets want a
// small integer widened by the caller.
func extension(code valuetypes.Code) llvmTypeText {
	switch code {
	case valuetypes.I8, valuetypes.I16:
		return " signext"
	case valuetypes.BOOL, valuetypes.UI8, valuetypes.UI16:
		return " zeroext"
	}
	return ""
}

// llvmIntrinsics are the intrinsics a template may call, each declared for
// the operand type when a template uses it.
var llvmIntrinsics = []SymbolName{"llvm.abs", "llvm.smax", "llvm.smin", "llvm.umax", "llvm.umin", "llvm.fabs"}
