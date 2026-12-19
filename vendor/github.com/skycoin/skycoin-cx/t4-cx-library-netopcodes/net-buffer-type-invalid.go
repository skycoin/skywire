package netopcodes

// netBufferTypeInvalid is the runtime error of a buffer that is not a ui8
// array.
type netBufferTypeInvalid struct{}

func (netBufferTypeInvalid) Error() string {
	return "a net buffer must be a ui8 array, such as var buffer [1024]ui8"
}
