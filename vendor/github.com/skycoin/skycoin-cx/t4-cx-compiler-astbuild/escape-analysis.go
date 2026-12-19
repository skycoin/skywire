package astbuild

import (
	"slices"

	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
	"github.com/skycoin/skycoin-cx/t1-cx-core-opcodetable"
	stringpool "github.com/skycoin/skycoin-cx/t2-cx-core-stringpool"
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
)

// escapeAnalyze returns the names of the locals and inputs whose address
// escapes, and where each input may keep the address it holds.
func escapeAnalyze(prgrm *ast.CXProgram, params []escapeParam, results []*ast.CXArgument, exprs []ast.CXExpression) (map[stringpool.StringGid]bool, []ast.CXFunctionEscape) {
	state := &escapeState{
		escapeStateProgram:  prgrm,
		escapeStateLocals:   map[stringpool.StringGid][]int{},
		escapeStateStructs:  map[stringpool.StringGid]*ast.CXStruct{},
		escapeStateResults:  map[stringpool.StringGid]bool{},
		escapeStatePoints:   map[escapeKey]map[escapeKey]bool{},
		escapeStateDeclared: map[stringpool.StringGid][]int{},
		escapeStateEscaped:  map[escapeKey]bool{},
	}
	for _, param := range params {
		key := escapeKey{escapeKeyName: param.escapeParamName}
		state.escapeStateLocals[param.escapeParamName] = escapeParamSpecifiers(prgrm, param)
		if param.escapeParamArgument != nil {
			state.escapeStateStructs[param.escapeParamName] = param.escapeParamArgument.StructType
		} else {
			state.escapeStateStructs[param.escapeParamName] = param.escapeParamSignature.StructTypeGet(prgrm)
		}
		state.escapePointsAdd(key, map[escapeKey]bool{{escapeKeyName: param.escapeParamName, escapeKeyPointee: true}: true})
	}
	for _, resultArgument := range results {
		resultName := StripNameNumber(prgrm, resultArgument.NameGid)
		state.escapeStateResults[resultName] = true
		state.escapeStateLocals[resultName] = resultArgument.DeclarationSpecifiers
		state.escapeStateStructs[resultName] = resultArgument.StructType
	}
	for i := range exprs {
		op := escapeAtomicOp(prgrm, &exprs[i])
		if op == nil {
			continue
		}
		if operator := prgrm.CxIrState.CxIrStateFunctionGetOrNil(op.Callee); operator != nil {
			state.escapeLoopAdd(i, op, operator)
			continue
		}
		for _, outputIdx := range op.OutputsGet(prgrm) {
			sig := prgrm.CXTypeSignatureFromArrayGet(outputIdx)
			variableName := StripNameNumber(prgrm, sig.NameGid)
			if !state.escapeStateResults[variableName] {
				state.escapeStateLocals[variableName] = escapeSignatureSpecifiers(prgrm, sig)
				state.escapeStateDeclared[variableName] = append(state.escapeStateDeclared[variableName], i)
				state.escapeStateStructs[variableName] = sig.StructTypeGet(prgrm)
			}
		}
	}

	for {
		state.escapeStateChanged = false
		for i := range exprs {
			state.escapeExpression(&exprs[i])
		}
		for resultName := range state.escapeStateResults {
			for held := range state.escapeHeld(escapeKey{escapeKeyName: resultName}) {
				if !held.escapeKeyPointee {
					state.escapeAdd(map[escapeKey]bool{held: true})
				}
			}
		}
		for key := range state.escapeStateEscaped {
			state.escapeAdd(state.escapeClosure(key))
		}
		if !state.escapeStateChanged {
			break
		}
	}

	escaped := map[stringpool.StringGid]bool{}
	for key := range state.escapeStateEscaped {
		if !key.escapeKeyPointee && !state.escapeStateResults[key.escapeKeyName] {
			escaped[key.escapeKeyName] = true
		}
	}
	leaks := make([]ast.CXFunctionEscape, len(params))
	for i, param := range params {
		pointee := escapeKey{escapeKeyName: param.escapeParamName, escapeKeyPointee: true}
		if state.escapeStateEscaped[pointee] {
			leaks[i] = ast.CXFunctionEscapeHeap
			continue
		}
		for _, resultArgument := range results {
			if state.escapeClosure(escapeKey{escapeKeyName: StripNameNumber(prgrm, resultArgument.NameGid)})[pointee] {
				leaks[i] = ast.CXFunctionEscapeResult
			}
		}
	}
	return escaped, leaks
}

