package ast

// CompileErrorCode names the message format of a compile error. The codes
// take the compiler block of docs/ErrorHandling.md, and the printer package
// holds the format of each one in a table indexed by the code.
type CompileErrorCode int32

const (
	CompileErrorCodeNil CompileErrorCode = 7000 + iota
	// CompileErrorCodeText prints its operand, the text of a Go error
	// or a lexer message, which has no code of its own.
	CompileErrorCodeText
	CompileErrorCodeAssignOutputlessOperator
	CompileErrorCodeAssignSymbolType
	CompileErrorCodeAssignValueType
	CompileErrorCodeBuiltinPackageNotImported
	CompileErrorCodeFunctionInputType
	CompileErrorCodeFunctionMissing
	CompileErrorCodeFunctionReceiverType
	// CompileErrorCodeRedeclaredBlock is a package level name declared twice.
	// Its operands are the name and the file, line and column of the first
	// declaration.
	CompileErrorCodeRedeclaredBlock
	CompileErrorCodeFunctionReturnCount
	CompileErrorCodeIdentifierMissing
	CompileErrorCodeIndexType
	CompileErrorCodeInputTypesNotEqual
	CompileErrorCodeInvalidExpression
	CompileErrorCodeInvalidIndexing
	CompileErrorCodeInvalidIndirection
	CompileErrorCodeLoopConditionNoValue
	CompileErrorCodeNoFields
	CompileErrorCodeNoPackageDefined
	CompileErrorCodeOpcodeRenamed
	CompileErrorCodeOpcodeRenamedImport
	CompileErrorCodeOperatorArgumentTypes
	CompileErrorCodeOperatorInputCount
	CompileErrorCodeOperatorOutputCount
	CompileErrorCodePackageIdentifierMissing
	CompileErrorCodePointerOrderingOperator
	CompileErrorCodePrimitiveFieldAccess
	CompileErrorCodeRedeclared
	CompileErrorCodeStrArithmeticOperator
	CompileErrorCodeStrConcatenation
	CompileErrorCodeStrEqualityOperator
	CompileErrorCodeStrOrderingOperator
	CompileErrorCodeStructFieldDuplicate
	CompileErrorCodeStructFieldMultiplyDefined
	CompileErrorCodeStructLiteralFieldType
	CompileErrorCodeMethodMissing
	CompileErrorCodeDeclarationTooLarge
	CompileErrorCodeStructRecursive
	CompileErrorCodeLoopJumpOutsideLoop
	CompileErrorCodeSliceArgumentType
	CompileErrorCodeGotoLabelMissing
	CompileErrorCodeSliceElementType
	CompileErrorCodeCallResultCall
	CompileErrorCodeMethodResultMissing
	CompileErrorCodeAssignmentCount
	CompileErrorCodeArrayLiteralLength
	CompileErrorCodeStructLiteralFieldRepeated
	CompileErrorCodeImportGuiBuildMissing
	CompileErrorCodeLiteralElementType
	CompileErrorCodeStructLiteralFieldNames
	CompileErrorCodeSliceLiteralElementType
	// CompileErrorCodeSyntax is a syntax error, its operand the text of
	// CompileErrorSyntaxText.
	CompileErrorCodeSyntax
	CompileErrorCodeDereferenceNonPointer
	// CompileErrorCodeMethodRedeclared has the operands of
	// CompileErrorCodeRedeclaredBlock.
	CompileErrorCodeMethodRedeclared
	// CompileErrorCodeImportFailed is an import of a package that cannot be
	// loaded. Its operands are the import path and the reason.
	CompileErrorCodeImportFailed
	// CompileErrorCodeMethodReceiversMultiple is a method with more than one
	// receiver, at the second.
	CompileErrorCodeMethodReceiversMultiple
	// CompileErrorCodeMethodPointerValue is a pointer method called on a value
	// that is not addressable, such as T{}.p(). Its operands are the method and
	// the type.
	CompileErrorCodeMethodPointerValue
	// CompileErrorCodeArrayLiteralElementType is an array literal element of
	// the wrong type, at the element. Its operands are the two types.
	CompileErrorCodeArrayLiteralElementType
	// CompileErrorCodeReturnValueType is a value of the wrong type returned as
	// the unnamed result of func f() T. Its operands are the two types.
	CompileErrorCodeReturnValueType
	// CompileErrorCodeGlobalTypeUnknown is a global declared without a type
	// whose value has no type it can take. Its operand is the global.
	CompileErrorCodeGlobalTypeUnknown
	// CompileErrorCodeInitializationCycle is a global whose initializer refers
	// to itself through other globals or functions. Its operands are the
	// global and the chain of references.
	CompileErrorCodeInitializationCycle
	// CompileErrorCodeFunctionResultMissing is a call of a function with no
	// results used as a value. Its operand is the function.
	CompileErrorCodeFunctionResultMissing
	// CompileErrorCodeMultipleValueSingle is a call of a function with more
	// than one result used as one value. Its operands are the function and
	// its result list.
	CompileErrorCodeMultipleValueSingle
	// CompileErrorCodeShortDeclarationNoNew is a := that declares no new
	// variable.
	CompileErrorCodeShortDeclarationNoNew
	// CompileErrorCodeGlobalUndeclared is a use of a global the function does
	// not declare (#486). Its operands are the function and the global twice.
	CompileErrorCodeGlobalUndeclared
	// CompileErrorCodeGlobalDeclaredUnused is a declared global the function
	// does not use. Its operands are the global and the function.
	CompileErrorCodeGlobalDeclaredUnused
	// CompileErrorCodeGlobalDeclarationPlacement is a global statement that
	// is not one of the first statements of a function body.
	CompileErrorCodeGlobalDeclarationPlacement
	// CompileErrorCodeGlobalDeclarationMissing is a name of a global statement
	// that is no global. Its operands are the name and the package.
	CompileErrorCodeGlobalDeclarationMissing
	// CompileErrorCodeGlobalDeclarationPackageMissing is a declared pkg.name
	// of a package not imported. Its operands are the package and the name.
	CompileErrorCodeGlobalDeclarationPackageMissing
	// CompileErrorCodeGlobalDeclarationRepeated is a global a function
	// declares twice. Its operand is the global.
	CompileErrorCodeGlobalDeclarationRepeated
	// CompileErrorCodeShadowGlobal to CompileErrorCodeShadowVariable are a name
	// that shadows another, with the position of the other as operands 2 to 4.
	CompileErrorCodeShadowGlobal
	CompileErrorCodeShadowImport
	CompileErrorCodeShadowFunction
	CompileErrorCodeShadowType
	CompileErrorCodeShadowVariable
	// CompileErrorCodeImportMasking is a name that has the name an import into
	// scope brings in, with the position of that import as operands 2 to 4.
	// CompileErrorCodeImportMaskingWarning is the same inside a function
	// under //cx:masking warning, a warning that does not fail the build.
	CompileErrorCodeImportMasking
	CompileErrorCodeImportMaskingWarning
	// CompileErrorCodeImportFormInvalid is an import into scope the compiler
	// does not accept. Its operand says why.
	CompileErrorCodeImportFormInvalid
	// CompileErrorCodeImportNameUnknown is a name an import lists that is not
	// a global, function or type of the package. Its operands are the name and
	// the package.
	CompileErrorCodeImportNameUnknown
	// CompileErrorCodeFunctionReferenceInput is an argument that does not name
	// a function where an opcode takes a function reference, such as the
	// callback of glfw.SetKeyboardCallback. Its operands are the opcode, the
	// argument number and the type that was provided.
	CompileErrorCodeFunctionReferenceInput
	// CompileErrorCodeMethodReceiverType is a method receiver that is not a
	// struct or a pointer to one, at the receiver. Its operand is the type.
	CompileErrorCodeMethodReceiverType
	// CompileErrorCodeAffordanceInvalid is an aff literal the compiler does not
	// accept, at its clause. Its operand says why.
	CompileErrorCodeAffordanceInvalid
	// CompileErrorCodeEnd is one past the last code.
	CompileErrorCodeEnd
)

// CompileErrorCodeWarning reports whether code is a warning, which prints
// but does not fail the build.
func CompileErrorCodeWarning(code CompileErrorCode) bool {
	return code == CompileErrorCodeImportMaskingWarning
}
