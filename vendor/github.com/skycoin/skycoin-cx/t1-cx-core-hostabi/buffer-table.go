package hostabi

import (
	"math"

	gidtag "github.com/skycoin/skycoin-cx/t0-cx-core-gidtag"
)

// BufferTableCountMaximum is the most buffers a program may hold at once, and
// BufferPageSizeBytes the step of their addresses.
const (
	BufferTableCountMaximum = BufferMemorySizeBytes / BufferPageSizeBytes
	BufferPageSizeBytes     = 4096
)

// BufferTable places the buffers of a program in its buffer memory. Each
// starts at a multiple of BufferPageSizeBytes and never moves.
type BufferTable struct {
	bufferTableRows      [BufferTableCountMaximum]bufferTableRow
	bufferTablePagesUsed [BufferTableCountMaximum]bool
}

// BufferTableCreate takes the first free part of bufferMemory that holds
// sizeBytes, clears it and returns the gid and the address in bufferMemory.
func (table *BufferTable) BufferTableCreate(sizeBytes int64, bufferMemory []byte) (gid int64, address int64, commandError CommandError) {
	if sizeBytes <= 0 {
		return 0, 0, CommandErrorRange
	}
	if sizeBytes > int64(len(bufferMemory)) {
		return 0, 0, CommandErrorBufferMemoryFull
	}
	index := 0
	for index < BufferTableCountMaximum && table.bufferTableRows[index].bufferTableRowReferenceCount != 0 {
		index++
	}
	if index == BufferTableCountMaximum {
		return 0, 0, CommandErrorBufferTableFull
	}
	pagesNeeded := (int(sizeBytes) + BufferPageSizeBytes - 1) / BufferPageSizeBytes
	pagesFree := 0
	for page := range table.bufferTablePagesUsed {
		if pagesFree++; table.bufferTablePagesUsed[page] {
			pagesFree = 0
		}
		if pagesFree < pagesNeeded {
			continue
		}
		start := (page + 1 - pagesNeeded) * BufferPageSizeBytes
		row := &table.bufferTableRows[index]
		*row = bufferTableRow{start, int(sizeBytes), ResourceGidGenerationNext(row.bufferTableRowGeneration), 1}
		table.bufferTablePagesSet(row, true)
		clear(bufferMemory[start : start+int(sizeBytes)])
		return ResourceGidMake(gidtag.HostAbiBuffer, index, row.bufferTableRowGeneration), int64(start), CommandErrorNone
	}
	return 0, 0, CommandErrorBufferMemoryFull
}

func (table *BufferTable) bufferTablePagesSet(row *bufferTableRow, used bool) {
	for address := row.bufferTableRowAddress; address < row.bufferTableRowAddress+row.bufferTableRowSizeBytes; address += BufferPageSizeBytes {
		table.bufferTablePagesUsed[address/BufferPageSizeBytes] = used
	}
}

// bufferTableRowOf returns the row of the buffer gid, nil for a gid that names
// no buffer.
func (table *BufferTable) bufferTableRowOf(gid int64) *bufferTableRow {
	index, generation, valid := ResourceGidIndex(gid, gidtag.HostAbiBuffer, BufferTableCountMaximum)
	if !valid || table.bufferTableRows[index].bufferTableRowReferenceCount == 0 || table.bufferTableRows[index].bufferTableRowGeneration != generation {
		return nil
	}
	return &table.bufferTableRows[index]
}

// BufferTableReferenceAdd adds one use to the buffer gid.
func (table *BufferTable) BufferTableReferenceAdd(gid int64) CommandError {
	row := table.bufferTableRowOf(gid)
	switch {
	case row == nil:
		return CommandErrorBufferInvalid
	case row.bufferTableRowReferenceCount == math.MaxUint32:
		return CommandErrorReferenceCountMaximum
	}
	row.bufferTableRowReferenceCount++
	return CommandErrorNone
}

// BufferTableReferenceRemove takes one use from the buffer gid and frees it at 0.
func (table *BufferTable) BufferTableReferenceRemove(gid int64) CommandError {
	row := table.bufferTableRowOf(gid)
	if row == nil {
		return CommandErrorBufferInvalid
	}
	row.bufferTableRowReferenceCount--
	if row.bufferTableRowReferenceCount == 0 {
		table.bufferTablePagesSet(row, false)
	}
	return CommandErrorNone
}

// BufferTableRange returns count bytes of the buffer gid from start on, in
// place in bufferMemory.
func (table *BufferTable) BufferTableRange(gid int64, start int64, count int64, bufferMemory []byte) ([]byte, CommandError) {
	row := table.bufferTableRowOf(gid)
	if row == nil {
		return nil, CommandErrorBufferInvalid
	}
	sizeBytes := int64(row.bufferTableRowSizeBytes)
	if start < 0 || count < 0 || start > sizeBytes || count > sizeBytes-start {
		return nil, CommandErrorRange
	}
	first := int64(row.bufferTableRowAddress) + start
	return bufferMemory[first : first+count : first+count], CommandErrorNone
}
