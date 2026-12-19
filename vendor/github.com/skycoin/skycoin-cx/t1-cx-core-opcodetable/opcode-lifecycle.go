package opcodetable

// OpcodeLifecycle is one row of OpcodeLifecycleTable.
type OpcodeLifecycle struct {
	Code                int
	BuiltinName         CXBuiltinName
	VersionAdded        int64
	VersionDeprecated   int64
	VersionReassignable int64
}

// OpcodeLifecycleLiveByName returns the live row named builtinName.
func OpcodeLifecycleLiveByName(builtinName CXBuiltinName) (OpcodeLifecycle, bool) {
	for _, row := range OpcodeLifecycleTable {
		if row.BuiltinName == builtinName && row.VersionDeprecated == 0 {
			return row, true
		}
	}
	return OpcodeLifecycle{}, false
}

// OpcodeLifecycleLiveByCode returns the live row of opcode code.
func OpcodeLifecycleLiveByCode(code int) (OpcodeLifecycle, bool) {
	for _, row := range OpcodeLifecycleTable {
		if row.Code == code && row.VersionDeprecated == 0 {
			return row, true
		}
	}
	return OpcodeLifecycle{}, false
}
