package gidtag

import "strconv"

// GidFault is the error of a Gid that names no live object of its type.
type GidFault struct {
	GidFaultGid     int64
	GidFaultTypeTag uint8
	// GidFaultSlotCount is how many slots the manager has.
	GidFaultSlotCount uint32
	// GidFaultSlotLive and GidFaultSlotGeneration are the slot gid points at.
	GidFaultSlotLive       bool
	GidFaultSlotGeneration uint32
}

// GidFaultOf returns the fault of gid in the manager of typeTag, given which
// of its slots are live and the generation of each.
func GidFaultOf(gid int64, typeTag uint8, live []bool, generations []uint32) GidFault {
	fault := GidFault{GidFaultGid: gid, GidFaultTypeTag: typeTag, GidFaultSlotCount: uint32(len(live))}
	if index := GidSlotIndex(gid); index < fault.GidFaultSlotCount {
		fault.GidFaultSlotLive, fault.GidFaultSlotGeneration = live[index], generations[index]
	}
	return fault
}

// Error names the Gid, the type and what is wrong.
func (fault GidFault) Error() string {
	typeName := string(NameTable[fault.GidFaultTypeTag])
	gidText := "gid 0x" + strconv.FormatUint(uint64(fault.GidFaultGid), 16)
	tag, index := GidTag(fault.GidFaultGid), GidSlotIndex(fault.GidFaultGid)
	switch {
	case fault.GidFaultGid <= 0:
		return gidText + " names no " + typeName
	case tag != fault.GidFaultTypeTag:
		otherName := "0x" + strconv.FormatUint(uint64(tag), 16)
		if int(tag) < len(NameTable) && NameTable[tag] != "" {
			otherName = string(NameTable[tag])
		}
		return gidText + " is of type " + otherName + ", not " + typeName
	case index >= fault.GidFaultSlotCount:
		return typeName + " " + gidText + " has no slot " + strconv.FormatUint(uint64(index), 10)
	case !fault.GidFaultSlotLive:
		return typeName + " " + gidText + " is released"
	}
	return typeName + " " + gidText + " is too old, slot " + strconv.FormatUint(uint64(index), 10) + " is at generation " + strconv.FormatUint(uint64(fault.GidFaultSlotGeneration), 10)
}
