package astbuild

import (
	"github.com/skycoin/skycoin-cx/t1-cx-core-opcodetable"
	stringpool "github.com/skycoin/skycoin-cx/t2-cx-core-stringpool"
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
)

// escapeState is the analysis of one function.
type escapeState struct {
	escapeStateProgram *ast.CXProgram
	// escapeStateLocals are the declaration specifiers of each local and
	// input, inner type first.
	escapeStateLocals map[stringpool.StringGid][]int
	// escapeStateStructs is the struct type of each local of one.
	escapeStateStructs map[stringpool.StringGid]*ast.CXStruct
	escapeStateResults map[stringpool.StringGid]bool
	// escapeStatePoints holds, for each local, the locations whose address
	// it may hold.
	escapeStatePoints map[escapeKey]map[escapeKey]bool
	// escapeStateDeclared holds the expressions that declare each local, and
	// escapeStateLoops the first and last expression of each loop.
	escapeStateDeclared map[stringpool.StringGid][]int
	escapeStateLoops    [][2]int
	escapeStateEscaped  map[escapeKey]bool
	escapeStateChanged  bool
}

// escapeExpression follows the addresses one expression moves.
func (state *escapeState) escapeExpression(expr *ast.CXExpression) {
	prgrm := state.escapeStateProgram
	op := escapeAtomicOp(prgrm, expr)
	if op == nil {
		return
	}
	operator := prgrm.CxIrState.CxIrStateFunctionGetOrNil(op.Callee)
	inputs := op.InputsGet(prgrm)
	outputs := op.OutputsGet(prgrm)
	switch {
	case operator == nil:
	case expr.TypeMethodCall() && len(inputs) > 0:
		state.escapeMethodCall(inputs, outputs)
		state.escapeStoreUnknown(outputs)
	case !operator.BuiltIn():
		for i, inputIdx := range inputs {
			state.escapeCallArgument(operator, i, state.escapeSources(inputIdx), outputs)
		}
		state.escapeStoreUnknown(outputs)
	case operator.Opcode == opcodetable.OpIdentity:
		if len(inputs) == 1 && len(outputs) == 1 {
			state.escapeStore(outputs[0], state.escapeSources(inputs[0]))
		}
	case escapeOpcodeStores(operator.Opcode):
		for _, inputIdx := range inputs {
			state.escapeAdd(state.escapeSources(inputIdx))
		}
		state.escapeStoreUnknown(outputs)
	default:
		state.escapeStoreUnknown(outputs)
	}
}

// escapeMethodCall follows the receiver and arguments of a method call. A
// value receiver of a method on a pointer gives its address.
func (state *escapeState) escapeMethodCall(inputs, outputs []ast.CXTypeSignatureIndex) {
	prgrm := state.escapeStateProgram
	method := state.escapeMethod(inputs[0])
	receiver := state.escapeSources(inputs[0])
	if method == nil {
		state.escapeAdd(receiver)
		state.escapeAdd(state.escapeAddressSources(inputs[0]))
	} else {
		methodInputs := method.InputsGet(prgrm)
		if len(methodInputs) > 0 && typeSignaturePointer(prgrm, prgrm.CXTypeSignatureFromArrayGet(methodInputs[0])) {
			for key := range state.escapeAddressSources(inputs[0]) {
				receiver[key] = true
			}
		}
		state.escapeCallArgument(method, 0, receiver, outputs)
	}
	for i, inputIdx := range inputs[1:] {
		if method == nil {
			state.escapeAdd(state.escapeSources(inputIdx))
			continue
		}
		state.escapeCallArgument(method, i+1, state.escapeSources(inputIdx), outputs)
	}
}

// escapeMethod returns the method a receiver argument names, or nil when the
// receiver is not a local struct this analysis can type.
func (state *escapeState) escapeMethod(receiverIdx ast.CXTypeSignatureIndex) *ast.CXFunction {
	prgrm := state.escapeStateProgram
	sig := prgrm.CXTypeSignatureFromArrayGet(receiverIdx)
	if sig.Type != ast.TypeCXArgumentDeprecate {
		return nil
	}
	receiver := prgrm.CXArgGet(ast.CXArgumentIndex(sig.Meta))
	if len(receiver.Fields) != 1 {
		return nil
	}
	strct := state.escapeStateStructs[StripNameNumber(prgrm, receiver.NameGid)]
	if strct == nil {
		return nil
	}
	pkg, err := prgrm.PackageFromArrayGet(strct.Package)
	if err != nil {
		return nil
	}
	fnIdx, err := pkg.MethodGet(prgrm, strct.NameGid, prgrm.CXArgFromArrayGet(receiver.Fields[0]).NameGid)
	if err != nil {
		return nil
	}
	return prgrm.CxIrState.CXFunctionMng.CXFunctionGet(fnIdx)
}