// escapeAtomicOp returns the operator of expr, or nil for a line.
func escapeAtomicOp(prgrm *ast.CXProgram, expr *ast.CXExpression) *ast.CXAtomicOperator {
	if expr.Type == ast.CXOperationTypeLine {
		return nil
	}
	op, err := prgrm.CXAtomicOpGet(expr.Index)
	if err != nil {
		return nil
	}
	return op
}

// escapeOpcodeStores reports whether a built-in stores its inputs in the
// heap, as append does.
func escapeOpcodeStores(opcode int) bool {
	switch opcode {
	case opcodetable.OpAppend, opcodetable.OpInsert, opcodetable.OpResize, opcodetable.OpRemove, opcodetable.OpCopy:
		return true
	}
	return false
}

// escapeAccessInside reports whether sig stays inside the storage of the
// local, as x, x.f and x[i] on an array do, and goes through no pointer or slice.
func escapeAccessInside(prgrm *ast.CXProgram, specs []int, strct *ast.CXStruct, sig *ast.CXTypeSignature) bool {
	if sig.Type != ast.TypeCXArgumentDeprecate {
		return !sig.Deref
	}
	arg := prgrm.CXArgGet(ast.CXArgumentIndex(sig.Meta))
	stack, inside := escapeAccessIndexes(specs, arg)
	for _, fieldIdx := range arg.Fields {
		if !inside || strct == nil || len(stack) == 0 || stack[len(stack)-1] != opcodetable.DeclarationStruct {
			return false
		}
		field := prgrm.CXArgFromArrayGet(fieldIdx)
		fieldSig, err := strct.FieldGet(prgrm, field.NameGid)
		if err != nil {
			return false
		}
		stack, inside = escapeAccessIndexes(escapeSignatureSpecifiers(prgrm, fieldSig), field)
		strct = fieldSig.StructTypeGet(prgrm)
	}
	return inside
}

// escapeAccessIndexes returns specs after the indexes of arg, and false when
// arg dereferences or indexes anything but an array.
func escapeAccessIndexes(specs []int, arg *ast.CXArgument) ([]int, bool) {
	indexes := len(arg.Indexes)
	indexing := 0
	for _, spec := range arg.DeclarationSpecifiers {
		switch spec {
		case opcodetable.DeclarationDeref:
			return nil, false
		case opcodetable.DeclarationIndexing:
			indexing++
		}
	}
	indexes = max(indexes, indexing)
	if indexes > len(specs) {
		return nil, false
	}
	for _, spec := range specs[len(specs)-indexes:] {
		if spec != opcodetable.DeclarationArray {
			return nil, false
		}
	}
	return specs[:len(specs)-indexes], true
}

// escapeSignatureSpecifiers returns the declaration specifiers of the
// variable a declaration signature declares.
func escapeSignatureSpecifiers(prgrm *ast.CXProgram, sig *ast.CXTypeSignature) []int {
	array := func(base []int) []int {
		details := prgrm.CXTypeSignatureArrayFromArrayGet(sig.Meta)
		for range details.Lengths {
			base = append(base, opcodetable.DeclarationArray)
		}
		return base
	}
	switch sig.Type {
	case ast.TypeCXArgumentDeprecate:
		return prgrm.CXArgGet(ast.CXArgumentIndex(sig.Meta)).DeclarationSpecifiers
	case ast.TypePointerAtomic:
		return []int{opcodetable.DeclarationBasic, opcodetable.DeclarationPointer}
	case ast.TypeArrayAtomic:
		return array([]int{opcodetable.DeclarationBasic})
	case ast.TypePointerArrayAtomic:
		return append(array([]int{opcodetable.DeclarationBasic}), opcodetable.DeclarationPointer)
	case ast.TypeSliceAtomic:
		return []int{opcodetable.DeclarationBasic, opcodetable.DeclarationSlice}
	case ast.TypePointerSliceAtomic:
		return []int{opcodetable.DeclarationBasic, opcodetable.DeclarationSlice, opcodetable.DeclarationPointer}
	case ast.TypeStruct:
		return []int{opcodetable.DeclarationStruct}
	case ast.TypePointerStruct:
		return []int{opcodetable.DeclarationStruct, opcodetable.DeclarationPointer}
	}
	return []int{opcodetable.DeclarationBasic}
}

// escapeSlotSizeBytes is the frame size of an escaped local, the slot that holds
// the address of its heap object.
const escapeSlotSizeBytes = valuetypes.PointerSizeBytes

