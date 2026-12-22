package ast

import "fmt"

// serializeFailure is one way a serialized program fails to load. A decoder
// records it with its operands and, for the failures whose format starts with
// %s, a serializeName, and the text is built only when it is printed (#412).
type serializeFailure uint8

const (
	serializeFailureRange serializeFailure = iota
	serializeFailureUint32
	serializeFailureUint8
	serializeFailureBool
	serializeFailurePointer
	serializeFailureLength
	serializeFailureSectionLeftOver
	serializeFailureTrailing
	serializeFailureMngCounts
	serializeFailureMngFreeSlot
	serializeFailureMngLive
	serializeFailureCallStack
	serializeFailureCallFunction
	serializeFailureStringRepeat
	serializeFailureStringGid
	serializeFailureLibraryFunction
	serializeFailureEscape
	serializeFailureExpressionFunction
	serializeFailureMemorySize
	serializeFailureMemoryFit
	serializeFailureLibraries
	serializeFailureOpcodeSet
	serializeFailureOutputMode
	serializeFailureHeaderMagic
	serializeFailureHeaderFormat
	serializeFailureHeaderPointerSize
	serializeFailureHeaderLanguageVersion
	serializeFailureReference
	serializeFailureStringPoolFull
	serializeFailureSlotIndex
	serializeFailureMngGeneration
	serializeFailureHeapReference
)

func serializeFailureText(failure serializeFailure, subject serializeName, operands []interface{}) serializeFailureDescriptionText {
	if subject != serializeNameNone {
		operands = append([]interface{}{serializeNameTexts[subject]}, operands...)
	}
	return serializeFailureDescriptionText(fmt.Sprintf(serializeFailureFormats[failure], operands...))
}
