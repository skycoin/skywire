package netopcodes

// netBufferTypeInvalid is the runtime error of a buffer that is neither a ui8
// array nor a []ui8 slice.
type netBufferTypeInvalid struct{}

func (netBufferTypeInvalid) Error() string {
	return "a net buffer must be a ui8 array, such as var buffer [1024]ui8, or a []ui8"
}