// escapeCallArgument handles sources passed as input i of fn. Only a function
// compiled already can say that it does not keep them.
func (state *escapeState) escapeCallArgument(fn *ast.CXFunction, i int, sources map[escapeKey]bool, outputs []ast.CXTypeSignatureIndex) {
	if len(sources) == 0 {
		return
	}
	if fn.EscapeInputs == nil || i >= len(fn.EscapeInputs) {
		state.escapeAdd(sources)
		return
	}
	switch fn.EscapeInputs[i] {
	case ast.CXFunctionEscapeHeap:
		state.escapeAdd(sources)
	case ast.CXFunctionEscapeResult:
		for _, outputIdx := range outputs {
			state.escapeStore(outputIdx, sources)
		}
	}
}

// escapeSources returns the locations whose address the value of an input
// may be.
func (state *escapeState) escapeSources(sigIdx ast.CXTypeSignatureIndex) map[escapeKey]bool {
	prgrm := state.escapeStateProgram
	sig := prgrm.CXTypeSignatureFromArrayGet(sigIdx)
	if ast.CXTypeSignaturePassBy(prgrm, sig) == opcodetable.PassByReference {
		return state.escapeAddressSources(sigIdx)
	}
	variableName := StripNameNumber(prgrm, sig.NameGid)
	if _, found := state.escapeStateLocals[variableName]; !found {
		return escapeUnknownSources()
	}
	key := escapeKey{escapeKeyName: variableName}
	if escapeAccessInside(prgrm, state.escapeStateLocals[variableName], state.escapeStateStructs[variableName], sig) {
		if state.escapeStructLiteralTemporary(variableName, sig) {
			return map[escapeKey]bool{key: true}
		}
		return state.escapeHeld(key)
	}
	sources := map[escapeKey]bool{}
	for pointee := range state.escapeStatePoints[key] {
		if pointee.escapeKeyPointee {
			sources[escapeKeyUnknown()] = true
		}
		for held := range state.escapeHeld(pointee) {
			sources[held] = true
		}
	}
	return sources
}

// escapeAddressSources returns what an address of the input may point to,
// the local, or what the local points to when the access goes through it.
func (state *escapeState) escapeAddressSources(sigIdx ast.CXTypeSignatureIndex) map[escapeKey]bool {
	prgrm := state.escapeStateProgram
	sig := prgrm.CXTypeSignatureFromArrayGet(sigIdx)
	variableName := StripNameNumber(prgrm, sig.NameGid)
	specs, found := state.escapeStateLocals[variableName]
	if !found {
		return escapeUnknownSources()
	}
	key := escapeKey{escapeKeyName: variableName}
	if escapeAccessInside(prgrm, specs, state.escapeStateStructs[variableName], sig) {
		return map[escapeKey]bool{key: true}
	}
	sources := state.escapeClosure(key)
	delete(sources, key)
	return sources
}

// escapeStore handles sources written to an output. A write inside a local
// makes the local hold them. Any other write lets them escape.
func (state *escapeState) escapeStore(outputIdx ast.CXTypeSignatureIndex, sources map[escapeKey]bool) {
	if len(sources) == 0 {
		return
	}
	prgrm := state.escapeStateProgram
	sig := prgrm.CXTypeSignatureFromArrayGet(outputIdx)
	variableName := StripNameNumber(prgrm, sig.NameGid)
	specs, found := state.escapeStateLocals[variableName]
	if !found {
		state.escapeAdd(sources)
		return
	}
	key := escapeKey{escapeKeyName: variableName}
	if escapeAccessInside(prgrm, specs, state.escapeStateStructs[variableName], sig) {
		state.escapePointsAdd(key, sources)
		return
	}
	// A write through a pointer to locals only stays in them.
	pointees := state.escapeStatePoints[key]
	for pointee := range pointees {
		if pointee.escapeKeyPointee {
			state.escapeAdd(sources)
			return
		}
	}
	if len(pointees) == 0 {
		state.escapeAdd(sources)
		return
	}
	for pointee := range pointees {
		state.escapePointsAdd(pointee, sources)
	}
}

