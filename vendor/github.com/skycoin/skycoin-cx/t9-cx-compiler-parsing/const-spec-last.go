package parsing

// constSpecLast is the type and the value of the last spec of a const group
// with a value, which a spec of names alone repeats, as in Go
// (https://go.dev/ref/spec#Constant_declarations).
type constSpecLast struct {
	constSpecLastType  string
	constSpecLastValue []constToken
	constSpecLastSet   bool
}
