package llvm

// addressProducer is an OpcodeAddressIndexStatic of a region, or an
// OpcodeAddressIndex of a slot that one wrote, with the largest offset into
// the region its slot can hold.
type addressProducer struct {
	addressProducerRegion    addressRegion
	addressProducerOffsetMax uint64
}
