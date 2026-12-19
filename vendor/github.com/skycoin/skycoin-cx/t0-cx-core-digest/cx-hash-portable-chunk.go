//go:build tinygo

package digest

// cxHashPortableChunk is the chunk being hashed, section 2.4.
type cxHashPortableChunk struct {
	cxHashPortableChunkCv               [8]uint32
	cxHashPortableChunkCounter          uint64
	cxHashPortableChunkBlock            [cxHashPortableBlockSizeBytes]byte
	cxHashPortableChunkBlockUsedBytes   int
	cxHashPortableChunkBlocksCompressed int
}

func cxHashPortableChunkNew(counter uint64) cxHashPortableChunk {
	return cxHashPortableChunk{cxHashPortableChunkCv: cxHashPortableIv, cxHashPortableChunkCounter: counter}
}

func (chunk *cxHashPortableChunk) length() int {
	return cxHashPortableBlockSizeBytes*chunk.cxHashPortableChunkBlocksCompressed + chunk.cxHashPortableChunkBlockUsedBytes
}

func (chunk *cxHashPortableChunk) startFlag() uint32 {
	if chunk.cxHashPortableChunkBlocksCompressed == 0 {
		return cxHashPortableFlagChunkStart
	}
	return 0
}

func (chunk *cxHashPortableChunk) update(input []byte) {
	for len(input) > 0 {
		if chunk.cxHashPortableChunkBlockUsedBytes == cxHashPortableBlockSizeBytes {
			words := cxHashPortableWords(chunk.cxHashPortableChunkBlock)
			state := cxHashPortableCompress(chunk.cxHashPortableChunkCv, words, chunk.cxHashPortableChunkCounter, cxHashPortableBlockSizeBytes, chunk.startFlag())
			chunk.cxHashPortableChunkCv = [8]uint32(state[:8])
			chunk.cxHashPortableChunkBlocksCompressed++
			chunk.cxHashPortableChunkBlock = [cxHashPortableBlockSizeBytes]byte{}
			chunk.cxHashPortableChunkBlockUsedBytes = 0
		}
		taken := copy(chunk.cxHashPortableChunkBlock[chunk.cxHashPortableChunkBlockUsedBytes:], input)
		chunk.cxHashPortableChunkBlockUsedBytes += taken
		input = input[taken:]
	}
}

func (chunk *cxHashPortableChunk) output() cxHashPortableNode {
	return cxHashPortableNode{
		cxHashPortableNodeCv:             chunk.cxHashPortableChunkCv,
		cxHashPortableNodeBlock:          cxHashPortableWords(chunk.cxHashPortableChunkBlock),
		cxHashPortableNodeCounter:        chunk.cxHashPortableChunkCounter,
		cxHashPortableNodeBlockUsedBytes: uint32(chunk.cxHashPortableChunkBlockUsedBytes),
		cxHashPortableNodeFlags:          chunk.startFlag() | cxHashPortableFlagChunkEnd,
	}
}
