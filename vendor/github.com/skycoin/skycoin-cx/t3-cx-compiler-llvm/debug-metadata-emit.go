package llvm

import (
	"fmt"
	"strings"

	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
	"github.com/skycoin/skycoin-cx/t2-cx-runtime-ir"
)

// debugMetadataNodeText is a metadata node of the module, such as
// !DILocation(line: 3, scope: !4).
type debugMetadataNodeText string

// debugMetadataStringText is a name quoted as an LLVM metadata string.
type debugMetadataStringText string

// debugTypeKey is a variable type of the metadata, its type code, the type
// name of a type that is not scalar and its size.
type debugTypeKey struct {
	debugTypeKeyCode      valuetypes.Code
	debugTypeKeyName      ir.ImageNameText
	debugTypeKeySizeBytes uint32
}

// debugMetadata builds the DWARF metadata of a module, decision D8: a
// subprogram per function, a location per source line from ImageLines, and a
// variable per frame variable of ImageLocals kept in an alloca, with its name
// and type. Metadata !0 is the branch weights, so ids start at 1.
type debugMetadata struct {
	debugMeta       []debugMetadataNodeText
	debugFiles      map[uint32]int
	debugLocations  map[[2]uint32]int
	debugTypes      map[debugTypeKey]int
	debugUnit       int
	debugRoutine    int
	debugSubprogram int
	debugCurrent    int
}

func debugMetadataNew() *debugMetadata {
	d := &debugMetadata{debugFiles: map[uint32]int{}, debugLocations: map[[2]uint32]int{}, debugTypes: map[debugTypeKey]int{}}
	d.debugRoutine = d.nodeAdd("!DISubroutineType(types: !{null})")
	return d
}

// nodeAdd appends the metadata node that format and args print and returns
// its node index.
func (d *debugMetadata) nodeAdd(format string, args ...any) int {
	d.debugMeta = append(d.debugMeta, debugMetadataNodeText(fmt.Sprintf(format, args...)))
	return len(d.debugMeta)
}

func (d *debugMetadata) file(image *ir.Image, index uint32) int {
	if fileNodeIndex, found := d.debugFiles[index]; found {
		return fileNodeIndex
	}
	var fileName ir.ImageNameText
	if index < uint32(len(image.ImageFileNames)) {
		fileName = image.ImageFileNames[index]
	}
	fileNodeIndex := d.nodeAdd("!DIFile(filename: %s, directory: \"\")", debugString(fileName))
	d.debugFiles[index] = fileNodeIndex
	if d.debugUnit == 0 {
		d.debugUnit = d.nodeAdd("distinct !DICompileUnit(language: DW_LANG_C, file: !%d, producer: \"cx build\", isOptimized: true, runtimeVersion: 0, emissionKind: FullDebug)", fileNodeIndex)
	}
	return fileNodeIndex
}

// location returns the location of line in the current subprogram.
func (d *debugMetadata) location(line uint32) int {
	key := [2]uint32{uint32(d.debugSubprogram), line}
	if locationNodeIndex, found := d.debugLocations[key]; found {
		return locationNodeIndex
	}
	locationNodeIndex := d.nodeAdd("!DILocation(line: %d, scope: !%d)", line, d.debugSubprogram)
	d.debugLocations[key] = locationNodeIndex
	return locationNodeIndex
}

// typeOf returns the type of a variable, a basic type for a scalar and a
// byte array named by its type name for any other.
func (d *debugMetadata) typeOf(code valuetypes.Code, typeName ir.ImageNameText, sizeBytes uint32) int {
	key := debugTypeKey{debugTypeKeyCode: code, debugTypeKeyName: typeName, debugTypeKeySizeBytes: sizeBytes}
	if typeNodeIndex, found := d.debugTypes[key]; found {
		return typeNodeIndex
	}
	var typeNodeIndex int
	switch {
	case code == valuetypes.BOOL:
		typeNodeIndex = d.nodeAdd("!DIBasicType(name: \"bool\", size: 8, encoding: DW_ATE_boolean)")
	case code == valuetypes.F32 || code == valuetypes.F64:
		typeNodeIndex = d.nodeAdd("!DIBasicType(name: %q, size: %d, encoding: DW_ATE_float)", code.TypeName(), 8*typeSize(code))
	case typeSigned(code):
		typeNodeIndex = d.nodeAdd("!DIBasicType(name: %q, size: %d, encoding: DW_ATE_signed)", code.TypeName(), 8*typeSize(code))
	case typeSize(code) > 0:
		typeNodeIndex = d.nodeAdd("!DIBasicType(name: %q, size: %d, encoding: DW_ATE_unsigned)", code.TypeName(), 8*typeSize(code))
	default:
		element := d.typeOf(valuetypes.UI8, "", 1)
		subrange := d.nodeAdd("!DISubrange(count: %d)", sizeBytes)
		typeNodeIndex = d.nodeAdd("!DICompositeType(tag: DW_TAG_array_type, name: %s, baseType: !%d, size: %d, elements: !{!%d})", debugString(typeName), element, 8*sizeBytes, subrange)
	}
	d.debugTypes[key] = typeNodeIndex
	return typeNodeIndex
}

