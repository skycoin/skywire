package partialparsing

import (
	"strconv"
	"unicode/utf8"
)

const sentinel = utf8.RuneSelf
const LexerBufferMin = 12
const LexerBufferMax = 20
const readCountMax = 10

func lower(ch rune) rune       { return ('a' - 'A') | ch } // returns lower-case ch iff ch is ASCII letter
func runeLetter(ch rune) bool  { return 'a' <= lower(ch) && lower(ch) <= 'z' || ch == '_' }
func runeDecimal(ch rune) bool { return '0' <= ch && ch <= '9' }
func runeHex(ch rune) bool     { return '0' <= ch && ch <= '9' || 'a' <= lower(ch) && lower(ch) <= 'f' }

func baseName(base int) numberBaseName {
	switch base {
	case 2:
		return "binary"
	case 8:
		return "octal"
	case 10:
		return "decimal"
	case 16:
		return "hexadecimal"
	}
	return "base " + numberBaseName(strconv.Itoa(base))
}
