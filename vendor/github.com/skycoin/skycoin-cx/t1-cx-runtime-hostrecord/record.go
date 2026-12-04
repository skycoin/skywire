// Package hostrecord is the hash chained record of a run of host commands,
// docs/Sandbox.md section 4: the record writer, the reader, the head
// signature and the text form cx record print writes. It is apart from
// hostcommand so that the opcodes and the vm, which import hostcommand, do
// not link the secp256k1 code the head signature needs.
package hostrecord

import (
	"encoding/binary"
	"io"

	"github.com/skycoin/skycoin/src/cipher"

	digest "github.com/skycoin/skycoin-cx/t0-cx-core-digest"
	hostcommand "github.com/skycoin/skycoin-cx/t0-cx-runtime-hostcommand"
)

// RecordPrefixText is a fixed text that bytes of a record start with.
type RecordPrefixText string

// RecordProfileName is the sandbox profile of a recorded run, such as
// desktop, docs/Sandbox.md section 4.
type RecordProfileName string

// RecordProviderName names a provider of a recorded run, such as host or
// memory.
type RecordProviderName string

// RecordMagic starts every record file.
const RecordMagic RecordPrefixText = "CXRECORD"

// RecordFormatVersion is the version byte that follows RecordMagic. A
// change to the encoding of a command, a result or the record takes the
// next version, and a reader refuses versions it does not know.
const RecordFormatVersion = 1

// Part markers of a record.
const (
	recordMarkerEntry = 1
	recordMarkerEnd   = 2
)

// recordHeadDomain starts the bytes the head signature signs, so it is
// never valid for anything else.
const recordHeadDomain RecordPrefixText = "cx host command record head 1\n"

// RecordHash is a BLAKE3-256 digest, cxhash.CxHashOfBytes.
type RecordHash = [digest.CxHashSize]byte

// RecordHeader describes the run a record holds, docs/Sandbox.md section 4.
type RecordHeader struct {
	RecordHeaderProgramHash   RecordHash
	RecordHeaderPolicyHash    RecordHash
	RecordHeaderProfile       RecordProfileName
	RecordHeaderProviderNames []RecordProviderName
	RecordHeaderRandomSeed    [32]byte
}

// RecordEntry is one command of a run. RecordEntryResult is set only for
// the recorded classes. RecordEntryResultHash is the hash of the result's
// encoding for every class. RecordEntryChainHash is the hash of the
// previous chain hash and this entry's encoding.
type RecordEntry struct {
	RecordEntrySequence   uint64
	RecordEntryStepCount  uint64
	RecordEntryClass      hostcommand.CommandClass
	RecordEntryCommand    hostcommand.Command
	RecordEntryResult     hostcommand.CommandResult
	RecordEntryResultHash RecordHash
	RecordEntryChainHash  RecordHash
}

// Record is a whole record. RecordHeaderHash starts the chain. The head is
// the chain hash of the last entry, or RecordHeaderHash when there is none.
type Record struct {
	RecordHeader     RecordHeader
	RecordHeaderHash RecordHash
	RecordEntries    []RecordEntry
	RecordSigned     bool
	RecordSignature  cipher.Sig
}

// RecordHead returns the hash that names the run of record.
func RecordHead(record *Record) RecordHash {
	if len(record.RecordEntries) == 0 {
		return record.RecordHeaderHash
	}
	return record.RecordEntries[len(record.RecordEntries)-1].RecordEntryChainHash
}

// RecordHeadSignedHash returns the hash a head signature signs.
func RecordHeadSignedHash(head RecordHash) cipher.SHA256 {
	signedBytes := make([]byte, 0, len(recordHeadDomain)+len(head))
	signedBytes = append(append(signedBytes, recordHeadDomain...), head[:]...)
	return cipher.SumSHA256(signedBytes)
}

