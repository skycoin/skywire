package opcodetable

// LibraryFunctionLifecycle is one row of LibraryFunctionLifecycleTable.
type LibraryFunctionLifecycle struct {
	LibraryCode         int
	FunctionCode        int
	BuiltinName         CXBuiltinName
	VersionAdded        int64
	VersionDeprecated   int64
	VersionReassignable int64
}
