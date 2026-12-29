package cipherstate

// HashStateInvalid is the runtime error of a handle out of range or naming
// a released or never created state. Its text is what the vm prints too.
type HashStateInvalid struct{}

func (HashStateInvalid) Error() string {
	return "cipher hash state is out of range, released or never created"
}
