package ast

// RuntimeHostMissing is the runtime error of an opcode that needs the host in
// a run whose executor gave it none.
type RuntimeHostMissing struct{}

func (RuntimeHostMissing) Error() string {
	return "this run has no host ABI"
}
