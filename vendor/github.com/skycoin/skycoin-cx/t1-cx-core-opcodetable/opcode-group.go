package opcodetable

// OpcodeGroup is the package that holds the handler of an opcode. It decides
// the build tags the opcode is linked under, see OpcodeLinked.
type OpcodeGroup uint8

// Opcode groups. OpcodeGroupNone is a number without a definition row.
const (
	OpcodeGroupNone OpcodeGroup = iota
	// OpcodeGroupCore is t4-cx-runtime-opcodes and t4-cx-runtime-printer, and the rows
	// without a handler.
	OpcodeGroupCore
	// OpcodeGroupOsCore is t4-cx-library-osopcodes, left out by the nocxos tag.
	OpcodeGroupOsCore
	// OpcodeGroupRegexp is t4-cx-library-regexp, left out by the noregexp tag.
	OpcodeGroupRegexp
	// OpcodeGroupCxfx is t5-cx-library-graphics, linked only with the cxfx tag.
	OpcodeGroupCxfx
	// OpcodeGroupCipher is the cipher library in t4-cx-library-cipher, left out by the
	// nocipher tag.
	OpcodeGroupCipher
	// OpcodeGroupNet is the net library in t4-cx-library-netopcodes, in every build of cx and
	// in the cores built with cxcorelibrarynet.
	OpcodeGroupNet
	// OpcodeGroupFile is the file library in t5-cx-library-fileopcodes, left out by the nocxos
	// tag.
	OpcodeGroupFile
	// OpcodeGroupTerminal is the terminal library in t4-cx-library-terminalopcodes, in
	// every build and every core.
	OpcodeGroupTerminal
	// OpcodeGroupReflect is the reflect library in t4-cx-library-reflectopcodes, in
	// every build and every core (decision D150).
	OpcodeGroupReflect
	// OpcodeGroupSerialize is the serialize library in t4-cx-library-serializeopcodes, in
	// every build and every core (decision D150).
	OpcodeGroupSerialize
	// OpcodeGroupMeta is the meta library in t4-cx-library-metaopcodes, in every
	// build and every core (decision D151).
	OpcodeGroupMeta
	// OpcodeGroupCxir is the cxir library in t4-cx-library-cxiropcodes, in every
	// build and every core (decision D153).
	OpcodeGroupCxir
	// OpcodeGroupCompiler is the compiler library in t4-cx-library-compileropcodes,
	// in every build of cx and in no core, as it drives the Go compiler (decision D152).
	OpcodeGroupCompiler
	// OpcodeGroupOsproc is the osproc library, whose handlers share
	// t5-cx-library-fileopcodes with the file library and which the nocxos tag
	// leaves out (decisions D119 and D170).
	OpcodeGroupOsproc
	// OpcodeGroupHostAbi is the host ABI in t4-cx-library-hostabiopcodes, in every
	// build and every core. The file commands are in OpcodeGroupFile.
	OpcodeGroupHostAbi
	OpcodeGroupCount
)
