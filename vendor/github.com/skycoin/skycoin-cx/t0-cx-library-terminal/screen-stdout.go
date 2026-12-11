package terminal

import (
	"os"
)

// Key codes above the bytes, which ScreenKeyRead returns for the escape
// sequences of the special keys. A byte is its own key code.
const (
	KeyNone      int32 = -1
	KeyUp        int32 = 256
	KeyDown      int32 = 257
	KeyRight     int32 = 258
	KeyLeft      int32 = 259
	KeyHome      int32 = 260
	KeyEnd       int32 = 261
	KeyInsert    int32 = 262
	KeyDelete    int32 = 263
	KeyPageUp    int32 = 264
	KeyPageDown  int32 = 265
	KeyFunction1 int32 = 266 // F1 to F12 are KeyFunction1 to KeyFunction1+11.
)

// Style attributes of ScreenStyleSet, added together.
const (
	StyleBold      int32 = 1
	StyleDim       int32 = 2
	StyleItalic    int32 = 4
	StyleUnderline int32 = 8
	StyleBlink     int32 = 16
	StyleReverse   int32 = 32
)

// VIOLATION: state outside State. Owner: t0-cx-library-terminal; moves to TerminalMng in phase 1.
var screen Screen = ScreenStdout{}

// VIOLATION: state outside State. Owner: t0-cx-library-terminal; moves to TerminalMng in phase 1.
var screenInput []byte

// ScreenStdout is the terminal before ScreenSet, which the cores keep. It
// writes the control sequences to standard output and has no size, no raw
// mode, so only turning raw mode off succeeds, and no input.
type ScreenStdout struct{}

func (ScreenStdout) ScreenSizeGet() (int32, int32) { return 0, 0 }
func (ScreenStdout) ScreenWrite(sequence []byte)   { ScreenStdoutWrite(sequence) }
func (ScreenStdout) ScreenRawSet(raw bool) bool    { return !raw }
func (ScreenStdout) ScreenInputRead([]byte) int    { return 0 }

// screenKeyDecode returns the first key of input and its length in bytes.
func screenKeyDecode(input []byte) (int32, int) {
	if input[0] != 0x1b || len(input) < 3 || (input[1] != '[' && input[1] != 'O') {
		return int32(input[0]), 1
	}
	if input[1] == 'O' {
		if key, found := screenKeyLetter(input[2]); found {
			return key, 3
		}
		return 0x1b, 1
	}
	if key, found := screenKeyLetter(input[2]); found {
		return key, 3
	}
	parameterCode := 0
	for index := 2; index < len(input) && index < 8; index++ {
		switch character := input[index]; {
		case character >= '0' && character <= '9':
			parameterCode = parameterCode*10 + int(character-'0')
		case character == '~':
			if key, found := screenKeyTilde(parameterCode); found {
				return key, index + 1
			}
			return 0x1b, 1
		case character == ';':
			parameterCode = 0
		default:
			if key, found := screenKeyLetter(character); found {
				return key, index + 1
			}
			return 0x1b, 1
		}
	}
	return 0x1b, 1
}

// screenKeyLetter is the key of the final letter of ESC [ x or ESC O x.
func screenKeyLetter(letter byte) (int32, bool) {
	switch letter {
	case 'A':
		return KeyUp, true
	case 'B':
		return KeyDown, true
	case 'C':
		return KeyRight, true
	case 'D':
		return KeyLeft, true
	case 'H':
		return KeyHome, true
	case 'F':
		return KeyEnd, true
	case 'P', 'Q', 'R', 'S':
		return KeyFunction1 + int32(letter-'P'), true
	}
	return 0, false
}

// screenKeyTilde is the key of ESC [ parameterCode ~.
func screenKeyTilde(parameterCode int) (int32, bool) {
	switch parameterCode {
	case 1, 7:
		return KeyHome, true
	case 2:
		return KeyInsert, true
	case 3:
		return KeyDelete, true
	case 4, 8:
		return KeyEnd, true
	case 5:
		return KeyPageUp, true
	case 6:
		return KeyPageDown, true
	case 15:
		return KeyFunction1 + 4, true
	case 17, 18, 19, 20, 21:
		return KeyFunction1 + 5 + int32(parameterCode-17), true
	case 23, 24:
		return KeyFunction1 + 10 + int32(parameterCode-23), true
	}
	return 0, false
}

// ScreenStdoutWrite writes sequence to standard output. A failed write is
// ignored, as a failed print is.
func ScreenStdoutWrite(sequence []byte) {
	if _, err := os.Stdout.Write(sequence); err != nil {
		return
	}
}
