package ast

import (
	"maps"
	"slices"

	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
	"github.com/skycoin/skycoin-cx/t2-cx-core-stringpool"
)

// deserializeReferencesCheck fails decoder when a table of the loaded prgrm
// names an entry that another table does not hold. The compiler never
// writes such a program, and the run looks these names up without a check,
// so only a damaged image or state gets here.
func deserializeReferencesCheck(prgrm *CXProgram, decoder *serializeDecoder) {
	check := serializeReferenceCheck{program: prgrm, decoder: decoder}
	for _, packageNameGid := range slices.Sorted(maps.Keys(prgrm.Packages)) {
		check.stringGid(packageNameGid)
		check.packageIndex(int64(prgrm.Packages[packageNameGid]))
	}
	if prgrm.CurrentPackage != -1 {
		check.packageIndex(int64(prgrm.CurrentPackage))
	}
	for i := range prgrm.CXPackages {
		check.packageCheck(&prgrm.CXPackages[i], i)
	}
	for i := range prgrm.CXStructs {
		check.structCheck(&prgrm.CXStructs[i], i)
	}
	functionMng := &prgrm.CxIrState.CXFunctionMng
	for slot := uint32(0); slot < functionMng.CXFunctionMngNext; slot++ {
		if functionMng.CXFunctionMngLive[slot] {
			check.functionCheck(functionMng.CXFunctionMngSlot(slot), slot)
		}
	}
	for i := range prgrm.CXAtomicOps {
		check.atomicOperatorCheck(&prgrm.CXAtomicOps[i])
	}
	lineMng := &prgrm.CxIrState.CXLineMng
	for slot := uint32(0); slot < lineMng.CXLineMngNext; slot++ {
		if lineMng.CXLineMngLive[slot] {
			check.stringGid(lineMng.CXLineMngSlot(slot).LineSourceTextGid)
		}
	}
	for i := range prgrm.SysInitExpressions {
		check.expressionCheck(&prgrm.SysInitExpressions[i])
	}
	typeSignatureMng := &prgrm.CxIrState.CXTypeSignatureMng
	for slot := uint32(0); slot < typeSignatureMng.CXTypeSignatureMngNext; slot++ {
		if typeSignatureMng.CXTypeSignatureMngLive[slot] {
			check.typeSignatureCheck(typeSignatureMng.CXTypeSignatureMngSlot(slot), slot)
		}
	}
	argumentMng := &prgrm.CxIrState.CXArgumentMng
	for slot := uint32(0); slot < argumentMng.CXArgumentMngNext; slot++ {
		if argumentMng.CXArgumentMngLive[slot] {
			check.argumentCheck(argumentMng.CXArgumentMngSlot(slot), slot)
		}
	}
	arrayMng := &prgrm.CxIrState.CXTypeSignatureArrayMng
	for slot := uint32(0); slot < arrayMng.CXTypeSignatureArrayMngNext; slot++ {
		if arrayMng.CXTypeSignatureArrayMngLive[slot] {
			array := arrayMng.CXTypeSignatureArrayMngSlot(slot)
			check.valueType(valuetypes.Code(array.Meta))
			check.typeSignatureIndexes(array.Indexes)
		}
	}
	structMng := &prgrm.CxIrState.CXTypeSignatureStructMng
	for slot := uint32(0); slot < structMng.CXTypeSignatureStructMngNext; slot++ {
		if structMng.CXTypeSignatureStructMngLive[slot] {
			check.argumentIndexes(structMng.CXTypeSignatureStructMngSlot(slot).Fields)
		}
	}
}

// serializeReferenceCheck holds the program deserializeReferencesCheck
// checks and the decoder it fails, which keeps the first failure only.
type serializeReferenceCheck struct {
	program *CXProgram
	decoder *serializeDecoder
}

func (check *serializeReferenceCheck) fail(subject serializeName, index int64, count int) {
	if check.decoder.serializeDecoderError == nil {
		check.decoder.serializeDecoderFailNamed(serializeFailureReference, subject, index, count)
	}
}

// stringGid fails unless gid is nil or names a string of the pool, which
// deserializeStrings read before the tables that name its strings.
func (check *serializeReferenceCheck) stringGid(gid stringpool.StringGid) {
	pool := &check.program.CxIrState.StringPool
	if gid != stringpool.StringGidNil && !serializeStringGidValid(pool, int64(gid)) {
		if check.decoder.serializeDecoderError == nil {
			check.decoder.serializeDecoderFailWith(serializeFailureStringGid, int64(gid))
		}
	}
}

// stringGidsSorted checks the names of a name map in Gid order, so the
// first failure does not depend on the order of the map.
func stringGidsSorted[NameTarget any](check *serializeReferenceCheck, names map[stringpool.StringGid]NameTarget) {
	for _, nameGid := range slices.Sorted(maps.Keys(names)) {
		check.stringGid(nameGid)
	}
}

