package ir

// callGraphWalk is the state of the depth first walk of CallGraphBuild,
// Tarjan's strongly connected components with the walk stack kept apart.
type callGraphWalk struct {
	image     *Image
	graph     *CallGraph
	index     []uint32
	low       []uint32
	onStack   []bool
	walking   []bool
	stack     []uint32
	nextIndex uint32
}

// visit walks the callees of funcIndex. A call of a function still being walked
// closes a cycle. When funcIndex is the root of its component, the component is
// complete with every callee outside it, so its depth and stack are known.
func (walk *callGraphWalk) visit(funcIndex uint32) {
	walk.nextIndex++
	walk.index[funcIndex], walk.low[funcIndex] = walk.nextIndex, walk.nextIndex
	walk.stack = append(walk.stack, funcIndex)
	walk.onStack[funcIndex], walk.walking[funcIndex] = true, true
	code := walk.image.ImageFuncs[funcIndex].FuncCode
	for pc := range code {
		if code[pc].InstrOpcode != OpcodeCall {
			continue
		}
		callee := code[pc].InstrM
		if callee == funcIndex {
			walk.graph.CallGraphCycle[funcIndex] = true
		}
		if walk.walking[callee] {
			walk.graph.CallGraphCycleCalls = append(walk.graph.CallGraphCycleCalls, CallSite{CallSiteCaller: funcIndex, CallSitePc: uint32(pc), CallSiteCallee: callee})
		}
		if walk.index[callee] == 0 {
			walk.visit(callee)
			walk.low[funcIndex] = min(walk.low[funcIndex], walk.low[callee])
		} else if walk.onStack[callee] {
			walk.low[funcIndex] = min(walk.low[funcIndex], walk.index[callee])
		}
	}
	walk.walking[funcIndex] = false
	if walk.low[funcIndex] != walk.index[funcIndex] {
		return
	}
	first := len(walk.stack) - 1
	for walk.stack[first] != funcIndex {
		first--
	}
	component := walk.stack[first:]
	walk.stack = walk.stack[:first]
	for _, member := range component {
		walk.onStack[member] = false
		if len(component) > 1 {
			walk.graph.CallGraphCycle[member] = true
		}
	}
	for _, member := range component {
		walk.measure(member)
	}
}

// measure sets the depth and stack of funcIndex once its callees have theirs.
func (walk *callGraphWalk) measure(funcIndex uint32) {
	graph := walk.graph
	fn := &walk.image.ImageFuncs[funcIndex]
	graph.CallGraphNext[funcIndex] = ImageFuncNone
	if graph.CallGraphCycle[funcIndex] {
		graph.CallGraphReachesCycle[funcIndex] = true
		return
	}
	depth, below := uint32(0), uint32(0)
	for pc := range fn.FuncCode {
		in := &fn.FuncCode[pc]
		switch in.InstrOpcode {
		case OpcodeCallFrame:
			below = max(below, in.InstrN)
		case OpcodeCall:
			callee := in.InstrM
			if graph.CallGraphReachesCycle[callee] {
				graph.CallGraphReachesCycle[funcIndex] = true
				return
			}
			below = max(below, graph.CallGraphStackOf[callee])
			if graph.CallGraphNext[funcIndex] == ImageFuncNone || graph.CallGraphDepthOf[callee]+1 > depth {
				depth, graph.CallGraphNext[funcIndex] = graph.CallGraphDepthOf[callee]+1, callee
			}
		}
	}
	graph.CallGraphDepthOf[funcIndex] = depth
	graph.CallGraphStackOf[funcIndex] = fn.FuncFrameSizeBytes + below
}
