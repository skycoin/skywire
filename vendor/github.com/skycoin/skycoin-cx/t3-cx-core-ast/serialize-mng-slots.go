package ast

// ----------------------------------------------------------------
//                     Managers

// serializeMngSlots is the bookkeeping of one manager besides its
// objects, see docs/ObjectModel.md.
type serializeMngSlots struct {
	serializeMngSlotsCapacity    int
	serializeMngSlotsGenerations []uint32
	serializeMngSlotsLive        []bool
	serializeMngSlotsFree        []uint32
	serializeMngSlotsNext        uint32
	serializeMngSlotsRetired     uint32
	serializeMngSlotsLiveCount   int
	serializeMngSlotsGrowable    bool
}
