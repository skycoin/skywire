package hosttrace

// TraceSink receives the entries of a traced run in the order they end.
type TraceSink interface {
	TraceEntryWrite(entry *TraceEntry)
	TraceProgramRunWrite(run *TraceProgramRun)
}
