//go:build !nocxos

package fileopcodes

import (
	"os/exec"
)

// commandRunSlot is one process of osproc.RunStart. commandRunDone is closed
// when the process has ended and its streams are read, after
// commandRunWaitError is set.
type commandRunSlot struct {
	commandRunUsed       bool
	commandRunGeneration uint32
	commandRunCommand    *exec.Cmd
	commandRunDone       chan struct{}
	commandRunWaitError  error
	commandRunStdout     commandRunOutput
	commandRunStderr     commandRunOutput
}

// commandRunSlotOf returns the slot of gid, nil for a gid that names no
// running or unwaited process.
func commandRunSlotOf(gid int64) *commandRunSlot {
	if uint8(uint64(gid)>>commandRunGidTagShift) != CommandRunTag {
		return nil
	}
	index := uint64(uint32(gid))
	if index >= uint64(len(osprocCommandRunSlots)) {
		return nil
	}
	osprocCommandRunSlotsLock.Lock()
	defer osprocCommandRunSlotsLock.Unlock()
	slot := &osprocCommandRunSlots[index]
	if !slot.commandRunUsed || uint32(uint64(gid)>>commandRunGidGenerationShift)&commandRunGenerationMax != slot.commandRunGeneration {
		return nil
	}
	return slot
}

// commandRunSlotRelease frees slot for the next process with a new
// generation, so its old handle names nothing.
func commandRunSlotRelease(slot *commandRunSlot) {
	osprocCommandRunSlotsLock.Lock()
	defer osprocCommandRunSlotsLock.Unlock()
	generation := slot.commandRunGeneration + 1
	if generation > commandRunGenerationMax {
		generation = 1
	}
	stdout := slot.commandRunStdout.commandRunOutputBytes[:0]
	stderr := slot.commandRunStderr.commandRunOutputBytes[:0]
	*slot = commandRunSlot{commandRunGeneration: generation}
	slot.commandRunStdout.commandRunOutputBytes = stdout
	slot.commandRunStderr.commandRunOutputBytes = stderr
}

// commandRunSlotTake marks the first free slot taken and returns its index,
// -1 when every slot is taken.
func commandRunSlotTake() int {
	osprocCommandRunSlotsLock.Lock()
	defer osprocCommandRunSlotsLock.Unlock()
	for i := range osprocCommandRunSlots {
		if !osprocCommandRunSlots[i].commandRunUsed {
			osprocCommandRunSlots[i].commandRunUsed = true
			return i
		}
	}
	return -1
}

// commandRunSlotReturn frees a slot commandRunSlotTake took for a process
// that did not start. Its generation stays, as no handle named it.
func commandRunSlotReturn(slot *commandRunSlot) {
	osprocCommandRunSlotsLock.Lock()
	defer osprocCommandRunSlotsLock.Unlock()
	slot.commandRunUsed = false
}
