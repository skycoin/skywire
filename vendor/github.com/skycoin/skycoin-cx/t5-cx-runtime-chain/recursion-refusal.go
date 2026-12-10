package chain

import (
	"github.com/skycoin/skycoin-cx/t2-cx-runtime-ir"
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
)

// recursionRefusal returns a refusal naming the first cycle of calls
// among the functions of prgrm, direct or mutual, or nil when there is
// none. A chain call may not recurse (decision D180). The cycles are found
// by ir.CallGraphBuild, the analysis of the recursion warning (D144), run
// on a graph that holds one call instruction per call of the program.
func recursionRefusal(prgrm *ast.CXProgram) *Refusal {
	count := prgrm.CXProgramFunctionSlotCount()
	graphImage := ir.Image{ImageFuncs: make([]ir.Func, count), ImageEntryInit: ir.ImageFuncNone, ImageEntryMain: ir.ImageFuncNone}
	for index := 0; index < count; index++ {
		fn := prgrm.CXProgramFunctionSlotLive(index)
		if fn == nil || fn.BuiltIn() {
			continue
		}
		for line := range fn.Expressions {
			callee := recursionCallee(prgrm, &fn.Expressions[line])
			if callee >= 0 {
				graphImage.ImageFuncs[index].FuncCode = append(graphImage.ImageFuncs[index].FuncCode, ir.Instr{InstrOpcode: ir.OpcodeCall, InstrM: uint32(callee)})
			}
		}
	}
	graph := ir.CallGraphBuild(&graphImage)
	if len(graph.CallGraphCycleCalls) == 0 {
		return nil
	}
	site := graph.CallGraphCycleCalls[0]
	cycle := recursionCyclePath(&graphImage, site.CallSiteCallee, site.CallSiteCaller)
	cycleText := recursionFunctionName(prgrm, cycle[0])
	for _, index := range cycle[1:] {
		cycleText += " -> " + recursionFunctionName(prgrm, index)
	}
	cycleText += " -> " + recursionFunctionName(prgrm, cycle[0])
	return refusalNew(RefusalCodeRecursion, "a chain program cannot recurse, the calls %s form a cycle", cycleText)
}

// recursionCallee returns the slot of the function expr calls, or -1
// when it calls none: a line marker, a declaration or a built-in.
func recursionCallee(prgrm *ast.CXProgram, expr *ast.CXExpression) int {
	if expr.Type == ast.CXOperationTypeLine {
		return -1
	}
	atomicOperator, err := prgrm.CXAtomicOpGet(expr.Index)
	if err != nil {
		return -1
	}
	operator := prgrm.CxIrState.CxIrStateFunctionGetOrNil(atomicOperator.Callee)
	if operator == nil || operator.BuiltIn() {
		return -1
	}
	return operator.Index
}

// recursionCyclePath returns the functions on a shortest path of calls
// from start to end, both included. end calls start back, so the path
// with that call is a cycle.
func recursionCyclePath(graphImage *ir.Image, start uint32, end uint32) []uint32 {
	previous := map[uint32]uint32{start: start}
	queue := []uint32{start}
	for len(queue) > 0 {
		funcIndex := queue[0]
		queue = queue[1:]
		if funcIndex == end {
			break
		}
		for _, instr := range graphImage.ImageFuncs[funcIndex].FuncCode {
			if _, seen := previous[instr.InstrM]; !seen {
				previous[instr.InstrM] = funcIndex
				queue = append(queue, instr.InstrM)
			}
		}
	}
	if _, found := previous[end]; !found {
		return []uint32{start}
	}
	path := []uint32{end}
	for funcIndex := end; funcIndex != start; {
		funcIndex = previous[funcIndex]
		path = append(path, funcIndex)
	}
	for left, right := 0, len(path)-1; left < right; left, right = left+1, right-1 {
		path[left], path[right] = path[right], path[left]
	}
	return path
}

// recursionFunctionName returns the function in slot index as
// package.function.
func recursionFunctionName(prgrm *ast.CXProgram, index uint32) ast.CXNameText {
	fn := prgrm.CXProgramFunctionSlotLive(int(index))
	functionName := prgrm.CXProgramNameText(fn.NameGid)
	if pkg, err := prgrm.PackageFromArrayGet(fn.Package); err == nil {
		functionName = prgrm.CXProgramNameText(pkg.NameGid) + "." + functionName
	}
	return functionName
}
