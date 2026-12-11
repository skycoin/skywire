package chain

// sectionKeyName is a key of a key and value section, of a chain spec or
// of the format section of a chain log.
type sectionKeyName string

// Keys of the chain spec section.
const (
	chainSpecKeyLanguageVersion sectionKeyName = "language_version"
	chainSpecKeyHeapInitial     sectionKeyName = "heap_initial"
	chainSpecKeyHeapMax         sectionKeyName = "heap_max"
	chainSpecKeyStackSize       sectionKeyName = "stack_size"
	chainSpecKeyStepLimit       sectionKeyName = "step_limit"
	chainSpecKeyVersion         sectionKeyName = "spec_version"
)