// escapeInputPrefix starts the new name of an escaped input. The body then
// declares the old name as a local, a copy of the input, which can escape.
const escapeInputPrefix ast.CXNameText = "*esc_"

// escapePrologue renames each escaped input and returns exprs after the
// declarations that copy them.
func escapePrologue(prgrm *ast.CXProgram, params []escapeParam, escaped map[stringpool.StringGid]bool, exprs []ast.CXExpression) []ast.CXExpression {
	var prologue []ast.CXExpression
	for _, param := range params {
		if !escaped[param.escapeParamName] {
			continue
		}
		hidden := prgrm.CXProgramNameIntern(escapeInputPrefix + prgrm.CXProgramNameText(param.escapeParamName))
		source := param.escapeParamArgument
		if source == nil {
			source = param.escapeParamSignature.CXArgFormatGet(prgrm)
		}
		if param.escapeParamSignature != nil {
			param.escapeParamSignature.NameGid = hidden
		}
		_, line := ast.CXArgumentDebugFileLine(prgrm, source.ArgDetails)
		_, specs := ast.ArgumentMake(prgrm, param.escapeParamName, CurrentFile, line)
		specsIndex, specsDetails := specs.Index, specs.ArgDetails
		*specs = *source
		specs.Index, specs.ArgDetails = specsIndex, specsDetails
		specs.Lengths = slices.Clone(source.Lengths)
		specs.DereferenceOperations = slices.Clone(source.DereferenceOperations)
		specs.DeclarationSpecifiers = slices.Clone(source.DeclarationSpecifiers)
		specs.Offset = 0
		specs.PassBy = opcodetable.PassByValue
		source.NameGid = hidden

		_, declarator := ast.ArgumentMake(prgrm, param.escapeParamName, CurrentFile, line)
		prologue = append(prologue, LocalDeclare(prgrm, declarator, specs, primaryIdentifierExpressions(prgrm, hidden), true)...)
	}
	if prologue == nil {
		return exprs
	}
	return append(prologue, exprs...)
}

// escapeDeclare gives a new escaped local the next frame slot, which holds
// the address of its heap object.
func escapeDeclare(prgrm *ast.CXProgram, symbolTable *SymbolTable, typeSig *ast.CXTypeSignature, sym *ast.CXArgument, offset *valuetypes.Pointer) {
	slot := *offset
	if sym != nil {
		sym.NameGid = typeSig.NameGid
		sym.Offset = slot | opcodetable.EscapeOffsetFlag
	}
	typeSig.Offset = slot | opcodetable.EscapeOffsetFlag
	updateSymbolsTableOffsetAdd(prgrm, typeSig, offset, escapeSlotSizeBytes)
	symbolTable.escapedSlots = append(symbolTable.escapedSlots, escapeSlot{escapeSlotName: typeSig.NameGid, escapeSlotOffset: slot})
}

// escapeFunction analyzes fn before its body compiles. It returns the escaped
// names and the body, after the copies of the escaped inputs.
func escapeFunction(prgrm *ast.CXProgram, fn *ast.CXFunction, inputs, outputs []*ast.CXArgument, exprs []ast.CXExpression) (map[stringpool.StringGid]bool, []ast.CXExpression) {
	var params []escapeParam
	if fnInputs := fn.InputsGet(prgrm); len(fnInputs) != len(inputs) && len(fnInputs) > 0 {
		receiver := prgrm.CXTypeSignatureFromArrayGet(fnInputs[0])
		param := escapeParam{escapeParamName: StripNameNumber(prgrm, receiver.NameGid), escapeParamSignature: receiver}
		if receiver.Type == ast.TypeCXArgumentDeprecate {
			param.escapeParamArgument = prgrm.CXArgGet(ast.CXArgumentIndex(receiver.Meta))
		}
		params = append(params, param)
	}
	for _, input := range inputs {
		params = append(params, escapeParam{escapeParamName: input.NameGid, escapeParamArgument: input})
	}
	escaped, leaks := escapeAnalyze(prgrm, params, outputs, exprs)
	fn.EscapeInputs = leaks
	if len(escaped) == 0 {
		return nil, exprs
	}
	return escaped, escapePrologue(prgrm, params, escaped, exprs)
}

// escapeUnknownSources is the value of memory the analysis does not follow.
func escapeUnknownSources() map[escapeKey]bool {
	return map[escapeKey]bool{escapeKeyUnknown(): true}
}