// recordHeaderAppend appends the magic, the version byte and header.
func recordHeaderAppend(buffer []byte, header *RecordHeader) []byte {
	buffer = append(buffer, RecordMagic...)
	buffer = append(buffer, RecordFormatVersion)
	buffer = append(buffer, header.RecordHeaderProgramHash[:]...)
	buffer = append(buffer, header.RecordHeaderPolicyHash[:]...)
	buffer = hostcommand.CommandBytesAppend(buffer, []byte(header.RecordHeaderProfile))
	buffer = binary.AppendUvarint(buffer, uint64(len(header.RecordHeaderProviderNames)))
	for _, providerName := range header.RecordHeaderProviderNames {
		buffer = hostcommand.CommandBytesAppend(buffer, []byte(providerName))
	}
	return append(buffer, header.RecordHeaderRandomSeed[:]...)
}

// recordEntryAppend appends the encoding of entry, without its chain hash.
// resultEncoding is the encoding of its result, which a recorded class
// holds whole and the others by hash.
func recordEntryAppend(buffer []byte, entry *RecordEntry, resultEncoding []byte) []byte {
	buffer = append(buffer, recordMarkerEntry)
	buffer = binary.AppendUvarint(buffer, entry.RecordEntrySequence)
	buffer = binary.AppendUvarint(buffer, entry.RecordEntryStepCount)
	buffer = append(buffer, byte(entry.RecordEntryClass))
	buffer = hostcommand.CommandAppend(buffer, &entry.RecordEntryCommand)
	if hostcommand.CommandClassRecorded(entry.RecordEntryClass) {
		return append(buffer, resultEncoding...)
	}
	return append(buffer, entry.RecordEntryResultHash[:]...)
}

// recordEndAppend appends the end of a record: the entry count and the
// head signature when there is one.
func recordEndAppend(buffer []byte, count uint64, signed bool, signature *cipher.Sig) []byte {
	buffer = append(buffer, recordMarkerEnd)
	buffer = binary.AppendUvarint(buffer, count)
	if !signed {
		return append(buffer, 0)
	}
	return append(append(buffer, 1), signature[:]...)
}

// RecordWriter writes a record as a run issues commands. After the first
// entries have grown its buffers, an entry allocates nothing in the writer.
type RecordWriter struct {
	recordWriterOutput    io.Writer
	recordWriterBuffer    []byte
	recordWriterResult    []byte
	recordWriterChainHash RecordHash
	recordWriterSequence  uint64
	recordWriterEnded     bool
}

// RecordWriterNew writes the header to output and returns the writer of
// the entries.
func RecordWriterNew(output io.Writer, header RecordHeader) (*RecordWriter, *RecordError) {
	writer := &RecordWriter{recordWriterOutput: output, recordWriterBuffer: make([]byte, 0, 512), recordWriterResult: make([]byte, 0, 256)}
	writer.recordWriterBuffer = recordHeaderAppend(writer.recordWriterBuffer, &header)
	writer.recordWriterChainHash = digest.CxHashOfBytes(writer.recordWriterBuffer)
	writer.recordWriterBuffer = append(writer.recordWriterBuffer, writer.recordWriterChainHash[:]...)
	if problem := writer.recordWriterFlush(writer.recordWriterBuffer); problem != nil {
		return nil, problem
	}
	return writer, nil
}

