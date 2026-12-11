package chain

// Refusal is a failure of a chain spec, state or call. A peer can send
// any of them, so they are returned, see docs/ErrorHandling.md.
type Refusal struct {
	RefusalCode            RefusalCode
	RefusalDescriptionText RefusalDescriptionText
}
