package ast

// deserializeReferencesCheck fails decoder when a table of the loaded prgrm
// names an entry that another table does not hold. The compiler never
// writes such a program, and the run looks these names up without a check,
// so only a damaged image or state gets here.
func deserializeReferencesCheck(prgrm *CXProgram, decoder *serializeDecoder) {
	check := serializeReferenceCheck{program: prgrm, decoder: decoder}
	for _, index := range prgrm.Packages {
		check.packageIndex(int64(index))
	}
	if prgrm.CurrentPackage != -1 {
		check.packageIndex(int64(prgrm.CurrentPackage))
	}
	for i := range prgrm.CXPackages {
		check.packageCheck(&prgrm.CXPackages[i])
	}
	for i := range prgrm.CXStructs {
		check.structCheck(&prgrm.CXStructs[i])
	}
	functionMng := &prgrm.CxIrState.CXFunctionMng
	for slot := uint32(0); slot < functionMng.CXFunctionMngNext; slot++ {
		if functionMng.CXFunctionMngLive[slot] {
			check.functionCheck(functionMng.CXFunctionMngSlot(slot))
		}
	}
	for i := range prgrm.CXAtomicOps {
		check.atomicOperatorCheck(&prgrm.CXAtomicOps[i])
	}
	for i := range prgrm.SysInitExpressions {
		check.expressionCheck(&prgrm.SysInitExpressions[i])
	}
	typeSignatureMng := &prgrm.CxIrState.CXTypeSignatureMng
	for slot := uint32(0); slot < typeSignatureMng.CXTypeSignatureMngNext; slot++ {
		if typeSignatureMng.CXTypeSignatureMngLive[slot] {
			check.typeSignatureCheck(typeSignatureMng.CXTypeSignatureMngSlot(slot))
		}
	}
	argumentMng := &prgrm.CxIrState.CXArgumentMng
	for slot := uint32(0); slot < argumentMng.CXArgumentMngNext; slot++ {
		if argumentMng.CXArgumentMngLive[slot] {
			check.argumentCheck(argumentMng.CXArgumentMngSlot(slot))
		}
	}
	arrayMng := &prgrm.CxIrState.CXTypeSignature_ArrayMng
	for slot := uint32(0); slot < arrayMng.CXTypeSignature_ArrayMngNext; slot++ {
		if arrayMng.CXTypeSignature_ArrayMngLive[slot] {
			check.typeSignatureIndexes(arrayMng.CXTypeSignature_ArrayMngSlot(slot).Indexes)
		}
	}
	structMng := &prgrm.CxIrState.CXTypeSignature_StructMng
	for slot := uint32(0); slot < structMng.CXTypeSignature_StructMngNext; slot++ {
		if structMng.CXTypeSignature_StructMngLive[slot] {
			check.argumentIndexes(structMng.CXTypeSignature_StructMngSlot(slot).Fields)
		}
	}
}

// serializeReferenceCheck holds the program deserializeReferencesCheck
// checks and the decoder it fails, which keeps the first failure only.
type serializeReferenceCheck struct {
	program *CXProgram
	decoder *serializeDecoder
}

func (check *serializeReferenceCheck) fail(name serializeName, index int64, count int) {
	if check.decoder.serializeDecoderError == nil {
		check.decoder.serializeDecoderFailNamed(serializeFailureReference, name, index, count)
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

// ownedStructCheck checks the fields of the struct a function, an operator
// or a package owns, such as its inputs or globals.
func (check *serializeReferenceCheck) ownedStructCheck(strct *CXStruct) {
	if strct != nil {
		check.typeSignatureIndexes(strct.Fields)
	}
}

func (check *serializeReferenceCheck) packageCheck(pkg *CXPackage) {
	for _, index := range pkg.Imports {
		check.packageIndex(int64(index))
	}
	for _, gid := range pkg.Functions {
		check.functionGid(gid)
	}
	for _, gid := range pkg.Methods {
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

func (check *serializeReferenceCheck) structCheck(strct *CXStruct) {
	check.packageIndex(int64(strct.Package))
	check.typeSignatureIndexes(strct.Fields)
}

func (check *serializeReferenceCheck) functionCheck(fn *CXFunction) {
	check.packageIndex(int64(fn.Package))
	check.ownedStructCheck(fn.Inputs)
	check.ownedStructCheck(fn.Outputs)
	if fn.ExpressionCount < 0 || fn.ExpressionCount > len(fn.Expressions) {
		check.fail(serializeNameReferenceLineCount, int64(fn.ExpressionCount), len(fn.Expressions))
	}
	for i := range fn.Expressions {
		check.expressionCheck(&fn.Expressions[i])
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
	check.ownedStructCheck(operator.Inputs)
	check.ownedStructCheck(operator.Outputs)
}

func (check *serializeReferenceCheck) typeSignatureCheck(typeSignature *CXTypeSignature) {
	switch typeSignature.Type {
	case TypeCXArgumentDeprecate:
		check.argumentIndex(CXArgumentIndex(typeSignature.Meta))
	case TypeArrayAtomic, TypePointerArrayAtomic, TypeSliceAtomic, TypePointerSliceAtomic:
		arrayMng := &check.program.CxIrState.CXTypeSignature_ArrayMng
		if !serializeSlotLive(typeSignature.Meta, arrayMng.CXTypeSignature_ArrayMngNext, arrayMng.CXTypeSignature_ArrayMngLive) {
			check.fail(serializeNameReferenceTypeSignatureArray, int64(typeSignature.Meta), int(arrayMng.CXTypeSignature_ArrayMngNext))
		}
	case TypeStruct, TypePointerStruct:
		structMng := &check.program.CxIrState.CXTypeSignature_StructMng
		if !serializeSlotLive(typeSignature.Meta, structMng.CXTypeSignature_StructMngNext, structMng.CXTypeSignature_StructMngLive) {
			check.fail(serializeNameReferenceTypeSignatureStruct, int64(typeSignature.Meta), int(structMng.CXTypeSignature_StructMngNext))
		}
	case TypeAtomic, TypePointerAtomic:
	default:
		check.fail(serializeNameReferenceTypeSignatureKind, int64(typeSignature.Type), int(TypeCXArgumentDeprecate))
	}
}

func (check *serializeReferenceCheck) argumentCheck(argument *CXArgument) {
	check.typeSignatureIndexes(argument.Indexes)
	check.argumentIndexes(argument.Fields)
	check.argumentIndexes(argument.Inputs)
	check.argumentIndexes(argument.Outputs)
}

// serializeSlotLive is true when slot is below next and live.
func serializeSlotLive(slot int, next uint32, live []bool) bool {
	return slot >= 0 && uint64(slot) < uint64(next) && live[slot]
}
