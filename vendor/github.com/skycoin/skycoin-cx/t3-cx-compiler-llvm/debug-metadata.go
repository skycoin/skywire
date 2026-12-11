package llvm

import (
	"fmt"

	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
	"github.com/skycoin/skycoin-cx/t2-cx-runtime-ir"
)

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