// escapePointsAdd records that holder may hold the addresses of sources.
func (state *escapeState) escapePointsAdd(holder escapeKey, sources map[escapeKey]bool) {
	for key := range sources {
		if state.escapeLoopOutlives(holder, key) {
			state.escapeAdd(map[escapeKey]bool{key: true})
		}
	}
	points := state.escapeStatePoints[holder]
	if points == nil {
		points = map[escapeKey]bool{}
		state.escapeStatePoints[holder] = points
	}
	for key := range sources {
		if !points[key] {
			points[key] = true
			state.escapeStateChanged = true
		}
	}
}

// escapeAdd marks sources as escaped.
func (state *escapeState) escapeAdd(sources map[escapeKey]bool) {
	for key := range sources {
		if !state.escapeStateEscaped[key] {
			state.escapeStateEscaped[key] = true
			state.escapeStateChanged = true
		}
	}
}

// escapeClosure returns key and every location reachable from it through
// the addresses locals hold.
func (state *escapeState) escapeClosure(key escapeKey) map[escapeKey]bool {
	closure := map[escapeKey]bool{key: true}
	pending := []escapeKey{key}
	for len(pending) > 0 {
		next := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		for held := range state.escapeStatePoints[next] {
			if !closure[held] {
				closure[held] = true
				pending = append(pending, held)
			}
		}
	}
	return closure
}

// escapeHeld returns the locations whose address the value of key may hold,
// directly or through the addresses those hold.
func (state *escapeState) escapeHeld(key escapeKey) map[escapeKey]bool {
	held := map[escapeKey]bool{}
	for pointee := range state.escapeStatePoints[key] {
		for reached := range state.escapeClosure(pointee) {
			held[reached] = true
		}
	}
	return held
}

// escapeStoreUnknown records that outputs get values the analysis does not
// follow.
func (state *escapeState) escapeStoreUnknown(outputs []ast.CXTypeSignatureIndex) {
	for _, outputIdx := range outputs {
		state.escapeStore(outputIdx, escapeUnknownSources())
	}
}

// escapeStructLiteralTemporary reports whether sig reads the temporary of a
// &T{...}, a *T that StructLiteralAssignment declares to hold the T itself.
func (state *escapeState) escapeStructLiteralTemporary(temporaryName stringpool.StringGid, sig *ast.CXTypeSignature) bool {
	prgrm := state.escapeStateProgram
	specs := state.escapeStateLocals[temporaryName]
	if !TemporaryVariable(prgrm, temporaryName) || state.escapeStateStructs[temporaryName] == nil || len(specs) == 0 || specs[len(specs)-1] != opcodetable.DeclarationPointer {
		return false
	}
	if sig.Type != ast.TypeCXArgumentDeprecate {
		return true
	}
	arg := prgrm.CXArgGet(ast.CXArgumentIndex(sig.Meta))
	return len(arg.Fields) == 0 && len(arg.Indexes) == 0
}

// escapeLoopAdd records the loop that a backward jump at expression i closes.
func (state *escapeState) escapeLoopAdd(i int, op *ast.CXAtomicOperator, operator *ast.CXFunction) {
	if !operator.BuiltIn() {
		return
	}
	switch operator.Opcode {
	case opcodetable.OpJmp, opcodetable.OpGoto, opcodetable.OpBreak, opcodetable.OpContinue:
	default:
		return
	}
	for _, lines := range []int{op.ThenDelta, op.ElseDelta} {
		if target := i + lines + 1; target <= i {
			state.escapeStateLoops = append(state.escapeStateLoops, [2]int{target, i})
		}
	}
}

// escapeLoopOutlives reports whether holder outlives a pass of a loop that
// declares key. Go lets such an address escape, so each pass gets its own.
func (state *escapeState) escapeLoopOutlives(holder escapeKey, key escapeKey) bool {
	if key.escapeKeyPointee || holder.escapeKeyPointee {
		return false
	}
	holderDeclared := state.escapeStateDeclared[holder.escapeKeyName]
	for _, loop := range state.escapeStateLoops {
		for _, declared := range state.escapeStateDeclared[key.escapeKeyName] {
			if declared < loop[0] || declared > loop[1] {
				continue
			}
			inside := len(holderDeclared) > 0
			for _, holderIndex := range holderDeclared {
				inside = inside && holderIndex >= loop[0] && holderIndex <= loop[1]
			}
			if !inside {
				return true
			}
		}
	}
	return false
}
