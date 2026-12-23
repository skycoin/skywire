package ast

import (
	stringpool "github.com/skycoin/skycoin-cx/t2-cx-core-stringpool"
)

// OsProfileMng holds the running CPU profiles in a backing array. A stopped
// profile leaves its slot with OsProfilePath StringGidNil for the next one.
type OsProfileMng struct {
	OsProfileMngSlots []OsProfile
}

// OsProfileFind returns the slot of the running profile at path, or -1.
func (profiles *OsProfileMng) OsProfileFind(path stringpool.StringGid) int {
	for slot := range profiles.OsProfileMngSlots {
		if profiles.OsProfileMngSlots[slot].OsProfilePath == path {
			return slot
		}
	}
	return -1
}

// OsProfileAdd records a running profile at path, reusing a free slot.
func (profiles *OsProfileMng) OsProfileAdd(path stringpool.StringGid, stop func() error) {
	profile := OsProfile{OsProfilePath: path, OsProfileStop: stop}
	if slot := profiles.OsProfileFind(path); slot >= 0 {
		profiles.OsProfileMngSlots[slot] = profile
		return
	}
	if slot := profiles.OsProfileFind(stringpool.StringGidNil); slot >= 0 {
		profiles.OsProfileMngSlots[slot] = profile
		return
	}
	profiles.OsProfileMngSlots = append(profiles.OsProfileMngSlots, profile)
}

// OsProfilesStop stops every running profile and returns the first failure.
func (profiles *OsProfileMng) OsProfilesStop() error {
	var failure error
	for _, profile := range profiles.OsProfileMngSlots {
		if profile.OsProfilePath == stringpool.StringGidNil {
			continue
		}
		if err := profile.OsProfileStop(); err != nil && failure == nil {
			failure = err
		}
	}
	profiles.OsProfileMngSlots = nil
	return failure
}