// EntryWrite appends the entry of command, issued at stepCount, with class
// and result, and returns its chain hash.
func (writer *RecordWriter) EntryWrite(stepCount uint64, class hostcommand.CommandClass, command *hostcommand.Command, commandResult *hostcommand.CommandResult) (RecordHash, *RecordError) {
	if writer.recordWriterEnded {
		return RecordHash{}, recordErrorNew(hostcommand.RecordErrorCodeWriterEnded, 0, "")
	}
	if !hostcommand.CommandClassValid(class) {
		return RecordHash{}, recordErrorNew(hostcommand.RecordErrorCodeClass, 0, "class %d", class)
	}
	if _, found := hostcommand.CommandKindRowOf(command.CommandKind); !found {
		return RecordHash{}, recordErrorNew(hostcommand.RecordErrorCodeKindUnknown, 0, "kind %d", command.CommandKind)
	}
	entry := RecordEntry{RecordEntrySequence: writer.recordWriterSequence, RecordEntryStepCount: stepCount, RecordEntryClass: class, RecordEntryCommand: *command}
	writer.recordWriterResult = hostcommand.CommandResultAppend(writer.recordWriterResult[:0], commandResult)
	entry.RecordEntryResultHash = digest.CxHashOfBytes(writer.recordWriterResult)
	buffer := append(writer.recordWriterBuffer[:0], writer.recordWriterChainHash[:]...)
	buffer = recordEntryAppend(buffer, &entry, writer.recordWriterResult)
	writer.recordWriterChainHash = digest.CxHashOfBytes(buffer)
	buffer = append(buffer, writer.recordWriterChainHash[:]...)
	writer.recordWriterBuffer = buffer
	if problem := writer.recordWriterFlush(buffer[len(writer.recordWriterChainHash):]); problem != nil {
		return RecordHash{}, problem
	}
	writer.recordWriterSequence++
	return writer.recordWriterChainHash, nil
}

// End writes the end of an unsigned record and returns its head.
func (writer *RecordWriter) End() (RecordHash, *RecordError) {
	return writer.recordWriterEnd(false, cipher.Sig{})
}

// EndSigned writes the end of a record with its head signed by secretKey
// and returns the head.
func (writer *RecordWriter) EndSigned(secretKey cipher.SecKey) (RecordHash, *RecordError) {
	signature, err := cipher.SignHash(RecordHeadSignedHash(writer.recordWriterChainHash), secretKey)
	if err != nil {
		return RecordHash{}, recordErrorNew(hostcommand.RecordErrorCodeSignature, 0, "the head does not sign: %v", err)
	}
	return writer.recordWriterEnd(true, signature)
}

// recordWriterEnd writes the end of the record once.
func (writer *RecordWriter) recordWriterEnd(signed bool, signature cipher.Sig) (RecordHash, *RecordError) {
	if writer.recordWriterEnded {
		return RecordHash{}, recordErrorNew(hostcommand.RecordErrorCodeWriterEnded, 0, "")
	}
	writer.recordWriterEnded = true
	writer.recordWriterBuffer = recordEndAppend(writer.recordWriterBuffer[:0], writer.recordWriterSequence, signed, &signature)
	if problem := writer.recordWriterFlush(writer.recordWriterBuffer); problem != nil {
		return RecordHash{}, problem
	}
	return writer.recordWriterChainHash, nil
}

// recordWriterFlush writes content to the output.
func (writer *RecordWriter) recordWriterFlush(content []byte) *RecordError {
	if _, err := writer.recordWriterOutput.Write(content); err != nil {
		return recordErrorNew(hostcommand.RecordErrorCodeOutput, 0, "%v", err)
	}
	return nil
}

// RecordRead reads a record from content and checks its form and its hash
// chain, so a changed byte anywhere is refused. It does not check the
// signature, which RecordVerify does. Commands and results point into
// content.
func RecordRead(content []byte) (*Record, *RecordError) {
	record := &Record{}
	position, problem := recordHeaderDecode(content, &record.RecordHeader)
	if problem != nil {
		return nil, problem
	}
	record.RecordHeaderHash = digest.CxHashOfBytes(content[:position])
	if problem := recordHashCheck(content, position, record.RecordHeaderHash); problem != nil {
		return nil, problem
	}
	chainStart := position
	position += digest.CxHashSize
	for {
		if position >= len(content) {
			return nil, recordErrorNew(hostcommand.RecordErrorCodeTruncated, position, "no end part")
		}
		switch content[position] {
		case recordMarkerEntry:
		case recordMarkerEnd:
			return recordEndDecode(content, position, record)
		default:
			return nil, recordErrorNew(hostcommand.RecordErrorCodeMarker, position, "marker %d", content[position])
		}
		var entry RecordEntry
		entryEnd, problem := recordEntryDecode(content, position, &entry, uint64(len(record.RecordEntries)))
		if problem != nil {
			return nil, problem
		}
		entry.RecordEntryChainHash = digest.CxHashOfBytes(content[chainStart:entryEnd])
		if problem := recordHashCheck(content, entryEnd, entry.RecordEntryChainHash); problem != nil {
			return nil, problem
		}
		record.RecordEntries = append(record.RecordEntries, entry)
		chainStart = entryEnd
		position = entryEnd + digest.CxHashSize
	}
}

