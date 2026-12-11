package opcodetable

// OpcodeDefinition is one row of OpcodeDefinitionTable.
type OpcodeDefinition struct {
	Code        int
	BuiltinName CXBuiltinName
	GoFunction  DefinitionGoFunctionText
	Inputs      DefinitionParameterTypesText
	Outputs     DefinitionParameterTypesText
	Operator    DefinitionOperatorText
}
