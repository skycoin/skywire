//go:build tinygo

package digest

// cxHashPortableNode is the input of the last compression of a chunk or a
// parent, which gives either its chaining value or the root output.
type cxHashPortableNode struct {
	cxHashPortableNodeCv             [8]uint32
	cxHashPortableNodeBlock          [16]uint32
	cxHashPortableNodeCounter        uint64
	cxHashPortableNodeBlockUsedBytes uint32
	cxHashPortableNodeFlags          uint32
}

func (node cxHashPortableNode) chainingValue() [8]uint32 {
	state := cxHashPortableCompress(node.cxHashPortableNodeCv, node.cxHashPortableNodeBlock, node.cxHashPortableNodeCounter, node.cxHashPortableNodeBlockUsedBytes, node.cxHashPortableNodeFlags)
	return [8]uint32(state[:8])
}