// recordHashCheck refuses content whose hash at position is not want.
func recordHashCheck(content []byte, position int, want RecordHash) *RecordError {
	if len(content)-position < digest.CxHashSize {
		return recordErrorNew(hostcommand.RecordErrorCodeTruncated, position, "a chain hash")
	}
	if RecordHash(content[position:position+digest.CxHashSize]) != want {
		return recordErrorNew(hostcommand.RecordErrorCodeChainHash, position, "the record says %x, its content gives %x", content[position:position+digest.CxHashSize], want)
	}
	return nil
}

// recordHeaderDecode reads what recordHeaderAppend wrote.
func recordHeaderDecode(content []byte, header *RecordHeader) (int, *RecordError) {
	if len(content) < len(RecordMagic)+1 || RecordPrefixText(content[:len(RecordMagic)]) != RecordMagic {
		return 0, recordErrorNew(hostcommand.RecordErrorCodeMagic, 0, "")
	}
	position := len(RecordMagic)
	if content[position] != RecordFormatVersion {
		return 0, recordErrorNew(hostcommand.RecordErrorCodeVersion, position, "version %d, this cx reads %d", content[position], RecordFormatVersion)
	}
	position++
	for _, hash := range []*RecordHash{&header.RecordHeaderProgramHash, &header.RecordHeaderPolicyHash} {
		if len(content)-position < len(hash) {
			return 0, recordErrorNew(hostcommand.RecordErrorCodeTruncated, position, "the header")
		}
		position += copy(hash[:], content[position:])
	}
	profile, used, code := hostcommand.CommandBytesDecode(content[position:])
	if code != hostcommand.RecordErrorCodeNone {
		return 0, recordErrorNew(code, position, "the profile")
	}
	header.RecordHeaderProfile = RecordProfileName(profile)
	position += used
	count, used, code := hostcommand.CommandUvarintDecode(content[position:])
	if code != hostcommand.RecordErrorCodeNone {
		return 0, recordErrorNew(code, position, "the provider count")
	}
	position += used
	if count > uint64(len(content)-position) {
		return 0, recordErrorNew(hostcommand.RecordErrorCodeTruncated, position, "%d provider names", count)
	}
	for index := uint64(0); index < count; index++ {
		providerName, used, code := hostcommand.CommandBytesDecode(content[position:])
		if code != hostcommand.RecordErrorCodeNone {
			return 0, recordErrorNew(code, position, "provider name %d", index)
		}
		header.RecordHeaderProviderNames = append(header.RecordHeaderProviderNames, RecordProviderName(providerName))
		position += used
	}
	if len(content)-position < len(header.RecordHeaderRandomSeed) {
		return 0, recordErrorNew(hostcommand.RecordErrorCodeTruncated, position, "the random seed")
	}
	position += copy(header.RecordHeaderRandomSeed[:], content[position:])
	return position, nil
}

