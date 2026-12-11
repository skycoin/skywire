package ir

import (
	"encoding/binary"
)

// imageFileReader reads the fields of an image file in order. A read past
// the end sets imageFileReaderShort and returns zeros from then on.
type imageFileReader struct {
	imageFileReaderBytes []byte
	imageFileReaderShort bool
}

func (reader *imageFileReader) take(sizeBytes uint64) []byte {
	if reader.imageFileReaderShort || uint64(len(reader.imageFileReaderBytes)) < sizeBytes {
		reader.imageFileReaderShort = true
		return nil
	}
	taken := reader.imageFileReaderBytes[:sizeBytes:sizeBytes]
	reader.imageFileReaderBytes = reader.imageFileReaderBytes[sizeBytes:]
	return taken
}

func (reader *imageFileReader) uint16Read() uint16 {
	if bytes := reader.take(2); bytes != nil {
		return binary.LittleEndian.Uint16(bytes)
	}
	return 0
}

func (reader *imageFileReader) uint32Read() uint32 {
	if bytes := reader.take(4); bytes != nil {
		return binary.LittleEndian.Uint32(bytes)
	}
	return 0
}

func (reader *imageFileReader) uint64Read() uint64 {
	if bytes := reader.take(8); bytes != nil {
		return binary.LittleEndian.Uint64(bytes)
	}
	return 0
}

// countRead reads a count of records of recordSizeBytes bytes and returns 0,
// marking the file short, when they cannot all be in the rest of the file.
// That keeps a damaged count from allocating more than the file holds.
func (reader *imageFileReader) countRead(recordSizeBytes uint64) uint32 {
	count := reader.uint32Read()
	if uint64(count)*recordSizeBytes > uint64(len(reader.imageFileReaderBytes)) {
		reader.imageFileReaderShort = true
		return 0
	}
	return count
}

func (reader *imageFileReader) bytesRead() []byte {
	return reader.take(uint64(reader.countRead(1)))
}

func (reader *imageFileReader) slotsRead() []Slot {
	slots := make([]Slot, reader.countRead(8))
	for i := range slots {
		slots[i] = Slot{SlotOffset: reader.uint32Read(), SlotSizeBytes: reader.uint32Read()}
	}
	return slots
}

func (reader *imageFileReader) stringsRead() []ImageNameText {
	strs := make([]ImageNameText, reader.countRead(4))
	for i := range strs {
		strs[i] = ImageNameText(reader.bytesRead())
	}
	return strs
}