// slotIndex fails when the object in slot says it is in another slot. The
// run finds the Gid of an object through the slot it holds.
func (check *serializeReferenceCheck) slotIndex(subject serializeName, slot uint32, index int64) {
	if index != int64(slot) && check.decoder.serializeDecoderError == nil {
		check.decoder.serializeDecoderFailNamed(serializeFailureSlotIndex, subject, slot, index)
	}
}

// valueType fails unless code is one of the value types, which index the
// type tables without a check.
func (check *serializeReferenceCheck) valueType(code valuetypes.Code) {
	if code < 0 || code >= valuetypes.COUNT {
		check.fail(serializeNameReferenceValueType, int64(code), int(valuetypes.COUNT))
	}
}

func (check *serializeReferenceCheck) packageIndex(index int64) {
	if index < 0 || index >= int64(len(check.program.CXPackages)) {
		check.fail(serializeNameReferencePackage, index, len(check.program.CXPackages))
	}
}

func (check *serializeReferenceCheck) structIndex(index int64) {
	if index < 0 || index >= int64(len(check.program.CXStructs)) {
		check.fail(serializeNameReferenceStruct, index, len(check.program.CXStructs))
	}
}

func (check *serializeReferenceCheck) functionGid(gid CXFunctionGid) {
	if !serializeFunctionGidValid(check.program, gid) {
		check.fail(serializeNameReferenceFunction, int64(gid), int(check.program.CxIrState.CXFunctionMng.CXFunctionMngNext))
	}
}

func (check *serializeReferenceCheck) typeSignatureIndex(index CXTypeSignatureIndex) {
	typeSignatureMng := &check.program.CxIrState.CXTypeSignatureMng
	if index < 0 || uint64(index) >= uint64(typeSignatureMng.CXTypeSignatureMngNext) || !typeSignatureMng.CXTypeSignatureMngLive[index] {
		check.fail(serializeNameReferenceTypeSignature, int64(index), int(typeSignatureMng.CXTypeSignatureMngNext))
	}
}

func (check *serializeReferenceCheck) typeSignatureIndexes(indexes []CXTypeSignatureIndex) {
	for _, index := range indexes {
		check.typeSignatureIndex(index)
	}
}

func (check *serializeReferenceCheck) argumentIndex(index CXArgumentIndex) {
	argumentMng := &check.program.CxIrState.CXArgumentMng
	if index < 0 || uint64(index) >= uint64(argumentMng.CXArgumentMngNext) || !argumentMng.CXArgumentMngLive[index] {
		check.fail(serializeNameReferenceArgument, int64(index), int(argumentMng.CXArgumentMngNext))
	}
}

func (check *serializeReferenceCheck) argumentIndexes(indexes []CXArgumentIndex) {
	for _, index := range indexes {
		check.argumentIndex(index)
	}
}

// ownedStructCheck checks the name and the fields of the struct a function,
// an operator or a package owns, such as its inputs or globals.
func (check *serializeReferenceCheck) ownedStructCheck(strct *CXStruct) {
	if strct != nil {
		check.stringGid(strct.NameGid)
		check.typeSignatureIndexes(strct.Fields)
	}
}

func (check *serializeReferenceCheck) packageCheck(pkg *CXPackage, index int) {
	check.slotIndex(serializeNameReferencePackage, uint32(index), int64(pkg.Index))
	check.stringGid(pkg.NameGid)
	stringGidsSorted(check, pkg.Imports)
	stringGidsSorted(check, pkg.Functions)
	stringGidsSorted(check, pkg.Structs)
	for _, index := range pkg.Imports {
		check.packageIndex(int64(index))
	}
	for _, gid := range pkg.Functions {
		check.functionGid(gid)
	}
	for key, gid := range pkg.Methods {
		check.stringGid(key.CXPackageMethodKeyStruct)
		check.stringGid(key.CXPackageMethodKeyMethod)
		check.functionGid(gid)
	}
	for _, index := range pkg.Structs {
		check.structIndex(int64(index))
	}
	if pkg.Globals == nil {
		check.fail(serializeNameReferenceGlobals, int64(pkg.Index), 0)
		return
	}
	check.ownedStructCheck(pkg.Globals)
}

func (check *serializeReferenceCheck) structCheck(strct *CXStruct, index int) {
	check.slotIndex(serializeNameReferenceStruct, uint32(index), int64(strct.Index))
	check.stringGid(strct.NameGid)
	check.packageIndex(int64(strct.Package))
	check.typeSignatureIndexes(strct.Fields)
}