// recordEntryDecode reads what recordEntryAppend wrote, refusing an entry
// whose sequence is not sequence. It returns the end of the entry.
func recordEntryDecode(content []byte, start int, entry *RecordEntry, sequence uint64) (int, *RecordError) {
	position := start + 1
	var used int
	var code hostcommand.RecordErrorCode
	entry.RecordEntrySequence, used, code = hostcommand.CommandUvarintDecode(content[position:])
	if code != hostcommand.RecordErrorCodeNone {
		return 0, recordErrorNew(code, position, "the sequence")
	}
	if entry.RecordEntrySequence != sequence {
		return 0, recordErrorNew(hostcommand.RecordErrorCodeSequence, position, "entry %d says %d", sequence, entry.RecordEntrySequence)
	}
	position += used
	entry.RecordEntryStepCount, used, code = hostcommand.CommandUvarintDecode(content[position:])
	if code != hostcommand.RecordErrorCodeNone {
		return 0, recordErrorNew(code, position, "the step count")
	}
	position += used
	if position >= len(content) {
		return 0, recordErrorNew(hostcommand.RecordErrorCodeTruncated, position, "the class")
	}
	entry.RecordEntryClass = hostcommand.CommandClass(content[position])
	if !hostcommand.CommandClassValid(entry.RecordEntryClass) {
		return 0, recordErrorNew(hostcommand.RecordErrorCodeClass, position, "class %d", content[position])
	}
	position++
	used, code = hostcommand.CommandDecode(content[position:], &entry.RecordEntryCommand)
	if code != hostcommand.RecordErrorCodeNone {
		return 0, recordErrorNew(code, position, "the command")
	}
	position += used
	if hostcommand.CommandClassRecorded(entry.RecordEntryClass) {
		used, code = hostcommand.CommandResultDecode(content[position:], &entry.RecordEntryResult)
		if code != hostcommand.RecordErrorCodeNone {
			return 0, recordErrorNew(code, position, "the result")
		}
		entry.RecordEntryResultHash = digest.CxHashOfBytes(content[position : position+used])
		return position + used, nil
	}
	if len(content)-position < digest.CxHashSize {
		return 0, recordErrorNew(hostcommand.RecordErrorCodeTruncated, position, "the result hash")
	}
	position += copy(entry.RecordEntryResultHash[:], content[position:])
	return position, nil
}

// recordEndDecode reads the end part at position into record and refuses
// anything after it.
func recordEndDecode(content []byte, position int, record *Record) (*Record, *RecordError) {
	position++
	count, used, code := hostcommand.CommandUvarintDecode(content[position:])
	if code != hostcommand.RecordErrorCodeNone {
		return nil, recordErrorNew(code, position, "the entry count")
	}
	if count != uint64(len(record.RecordEntries)) {
		return nil, recordErrorNew(hostcommand.RecordErrorCodeEnd, position, "it counts %d entries, the record holds %d", count, len(record.RecordEntries))
	}
	position += used
	if position >= len(content) {
		return nil, recordErrorNew(hostcommand.RecordErrorCodeTruncated, position, "the signature flag")
	}
	switch content[position] {
	case 0:
		position++
	case 1:
		position++
		if len(content)-position < len(record.RecordSignature) {
			return nil, recordErrorNew(hostcommand.RecordErrorCodeTruncated, position, "the signature")
		}
		record.RecordSigned = true
		position += copy(record.RecordSignature[:], content[position:])
	default:
		return nil, recordErrorNew(hostcommand.RecordErrorCodeEnd, position, "signature flag %d", content[position])
	}
	if position != len(content) {
		return nil, recordErrorNew(hostcommand.RecordErrorCodeTrailingBytes, position, "%d bytes", len(content)-position)
	}
	return record, nil
}

// RecordBytes returns the encoding of record as RecordWriter writes it,
// with the chain recomputed from its header and entries.
func RecordBytes(record *Record) ([]byte, RecordHash) {
	buffer := recordHeaderAppend(nil, &record.RecordHeader)
	chainHash := digest.CxHashOfBytes(buffer)
	buffer = append(buffer, chainHash[:]...)
	var resultEncoding []byte
	for index := range record.RecordEntries {
		entry := &record.RecordEntries[index]
		resultEncoding = hostcommand.CommandResultAppend(resultEncoding[:0], &entry.RecordEntryResult)
		start := len(buffer) - digest.CxHashSize
		buffer = recordEntryAppend(buffer, entry, resultEncoding)
		chainHash = digest.CxHashOfBytes(buffer[start:])
		buffer = append(buffer, chainHash[:]...)
	}
	buffer = recordEndAppend(buffer, uint64(len(record.RecordEntries)), record.RecordSigned, &record.RecordSignature)
	return buffer, chainHash
}

