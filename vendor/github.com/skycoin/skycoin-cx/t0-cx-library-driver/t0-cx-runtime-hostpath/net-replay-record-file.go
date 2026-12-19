package hostpath

// NetReplayRecordFile is the replay record of the net library that a run
// writes with --net-record or reads with --net-replay or CX_NET_REPLAY.
type NetReplayRecordFile struct {
	parts pathBaseRelative
}

// NetReplayRecordFileNew validates pathText as a host path that names a file.
func NetReplayRecordFileNew(pathText string) (NetReplayRecordFile, error) {
	parts, refusal := filePathSplit(pathText)
	if refusal != nil {
		return NetReplayRecordFile{}, refusal
	}
	return NetReplayRecordFile{parts: parts}, nil
}

// Text returns the path as given.
func (recordFile NetReplayRecordFile) Text() string {
	return recordFile.parts.text()
}
