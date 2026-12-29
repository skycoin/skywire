package hostabi

import (
	gidtag "github.com/skycoin/skycoin-cx/t0-cx-core-gidtag"
)

// FileTableCountMaximum is the most files a program may hold open at once.
const FileTableCountMaximum = 256

// FileTable names the open files of a program by gid.
type FileTable struct {
	fileTableRows [FileTableCountMaximum]fileTableRow
}

// FileTableFull reports whether no file can be added.
func (table *FileTable) FileTableFull() bool {
	return table.fileTableIndexFree() < 0
}

func (table *FileTable) fileTableIndexFree() int {
	for index := range table.fileTableRows {
		if table.fileTableRows[index].fileTableRowAccess == 0 {
			return index
		}
	}
	return -1
}

// FileTableAdd returns the gid of the file resource, opened for access.
func (table *FileTable) FileTableAdd(resource int64, access FileAccess) (int64, CommandError) {
	index := table.fileTableIndexFree()
	if index < 0 {
		return 0, CommandErrorFileTableFull
	}
	row := &table.fileTableRows[index]
	*row = fileTableRow{resource, ResourceGidGenerationNext(row.fileTableRowGeneration), access}
	return ResourceGidMake(gidtag.HostAbiFile, index, row.fileTableRowGeneration), CommandErrorNone
}

// FileTableOpen returns the resource and access of the file gid, false for a
// gid that names no open file.
func (table *FileTable) FileTableOpen(gid int64) (int64, FileAccess, bool) {
	index, generation, valid := ResourceGidIndex(gid, gidtag.HostAbiFile, FileTableCountMaximum)
	if !valid || table.fileTableRows[index].fileTableRowAccess == 0 || table.fileTableRows[index].fileTableRowGeneration != generation {
		return 0, 0, false
	}
	return table.fileTableRows[index].fileTableRowResource, table.fileTableRows[index].fileTableRowAccess, true
}

// FileTableRemove frees the row of an open file.
func (table *FileTable) FileTableRemove(gid int64) {
	if _, _, open := table.FileTableOpen(gid); open {
		table.fileTableRows[uint32(gid)].fileTableRowAccess = 0
	}
}
