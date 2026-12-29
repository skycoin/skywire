package hostabiopcodes

// hostAbiUnprepared is the runtime error of a command in a run whose executor
// made no host ABI state.
type hostAbiUnprepared struct{}

func (hostAbiUnprepared) Error() string {
	return "this run has no host ABI"
}
