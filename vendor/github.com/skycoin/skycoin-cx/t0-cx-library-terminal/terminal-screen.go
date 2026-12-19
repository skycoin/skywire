package terminal

import (
	"strconv"
)

// Screen is the terminal a program draws on, which the screen functions of
// the terminal library reach. cx sets an OS terminal with ScreenSet, and a
// wasm host or a test sets its own.
type Screen interface {
	// ScreenSizeGet returns the columns and rows, 0 and 0 when unknown.
	ScreenSizeGet() (columns int32, rows int32)
	// ScreenWrite writes control sequences in order with the prints.
	ScreenWrite(sequence []byte)
	// ScreenRawSet turns raw key input on or off and reports success.
	ScreenRawSet(raw bool) bool
	// ScreenInputRead copies the input bytes that arrived into buffer
	// without waiting and returns their count, 0 when there are none.
	ScreenInputRead(buffer []byte) int
}

// ScreenSet makes backing the terminal of the screen functions and drops
// the input bytes read from the one before.
func ScreenSet(backing Screen) {
	screen = backing
	screenInput = screenInput[:0]
}

// ScreenSizeGet returns the columns and rows of the terminal.
func ScreenSizeGet() (int32, int32) {
	return screen.ScreenSizeGet()
}

// ScreenClear clears the terminal and moves the cursor to the top left.
func ScreenClear() {
	screen.ScreenWrite([]byte("\x1b[2J\x1b[H"))
}

// ScreenCursorMove moves the cursor to column and row, counted from 0.
// VIOLATION VMALLOC-018: a system library call allocates in Go and the OS, #407.
func ScreenCursorMove(column int32, row int32) {
	sequence := strconv.AppendInt([]byte{0x1b, '['}, int64(max(row, 0))+1, 10)
	sequence = strconv.AppendInt(append(sequence, ';'), int64(max(column, 0))+1, 10)
	screen.ScreenWrite(append(sequence, 'H'))
}

// ScreenCursorVisibleSet shows or hides the cursor.
func ScreenCursorVisibleSet(visible bool) {
	if visible {
		screen.ScreenWrite([]byte("\x1b[?25h"))
		return
	}
	screen.ScreenWrite([]byte("\x1b[?25l"))
}

// ScreenStyleSet sets the colors and attributes of the text printed after
// it. A color is one of the 256 of the terminal, and -1 is the default.
// attributes adds the Style constants, 0 for none.
// VIOLATION VMALLOC-018: a system library call allocates in Go and the OS, #407.
func ScreenStyleSet(foreground int32, background int32, attributes int32) {
	sequence := []byte{0x1b, '[', '0'}
	for index, code := range [...]int32{StyleBold, StyleDim, StyleItalic, StyleUnderline, StyleBlink, 0, StyleReverse} {
		if code != 0 && attributes&code != 0 {
			sequence = strconv.AppendInt(append(sequence, ';'), int64(index+1), 10)
		}
	}
	if foreground >= 0 && foreground < 256 {
		sequence = strconv.AppendInt(append(sequence, ';', '3', '8', ';', '5', ';'), int64(foreground), 10)
	}
	if background >= 0 && background < 256 {
		sequence = strconv.AppendInt(append(sequence, ';', '4', '8', ';', '5', ';'), int64(background), 10)
	}
	screen.ScreenWrite(append(sequence, 'm'))
}

// ScreenRawSet turns raw key input on or off and reports success. In raw
// mode keys arrive one by one, without echo, as ScreenKeyRead reads them.
func ScreenRawSet(raw bool) bool {
	return screen.ScreenRawSet(raw)
}

// ScreenKeyRead returns the next key without waiting, KeyNone when there is
// none. The escape sequence of a special key is one key, and an escape that
// is not followed by the rest of a sequence is the key 27.
func ScreenKeyRead() int32 {
	var buffer [64]byte
	if count := screen.ScreenInputRead(buffer[:]); count > 0 {
		screenInput = append(screenInput, buffer[:count]...)
	}
	if len(screenInput) == 0 {
		return KeyNone
	}
	key, keyBytes := screenKeyDecode(screenInput)
	screenInput = screenInput[:copy(screenInput, screenInput[keyBytes:])]
	return key
}