// debugString quotes text as an LLVM metadata string.
func debugString(text ir.ImageNameText) debugMetadataStringText {
	return debugMetadataStringText(llvmBytes([]byte(text))[1:])
}

// debugFunction starts the subprogram of function funcIndex and returns the
// attachment of its define.
func (e *emitter) debugFunction(funcIndex uint32, fn *ir.Func) llvmAttachmentText {
	d := e.debug
	if d == nil {
		return ""
	}
	file, line := uint32(0), uint32(0)
	if fn.FuncLineCount > 0 {
		first := e.image.ImageLines[fn.FuncLineFirst]
		file, line = first.LineFile, first.LineSourceIndex
	}
	fileNodeIndex := d.file(e.image, file)
	d.debugSubprogram = d.nodeAdd("distinct !DISubprogram(name: %s, scope: !%d, file: !%d, line: %d, type: !%d, scopeLine: %d, spFlags: DISPFlagDefinition | DISPFlagOptimized, unit: !%d)",
		debugString(e.image.ImageFuncNames[funcIndex]), fileNodeIndex, fileNodeIndex, line, d.debugRoutine, line, d.debugUnit)
	d.debugCurrent = d.location(line)
	return llvmAttachmentText(fmt.Sprintf(" !dbg !%d", d.debugSubprogram))
}

// debugPc moves the current location to the line of pc.
func (e *emitter) debugPc(pc uint32) {
	if e.debug == nil {
		return
	}
	if line, found := ir.LineAt(e.image, e.function, pc); found {
		e.debug.debugCurrent = e.debug.location(line.LineSourceIndex)
	}
}

// debugLocals declares the variables of fn kept in allocas.
func (e *emitter) debugLocals(fn *ir.Func) {
	d := e.debug
	if d == nil {
		return
	}
	locals := e.image.ImageLocals[fn.FuncLocalFirst : fn.FuncLocalFirst+fn.FuncLocalCount]
	file := uint32(0)
	if fn.FuncLineCount > 0 {
		file = e.image.ImageLines[fn.FuncLineFirst].LineFile
	}
	for _, local := range locals {
		localName := e.image.ImageLocalNames[local.LocalName]
		i := find(e.frame, local.LocalOffset)
		if localName == "" || i < 0 || e.frame[i].regionShadow {
			continue
		}
		typeNodeIndex := d.typeOf(local.LocalType, e.image.ImageLocalNames[local.LocalTypeName], local.LocalSizeBytes)
		variable := d.nodeAdd("!DILocalVariable(name: %s, scope: !%d, file: !%d, type: !%d)", debugString(localName), d.debugSubprogram, d.file(e.image, file), typeNodeIndex)
		expression := debugMetadataNodeText("!DIExpression()")
		if offset := local.LocalOffset - e.frame[i].regionStart; offset > 0 {
			expression = debugMetadataNodeText(fmt.Sprintf("!DIExpression(DW_OP_plus_uconst, %d)", offset))
		}
		e.declarationAdd("llvm.dbg.declare", "declare void @llvm.dbg.declare(metadata, metadata, metadata)")
		e.line("call void @llvm.dbg.declare(metadata ptr %s, metadata !%d, metadata %s)", e.frame[i].regionName, variable, expression)
	}
}

// debugModule writes the metadata and the module flags.
func (e *emitter) debugModule() {
	d := e.debug
	if d == nil || d.debugUnit == 0 {
		return
	}
	var b strings.Builder
	for i, text := range d.debugMeta {
		fmt.Fprintf(&b, "!%d = %s\n", i+1, text)
	}
	flags := len(d.debugMeta) + 1
	fmt.Fprintf(&b, "!llvm.dbg.cu = !{!%d}\n!llvm.module.flags = !{!%d, !%d}\n", d.debugUnit, flags, flags+1)
	fmt.Fprintf(&b, "!%d = !{i32 7, !\"Dwarf Version\", i32 4}\n!%d = !{i32 2, !\"Debug Info Version\", i32 3}\n", flags, flags+1)
	e.out.WriteString(b.String())
}

// debugEntry starts the subprogram of the entry function main, which calls
// *init and main, so inlined functions keep their debug information.
func (e *emitter) debugEntry() llvmAttachmentText {
	if e.debug == nil {
		return ""
	}
	if e.image.ImageEntryMain == ir.ImageFuncNone {
		e.debug.debugCurrent = 0
		return ""
	}
	return e.debugFunction(e.image.ImageEntryMain, &e.image.ImageFuncs[e.image.ImageEntryMain])
}
