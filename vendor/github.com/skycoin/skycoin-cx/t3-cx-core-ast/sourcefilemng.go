package ast

import (
	"fmt"

	assert "github.com/skycoin/skycoin-cx/t0-cx-core-assert"
	gidtag "github.com/skycoin/skycoin-cx/t0-cx-core-gidtag"
	objmodel "github.com/skycoin/skycoin-cx/t1-cx-core-objmodel"
	stringpool "github.com/skycoin/skycoin-cx/t2-cx-core-stringpool"
)

// SourceFileGid names one source file path in SourceFileMng, see #413. It has
// the Gid layout of docs/ObjectModel.md, and every slot keeps
// GidGenerationFirst, since a file is never released. SourceFileGidNil is no
// file, the empty path.
type SourceFileGid int64

const (
	SourceFileGidTypeTag objmodel.TypeTag = gidtag.SourceFile
	SourceFileGidNil     SourceFileGid    = 0
)

// SourceFileMng holds the path of every source file once, as a string pool
// Gid. It is written by hand like the string pool, because a file is never
// released.
type SourceFileMng struct {
	SourceFileMngPaths []stringpool.StringGid
}

// SourceFileMngInit sets up an empty manager with room for capacity files.
func (mng *SourceFileMng) SourceFileMngInit(capacity int) {
	mng.SourceFileMngPaths = make([]stringpool.StringGid, 0, capacity)
}

// SourceFileIntern returns the Gid of the file with path, registering it on
// first use. A program has few files, so a scan finds an earlier one.
func (mng *SourceFileMng) SourceFileIntern(path stringpool.StringGid) SourceFileGid {
	if path == stringpool.StringGidNil {
		return SourceFileGidNil
	}
	for slot, have := range mng.SourceFileMngPaths {
		if have == path {
			return SourceFileGid(objmodel.GidCompose(SourceFileGidTypeTag, objmodel.GidGenerationFirst, uint32(slot)))
		}
	}
	slot := len(mng.SourceFileMngPaths)
	if uint64(slot) >= objmodel.GidCapMax {
		assert.InvariantTrue(false, assert.ViolationText(fmt.Sprintf("SourceFileMng full at %d files", slot)))
	}
	mng.SourceFileMngPaths = append(mng.SourceFileMngPaths, path)
	return SourceFileGid(objmodel.GidCompose(SourceFileGidTypeTag, objmodel.GidGenerationFirst, uint32(slot)))
}

// SourceFilePath returns the path of the file gid names. SourceFileGidNil
// gives StringGidNil.
func (mng *SourceFileMng) SourceFilePath(gid SourceFileGid) stringpool.StringGid {
	if gid == SourceFileGidNil {
		return stringpool.StringGidNil
	}
	slot := objmodel.GidIndex(int64(gid))
	if objmodel.GidTypeTag(int64(gid)) != SourceFileGidTypeTag || objmodel.GidGeneration(int64(gid)) != objmodel.GidGenerationFirst || uint64(slot) >= uint64(len(mng.SourceFileMngPaths)) {
		objmodel.GidFirstGenerationFailureReport(int64(gid), SourceFileGidTypeTag, len(mng.SourceFileMngPaths))
	}
	return mng.SourceFileMngPaths[slot]
}

// SourceFileLen returns the number of registered files.
func (mng *SourceFileMng) SourceFileLen() int {
	return len(mng.SourceFileMngPaths)
}
