//go:build cxfx

package graphics

import (
	"time"
)

type Event struct {
	eventType EventType
	action    ActionType
	time      uint64
	// horizontal and vertical are the width and height of a size event and
	// the x and y of a position, cursor or mouse event.
	horizontal float64
	vertical   float64
	key        int32
	scancode   int64
	mods       int32
}

func EventPush(eventType EventType) {
	mutex.Lock()
	defer mutex.Unlock()

	// VIOLATION: created outside manager; phase 1.
	event := Event{
		eventType,
		ActionRelease, // TODO : ACTION_NONE
		uint64(time.Now().UnixNano()),
		0.0,
		0.0,
		0,
		0,
		0,
	}
	if eventCount < len(events) {
		events[eventCount] = event
	} else {
		events = append(events, event)
	}
	eventCount++
}
