package reflecttable

// Function is a function record. FunctionName is -1 for a function type.
type Function struct {
	FunctionName    int32
	FunctionInputs  []int32
	FunctionOutputs []int32
}
