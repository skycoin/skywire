package hostabiopcodes

// hostAbiBytesTypeInvalid is the runtime error of bytes that are not a ui8
// array or a []ui8 slice.
type hostAbiBytesTypeInvalid struct{}

func (hostAbiBytesTypeInvalid) Error() string {
	return "a host ABI command takes its bytes as a ui8 array or a []ui8 slice"
}