// RecordVerify checks record: the entries are in sequence, every chain
// hash and recorded result hash is the one its content gives, and a signed
// head verifies. With a zero publicKey any signer is accepted, and
// RecordSigner says who it is. An unsigned record passes only with a zero
// publicKey.
func RecordVerify(record *Record, publicKey cipher.PubKey) *RecordError {
	var resultEncoding []byte
	buffer := recordHeaderAppend(nil, &record.RecordHeader)
	if chainHash := digest.CxHashOfBytes(buffer); chainHash != record.RecordHeaderHash {
		return recordErrorNew(hostcommand.RecordErrorCodeChainHash, 0, "the header hash is %x, the header gives %x", record.RecordHeaderHash, chainHash)
	}
	chainHash := record.RecordHeaderHash
	for index := range record.RecordEntries {
		entry := &record.RecordEntries[index]
		if entry.RecordEntrySequence != uint64(index) {
			return recordErrorNew(hostcommand.RecordErrorCodeSequence, 0, "entry %d says %d", index, entry.RecordEntrySequence)
		}
		if !hostcommand.CommandClassValid(entry.RecordEntryClass) {
			return recordErrorNew(hostcommand.RecordErrorCodeClass, 0, "entry %d has class %d", index, entry.RecordEntryClass)
		}
		if hostcommand.CommandClassRecorded(entry.RecordEntryClass) {
			resultEncoding = hostcommand.CommandResultAppend(resultEncoding[:0], &entry.RecordEntryResult)
			if digest.CxHashOfBytes(resultEncoding) != entry.RecordEntryResultHash {
				return recordErrorNew(hostcommand.RecordErrorCodeChainHash, 0, "entry %d: the result hash is not the hash of its result", index)
			}
		}
		buffer = recordEntryAppend(append(buffer[:0], chainHash[:]...), entry, resultEncoding)
		chainHash = digest.CxHashOfBytes(buffer)
		if chainHash != entry.RecordEntryChainHash {
			return recordErrorNew(hostcommand.RecordErrorCodeChainHash, 0, "entry %d says %x, its content gives %x", index, entry.RecordEntryChainHash, chainHash)
		}
	}
	if !record.RecordSigned {
		if publicKey != (cipher.PubKey{}) {
			return recordErrorNew(hostcommand.RecordErrorCodeSignature, 0, "the record is not signed")
		}
		return nil
	}
	signedHash := RecordHeadSignedHash(chainHash)
	if publicKey == (cipher.PubKey{}) {
		if _, err := cipher.PubKeyFromSig(record.RecordSignature, signedHash); err != nil {
			return recordErrorNew(hostcommand.RecordErrorCodeSignature, 0, "%v", err)
		}
		return nil
	}
	if err := cipher.VerifyPubKeySignedHash(publicKey, record.RecordSignature, signedHash); err != nil {
		return recordErrorNew(hostcommand.RecordErrorCodeSignature, 0, "%v", err)
	}
	return nil
}

// RecordSigner returns the public key that signed the head of record.
func RecordSigner(record *Record) (cipher.PubKey, *RecordError) {
	if !record.RecordSigned {
		return cipher.PubKey{}, recordErrorNew(hostcommand.RecordErrorCodeSignature, 0, "the record is not signed")
	}
	publicKey, err := cipher.PubKeyFromSig(record.RecordSignature, RecordHeadSignedHash(RecordHead(record)))
	if err != nil {
		return cipher.PubKey{}, recordErrorNew(hostcommand.RecordErrorCodeSignature, 0, "%v", err)
	}
	return publicKey, nil
}