// GCREACH: checks the GC root tables ListOfPointers and ListOfSlots,
// see docs/GarbageCollector.md.
func (check *serializeReferenceCheck) functionCheck(fn *CXFunction, slot uint32) {
	check.slotIndex(serializeNameReferenceFunction, slot, int64(fn.Index))
	check.stringGid(fn.NameGid)
	for _, localNameGid := range fn.LocalVariables {
		check.stringGid(localNameGid)
	}
	check.packageIndex(int64(fn.Package))
	check.ownedStructCheck(fn.Inputs)
	check.ownedStructCheck(fn.Outputs)
	if !fn.BuiltIn() {
		check.parameterPackagesCheck(fn.Inputs)
		check.parameterPackagesCheck(fn.Outputs)
	}
	if fn.ExpressionCount < 0 || fn.ExpressionCount > len(fn.Expressions) {
		check.fail(serializeNameReferenceLineCount, int64(fn.ExpressionCount), len(fn.Expressions))
	}
	for i := range fn.Expressions {
		check.expressionCheck(&fn.Expressions[i])
	}
	for _, argument := range fn.ListOfPointers {
		if argument != nil {
			check.argumentFieldsCheck(argument)
		}
	}
	for i := range fn.ListOfSlots {
		check.valueType(fn.ListOfSlots[i].CXFunctionSlotType)
	}
}

// parameterPackagesCheck checks the package of each parameter of a
// function, which the stack trace of a runtime error looks up.
func (check *serializeReferenceCheck) parameterPackagesCheck(parameters *CXStruct) {
	if parameters == nil {
		return
	}
	typeSignatureMng := &check.program.CxIrState.CXTypeSignatureMng
	for _, index := range parameters.Fields {
		if serializeSlotLive(int(index), typeSignatureMng.CXTypeSignatureMngNext, typeSignatureMng.CXTypeSignatureMngLive) {
			check.packageIndex(int64(typeSignatureMng.CXTypeSignatureMngSlot(uint32(index)).Package))
		}
	}
}

func (check *serializeReferenceCheck) expressionCheck(expression *CXExpression) {
	if expression.Type == CXOperationTypeLine {
		return
	}
	if expression.Index < 0 || expression.Index >= len(check.program.CXAtomicOps) {
		check.fail(serializeNameReferenceAtomicOperator, int64(expression.Index), len(check.program.CXAtomicOps))
	}
}

func (check *serializeReferenceCheck) atomicOperatorCheck(operator *CXAtomicOperator) {
	if operator.Callee != CXFunctionGidNil {
		check.functionGid(operator.Callee)
	}
	check.stringGid(operator.Label)
	check.ownedStructCheck(operator.Inputs)
	check.ownedStructCheck(operator.Outputs)
}

func (check *serializeReferenceCheck) typeSignatureCheck(typeSignature *CXTypeSignature, slot uint32) {
	check.slotIndex(serializeNameReferenceTypeSignature, slot, int64(typeSignature.Index))
	check.stringGid(typeSignature.NameGid)
	switch typeSignature.Type {
	case TypeCXArgumentDeprecate:
		check.argumentIndex(CXArgumentIndex(typeSignature.Meta))
	case TypeArrayAtomic, TypePointerArrayAtomic, TypeSliceAtomic, TypePointerSliceAtomic:
		arrayMng := &check.program.CxIrState.CXTypeSignatureArrayMng
		if !serializeSlotLive(typeSignature.Meta, arrayMng.CXTypeSignatureArrayMngNext, arrayMng.CXTypeSignatureArrayMngLive) {
			check.fail(serializeNameReferenceTypeSignatureArray, int64(typeSignature.Meta), int(arrayMng.CXTypeSignatureArrayMngNext))
		}
	case TypeStruct, TypePointerStruct:
		structMng := &check.program.CxIrState.CXTypeSignatureStructMng
		if !serializeSlotLive(typeSignature.Meta, structMng.CXTypeSignatureStructMngNext, structMng.CXTypeSignatureStructMngLive) {
			check.fail(serializeNameReferenceTypeSignatureStruct, int64(typeSignature.Meta), int(structMng.CXTypeSignatureStructMngNext))
		}
	case TypeAtomic, TypePointerAtomic:
		check.valueType(valuetypes.Code(typeSignature.Meta))
	default:
		check.fail(serializeNameReferenceTypeSignatureKind, int64(typeSignature.Type), int(TypeCXArgumentDeprecate))
	}
}

func (check *serializeReferenceCheck) argumentCheck(argument *CXArgument, slot uint32) {
	check.slotIndex(serializeNameReferenceArgument, slot, int64(argument.Index))
	check.argumentFieldsCheck(argument)
	check.typeSignatureIndexes(argument.Indexes)
	check.argumentIndexes(argument.Fields)
	check.argumentIndexes(argument.Inputs)
	check.argumentIndexes(argument.Outputs)
}

// argumentFieldsCheck checks the name and the value types of argument,
// which the GC roots of a function hold outside the argument manager too.
func (check *serializeReferenceCheck) argumentFieldsCheck(argument *CXArgument) {
	check.stringGid(argument.NameGid)
	check.valueType(argument.Type)
	check.valueType(argument.PointerTargetType)
}

// serializeSlotLive is true when slot is below next and live.
func serializeSlotLive(slot int, next uint32, live []bool) bool {
	return slot >= 0 && uint64(slot) < uint64(next) && live[slot]
}
