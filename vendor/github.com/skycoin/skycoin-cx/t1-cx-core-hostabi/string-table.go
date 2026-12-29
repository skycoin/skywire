package hostabi

import (
	"bytes"
	"math"

	gidtag "github.com/skycoin/skycoin-cx/t0-cx-core-gidtag"
)

// StringTableCountMaximum is the most strings a program may hold at once.
const StringTableCountMaximum = 1024

// StringTable stores the strings of a program by gid. Equal bytes have one gid
// and a reference count.
type StringTable struct {
	stringTableRows []stringTableRow
	// stringTableBuckets and stringTableFree hold a row plus 1, 0 for none.
	stringTableBuckets [StringTableCountMaximum]int32
	stringTableFree    int32
}

// StringTableCreate keeps a copy of text and returns its gid. Text that is stored
// already gets the same gid and one more use.
func (table *StringTable) StringTableCreate(text []byte) (int64, CommandError) {
	hash := uint32(2166136261)
	for _, character := range text {
		hash = (hash ^ uint32(character)) * 16777619
	}
	bucket := &table.stringTableBuckets[hash%StringTableCountMaximum]
	for next := *bucket; next != 0; next = table.stringTableRows[next-1].stringTableRowNext {
		row := &table.stringTableRows[next-1]
		if row.stringTableRowHash == hash && bytes.Equal(row.stringTableRowText, text) {
			if row.stringTableRowReferenceCount == math.MaxUint32 {
				return 0, CommandErrorReferenceCountMaximum
			}
			row.stringTableRowReferenceCount++
			return ResourceGidMake(gidtag.HostAbiString, int(next-1), row.stringTableRowGeneration), CommandErrorNone
		}
	}
	index := int(table.stringTableFree) - 1
	switch {
	case index >= 0:
		table.stringTableFree = table.stringTableRows[index].stringTableRowNext
	case len(table.stringTableRows) == StringTableCountMaximum:
		return 0, CommandErrorStringTableFull
	default:
		index = len(table.stringTableRows)
		table.stringTableRows = append(table.stringTableRows, stringTableRow{})
	}
	row := &table.stringTableRows[index]
	row.stringTableRowText = append(row.stringTableRowText[:0], text...)
	row.stringTableRowHash = hash
	row.stringTableRowGeneration = ResourceGidGenerationNext(row.stringTableRowGeneration)
	row.stringTableRowReferenceCount = 1
	row.stringTableRowNext = *bucket
	*bucket = int32(index) + 1
	return ResourceGidMake(gidtag.HostAbiString, index, row.stringTableRowGeneration), CommandErrorNone
}

// StringTableText returns the bytes of the string gid, false for a gid that is
// not stored. The caller must not change them.
func (table *StringTable) StringTableText(gid int64) ([]byte, bool) {
	index, generation, valid := ResourceGidIndex(gid, gidtag.HostAbiString, len(table.stringTableRows))
	if !valid || table.stringTableRows[index].stringTableRowReferenceCount == 0 || table.stringTableRows[index].stringTableRowGeneration != generation {
		return nil, false
	}
	return table.stringTableRows[index].stringTableRowText, true
}

// StringTableReferenceRemove takes one use from the string gid and frees it at 0.
func (table *StringTable) StringTableReferenceRemove(gid int64) CommandError {
	if _, stored := table.StringTableText(gid); !stored {
		return CommandErrorStringInvalid
	}
	index := int32(uint32(gid))
	row := &table.stringTableRows[index]
	row.stringTableRowReferenceCount--
	if row.stringTableRowReferenceCount > 0 {
		return CommandErrorNone
	}
	link := &table.stringTableBuckets[row.stringTableRowHash%StringTableCountMaximum]
	for *link != index+1 {
		link = &table.stringTableRows[*link-1].stringTableRowNext
	}
	*link = row.stringTableRowNext
	row.stringTableRowNext = table.stringTableFree
	table.stringTableFree = index + 1
	return CommandErrorNone
}
