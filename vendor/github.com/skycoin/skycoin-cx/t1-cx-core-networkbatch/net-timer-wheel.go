package networkbatch

import "net/netip"

// netTimerSlotCount is the number of slots of the timer wheel, one
// millisecond each. A timer waits in the slot of its deadline modulo the
// count and is checked once per turn of the wheel.
const netTimerSlotCount = 256

// NetTimerWheel holds one timeout per socket index in a hashed timer wheel
// (Varghese and Lauck, SOSP 1987). Start and stop cost O(1), and an advance
// costs the slots it passes, at most one turn, plus the timers in them.
type NetTimerWheel struct {
	timerDeadline [NetSocketCountMax]int64
	timerNext     [NetSocketCountMax]int32
	timerPrevious [NetSocketCountMax]int32
	timerSlotHead [netTimerSlotCount]int32
	// timerClock is the reading the wheel was last advanced to.
	timerClock int64
}

// timerWheelClear stops every timer.
func (wheel *NetTimerWheel) timerWheelClear() {
	*wheel = NetTimerWheel{timerClock: -1}
}

// TimerStart starts the timer of socket index, which must not run, to expire at
// deadline, a clock reading above 0.
func (wheel *NetTimerWheel) TimerStart(socketIndex int32, deadline int64) {
	slot := deadline % netTimerSlotCount
	wheel.timerDeadline[socketIndex] = deadline
	wheel.timerPrevious[socketIndex] = 0
	wheel.timerNext[socketIndex] = wheel.timerSlotHead[slot]
	if head := wheel.timerSlotHead[slot]; head != 0 {
		wheel.timerPrevious[head] = socketIndex
	}
	wheel.timerSlotHead[slot] = socketIndex
}

// TimerStop stops the timer of socket index if it runs.
func (wheel *NetTimerWheel) TimerStop(socketIndex int32) {
	deadline := wheel.timerDeadline[socketIndex]
	if deadline == 0 {
		return
	}
	next, previous := wheel.timerNext[socketIndex], wheel.timerPrevious[socketIndex]
	if previous != 0 {
		wheel.timerNext[previous] = next
	} else {
		wheel.timerSlotHead[deadline%netTimerSlotCount] = next
	}
	if next != 0 {
		wheel.timerPrevious[next] = previous
	}
	wheel.timerDeadline[socketIndex] = 0
}

// TimerAdvance moves the wheel to clock and calls fire for each timer that
// expired, stopped first.
func (wheel *NetTimerWheel) TimerAdvance(clock int64, fire func(socketIndex int32)) {
	if clock <= wheel.timerClock {
		return
	}
	steps := min(clock-wheel.timerClock, netTimerSlotCount)
	for tick := wheel.timerClock + 1; tick <= wheel.timerClock+steps; tick++ {
		socketIndex := wheel.timerSlotHead[tick%netTimerSlotCount]
		for socketIndex != 0 {
			next := wheel.timerNext[socketIndex]
			if wheel.timerDeadline[socketIndex] <= clock {
				wheel.TimerStop(socketIndex)
				fire(socketIndex)
			}
			socketIndex = next
		}
	}
	wheel.timerClock = clock
}

// peerHash is FNV-1a of the address and port.
func peerHash(address netip.AddrPort) uint32 {
	hash := uint32(2166136261)
	bytes := address.Addr().As16()
	for _, b := range bytes {
		hash = (hash ^ uint32(b)) * 16777619
	}
	hash = (hash ^ uint32(address.Port()>>8)) * 16777619
	return (hash ^ uint32(address.Port()&0xff)) * 16777619
}
