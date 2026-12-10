package astbuild

import (
	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
	objmodel "github.com/skycoin/skycoin-cx/t1-cx-core-objmodel"
	"github.com/skycoin/skycoin-cx/t1-cx-core-opcodetable"
	stringpool "github.com/skycoin/skycoin-cx/t2-cx-core-stringpool"
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
)

func globalInitializerResolve(prgrm *ast.CXProgram, initializer []ast.CXExpression, glblIdx ast.CXTypeSignatureIndex) {
	start := len(prgrm.SysInitExpressions)
	glbl := prgrm.CXTypeSignatureFromArrayGet(glblIdx)
	defer prgrm.CXProgramGlobalInitializerAdd(prgrm.CurrentPackage, glbl.NameGid, start)
	initializerExpressionIdx := initializer[len(initializer)-1].Index
	initializerExpressionOperator := prgrm.CxIrState.CxIrStateFunctionGetOrNil(prgrm.CXAtomicOps[initializerExpressionIdx].Callee)
	// then we just re-assign offsets
	if initializerExpressionOperator == nil {
		// then it's a literal
		typeSigIdx := prgrm.CXAtomicOps[initializerExpressionIdx].OutputsGet(prgrm)[0]
		prgrm.CXAtomicOps[initializerExpressionIdx].InputAdd(prgrm, typeSigIdx)
		prgrm.CXAtomicOps[initializerExpressionIdx].Outputs = nil

		prgrm.CXAtomicOps[initializerExpressionIdx].OutputAdd(prgrm, glblIdx)
		opIdx := prgrm.NativeFunctionInArrayAdd(ast.NativeFunctionOf(prgrm, opcodetable.OpIdentity))
		prgrm.CXAtomicOps[initializerExpressionIdx].Callee = opIdx

		//add intialization statements, to array
		prgrm.SysInitExpressions = append(prgrm.SysInitExpressions, initializer...)
	} else {
		// then it's an expression
		if initializer[len(initializer)-1].TypeStructLiteral() {
			// OBJMODEL: state.CXStructMng.CXStructAlloc(), phase 4 #336.
			// Now a heap literal, site S1211.
			outputStruct := &ast.CXStruct{}
			outputStruct.FieldTypeSignatureAdd(prgrm, glblIdx)
			// OBJMODEL: state.CXAtomicOperatorMng.CXAtomicOperatorAlloc(), phase 4 #341.
			// Now a heap literal, site S1212 S1213.
			index := prgrm.CXAtomicOpAdd(&ast.CXAtomicOperator{Outputs: outputStruct})
			initializer = StructLiteralAssignment(prgrm,
				// OBJMODEL: state.CXExpressionMng (manager storage) or []CXExpressionGid, phase 4 #346.
				// Now a slice of objects, site S1214.
				[]ast.CXExpression{
					{
						Index: index,
						Type:  ast.CXOperationTypeAtomicOperator,
					},
				},
				initializer,
			)
		} else {
			prgrm.CXAtomicOps[initializerExpressionIdx].Outputs = nil
			prgrm.CXAtomicOps[initializerExpressionIdx].OutputAdd(prgrm, glblIdx)
		}

		//add intialization statements, to array
		prgrm.SysInitExpressions = append(prgrm.SysInitExpressions, initializer...)
	}
}

// GlobalInPackageDeclare creates a global variable in a specified package
//
// If `doesInitialize` is true, then `initializer` is used to initialize the
// new variable.
//
// Input arguments description:
//
//	prgrm - a CXProgram that contains all the data and arrays of the program.
//	pkg - the package where the global will belong.
//	declarator - contains the name of the global var.
//	declaration_specifiers - contains the type build of the global.
//	initializer - if doesInitialize is true then this contains the initial
//				  value of the global.
//	doesInitialize - true if global is initialized or given a value.
func GlobalInPackageDeclare(prgrm *ast.CXProgram, pkg *ast.CXPackage,
	declarator *ast.CXArgument, declaration_specifiers *ast.CXArgument,
	initializer []ast.CXExpression, doesInitialize bool) {
	if pkg == nil {
		var err error
		pkg, err = prgrm.CurrentPackageGet()
		if err != nil {
			CompileErrorStatementFailureAdd(prgrm, err)
			return
		}
	}
	declaration_specifiers.Package = ast.CXPackageIndex(pkg.Index)

	totalSizeBytes := declaration_specifiers.SizeBytes
	for _, decl := range declaration_specifiers.DeclarationSpecifiers {
		switch decl {
		case opcodetable.DeclarationPointer, opcodetable.DeclarationSlice:
			totalSizeBytes = valuetypes.PointerSizeBytes
		case opcodetable.DeclarationArray:
			totalSizeBytes = declaration_specifiers.ArraySize()
		}
	}
	if sizeBytes, fits := declarationArgSize(declaration_specifiers); !fits || !declarationSizeSumFits(prgrm.Data.StartsAt+prgrm.Data.SizeBytes, sizeBytes) {
		prgrm.CXProgramCompileErrorAddDebug(ast.CompileErrorCodeDeclarationTooLarge, declarator.ArgDetails, ast.CompileErrorOperands{int64(declarator.NameGid)})
		totalSizeBytes = 0
	}

	// GlobalsParse passes the argument the global already names as declarator.
	declaratorTaken := false
	if _, err := pkg.GlobalGet(prgrm, declarator.NameGid); err != nil {
		globalPlaceholderAdd(prgrm, pkg, declarator)
	}
	// Treat the name a bit different whether it's defined already or not.
	if glbl, err := pkg.GlobalGet(prgrm, declarator.NameGid); err == nil {
		// then it was only added a reference to the symbol

		// if offset is not valid, assign new offset
		// The offset and pass-by of the new data, zero when the offset is valid.
		var glblArgOffset valuetypes.Pointer
		var glblArgPassBy int
		if !glbl.Offset.Valid() {
			var glblArg *ast.CXArgument
			if declaration_specifiers.SliceTyped() { // TODO:PTR move branch in WritePrimary
				glblArg = PrimaryWrite(prgrm, declaration_specifiers.Type,
					make([]byte, valuetypes.PointerSizeBytes), true)
			} else {
				glblArg = PrimaryWrite(prgrm, declaration_specifiers.Type,
					make([]byte, totalSizeBytes), true)
			}
			glblArgOffset = glblArg.Offset
			glblArgPassBy = glblArg.PassBy
			prgrm.CXArgBuilderRelease(glblArg)
		}

		if ast.CXArgumentTypeAtomic(declaration_specifiers) {
			glbl.Type = ast.TypeAtomic
			glbl.Meta = int(declaration_specifiers.Type)
			if !glbl.Offset.Valid() {
				glbl.Offset = glblArgOffset
			}

			glbl.PassBy = declaration_specifiers.PassBy
		} else if ast.CXArgumentTypePointerAtomic(declaration_specifiers) {
			glbl.Type = ast.TypePointerAtomic
			glbl.Meta = int(declaration_specifiers.Type)
			if !glbl.Offset.Valid() {
				glbl.Offset = glblArgOffset
			}

			glbl.PassBy = declaration_specifiers.PassBy
		} else if ast.CXArgumentTypeArrayAtomic(declaration_specifiers) {
			glbl.Type = ast.TypeArrayAtomic

			arrayGid := prgrm.CxIrState.CXTypeSignatureArrayMng.CXTypeSignatureArrayAlloc()
			typeSignatureForArray := prgrm.CxIrState.CXTypeSignatureArrayMng.CXTypeSignatureArrayGet(arrayGid)
			typeSignatureForArray.Meta = int(declaration_specifiers.Type)
			typeSignatureForArray.Lengths = declaration_specifiers.Lengths
			typeSignatureForArray.Indexes = declaration_specifiers.Indexes

			glbl.Meta = int(objmodel.GidIndex(int64(arrayGid)))

			glbl.PassBy = declaration_specifiers.PassBy

			if !glbl.Offset.Valid() {
				glbl.Offset = glblArgOffset
			}
		} else if ast.CXArgumentTypePointerArrayAtomic(declaration_specifiers) {
			glbl.Type = ast.TypePointerArrayAtomic

			arrayGid := prgrm.CxIrState.CXTypeSignatureArrayMng.CXTypeSignatureArrayAlloc()
			typeSignatureForArray := prgrm.CxIrState.CXTypeSignatureArrayMng.CXTypeSignatureArrayGet(arrayGid)
			typeSignatureForArray.Meta = int(declaration_specifiers.Type)
			typeSignatureForArray.Lengths = declaration_specifiers.Lengths
			typeSignatureForArray.Indexes = declaration_specifiers.Indexes
			glbl.Meta = int(objmodel.GidIndex(int64(arrayGid)))
			glbl.PassBy = declaration_specifiers.PassBy

			if !glbl.Offset.Valid() {
				glbl.Offset = glblArgOffset
			}
		} else if ast.CXArgumentTypeSliceAtomic(declaration_specifiers) {
			// If slice atomic type, i.e. []i32, []f64, etc.

			glbl.Type = ast.TypeSliceAtomic

			arrayGid := prgrm.CxIrState.CXTypeSignatureArrayMng.CXTypeSignatureArrayAlloc()
			typeSignatureForArray := prgrm.CxIrState.CXTypeSignatureArrayMng.CXTypeSignatureArrayGet(arrayGid)
			typeSignatureForArray.Meta = int(declaration_specifiers.Type)
			typeSignatureForArray.Lengths = declaration_specifiers.Lengths
			typeSignatureForArray.Indexes = declaration_specifiers.Indexes
			glbl.Meta = int(objmodel.GidIndex(int64(arrayGid)))
			glbl.PassBy = declaration_specifiers.PassBy

			if !glbl.Offset.Valid() {
				glbl.Offset = glblArgOffset
			}
		} else if ast.CXArgumentTypePointerSliceAtomic(declaration_specifiers) {
			// If pointer slice atomic type, i.e. *[]i32, *[]f64, etc.

			glbl.Type = ast.TypePointerSliceAtomic

			arrayGid := prgrm.CxIrState.CXTypeSignatureArrayMng.CXTypeSignatureArrayAlloc()
			typeSignatureForArray := prgrm.CxIrState.CXTypeSignatureArrayMng.CXTypeSignatureArrayGet(arrayGid)
			typeSignatureForArray.Meta = int(declaration_specifiers.Type)
			typeSignatureForArray.Lengths = declaration_specifiers.Lengths
			typeSignatureForArray.Indexes = declaration_specifiers.Indexes
			glbl.Meta = int(objmodel.GidIndex(int64(arrayGid)))
			glbl.PassBy = declaration_specifiers.PassBy

			if !glbl.Offset.Valid() {
				glbl.Offset = glblArgOffset
			}
		} else {
			// its a cxargument_deprecate type
			var glblIdx int
			var glblCXArg *ast.CXArgument
			if glbl.Type == ast.TypeCXArgumentDeprecate {
				glblIdx = glbl.Meta
				// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
				// Now an arena getter, site S1225.
				glblCXArg = prgrm.CXArgFromArrayGet(ast.CXArgumentIndex(glblIdx))
			} else {
				CompileErrorStatementAdd(prgrm, "type is not type cx argument deprecate")
				return
			}

			if glblCXArg.SizeBytes == 0 || totalSizeBytes == 0 {
				// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
				// Now an arena getter, site S1763.
				prgrm.CXArgGet(ast.CXArgumentIndex(glblIdx)).Offset = glblArgOffset
				// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
				// Now an arena getter, site S1764.
				prgrm.CXArgGet(ast.CXArgumentIndex(glblIdx)).PassBy = glblArgPassBy
			}

			// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
			// Now an arena getter, site S1765.
			declaration_specifiers.NameGid = prgrm.CXArgGet(ast.CXArgumentIndex(glblIdx)).NameGid
			// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
			// Now an arena getter, site S1766.
			declaration_specifiers.Offset = prgrm.CXArgGet(ast.CXArgumentIndex(glblIdx)).Offset
			// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
			// Now an arena getter, site S1767.
			declaration_specifiers.PassBy = prgrm.CXArgGet(ast.CXArgumentIndex(glblIdx)).PassBy
			// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
			// Now an arena getter, site S1768.
			declaration_specifiers.Package = prgrm.CXArgGet(ast.CXArgumentIndex(glblIdx)).Package

			// OBJMODEL: state.CXArgumentMng.CXArgumentAlloc(), phase 4 #326.
			// Now an object copy, site S1226. Also CXArgumentGet, phase 5 #327, site S1770.
			*prgrm.CXArgGet(ast.CXArgumentIndex(glblIdx)) = *declaration_specifiers
			// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
			// Now an arena getter, site S1771.
			prgrm.CXArgGet(ast.CXArgumentIndex(glblIdx)).Index = glblIdx

		}

		declaratorTaken = glbl.Type == ast.TypeCXArgumentDeprecate && glbl.Meta == declarator.Index

		// The global took a copy of the declaration, and of its debug record when
		// it names an argument.
		if glbl.Type == ast.TypeCXArgumentDeprecate {
			prgrm.CXArgUnlessNamedRelease(declaration_specifiers, glbl.Index)
		} else {
			prgrm.CXArgBuilderRelease(declaration_specifiers)
		}

		// Checking if something is supposed to be initialized
		// and if `initializer` actually contains something.
		// If `initializer` is `nil`, this means that an expression
		// equivalent to nil was used, such as `[]i32{}`.
		if doesInitialize && initializer != nil {
			globalInitializerResolve(prgrm, initializer, glbl.Index)
		}
	} else {
		// then it hasn't been defined
		var glblArg *ast.CXArgument
		if declaration_specifiers.SliceTyped() { // TODO:PTR move branch in WritePrimary
			glblArg = PrimaryWrite(prgrm, declaration_specifiers.Type, make([]byte, valuetypes.PointerSizeBytes), true)
		} else {
			glblArg = PrimaryWrite(prgrm, declaration_specifiers.Type, make([]byte, totalSizeBytes), true)
		}

		declaration_specifiers.NameGid = declarator.NameGid
		// The second name of var a, b T is declared first here, at its own position.
		declaratorFile, declaratorLine, declaratorColumn := ast.CXArgumentDebugPosition(prgrm, declarator.ArgDetails)
		declaratorDetails := prgrm.CxIrState.CXArgumentDebugMng.CXArgumentDebugGet(declaration_specifiers.ArgDetails)
		declaratorDetails.FileName, declaratorDetails.FileLine, declaratorDetails.FileColumn = declaratorFile, declaratorLine, declaratorColumn
		declaration_specifiers.Offset = glblArg.Offset
		declaration_specifiers.SizeBytes = glblArg.SizeBytes
		prgrm.CXArgBuilderRelease(glblArg)
		declaration_specifiers.Package = ast.CXPackageIndex(pkg.Index)

		typeSignatureIdx := ast.CXTypeSignatureOfCXArgBuilderAlloc(prgrm, declaration_specifiers)
		pkg.GlobalTypeSignatureAdd(prgrm, typeSignatureIdx)

		// Checking if something is supposed to be initialized
		// and if `initializer` actually contains something.
		// If `initializer` is `nil`, this means that an expression
		// equivalent to nil was used, such as `[]i32{}`.
		if doesInitialize && initializer != nil {
			globalInitializerResolve(prgrm, initializer, typeSignatureIdx)
		}
	}

	// Otherwise only the name and line of the declarator are used.
	if !declaratorTaken {
		prgrm.CXArgBuilderRelease(declarator)
	}
}

func localInitializationResolve(prgrm *ast.CXProgram, pkg *ast.CXPackage, initializer *[]ast.CXExpression, localVarIdx ast.CXTypeSignatureIndex, declSpecIdx ast.CXArgumentIndex) {
	initializerExpression, err := prgrm.CXAtomicOpFromExpressionsGet(*initializer, len(*initializer)-1)
	if err != nil {
		CompileErrorStatementFailureAdd(prgrm, err)
		return
	}

	initializerExpressionOperator := prgrm.CxIrState.CxIrStateFunctionGetOrNil(initializerExpression.Callee)
	if initializerExpressionOperator == nil {
		// THEN it's a literal, e.g. var foo i32 = 10;

		// OBJMODEL: state.CXExpressionMng.CXExpressionAlloc(), phase 4 #346.
		// Now a constructor call, site S1230.
		exprCXLine := CXLineExpressionCurrentMake(prgrm)

		// we need to create an expression that links the initializer expressions
		// with the declared variable
		// OBJMODEL: state.CXExpressionMng.CXExpressionAlloc(), phase 4 #346.
		// Now a constructor call, site S1231.
		expr := ast.AtomicOperatorExpressionMake(prgrm, ast.NativeFunctionOf(prgrm, opcodetable.OpIdentity))
		cxExprAtomicOpIdx := expr.Index
		prgrm.CXAtomicOps[cxExprAtomicOpIdx].Package = ast.CXPackageIndex(pkg.Index)

		var initOutTypeSigIdx ast.CXTypeSignatureIndex
		// OBJMODEL: state.CXTypeSignatureMng.CXTypeSignatureGet(gid), phase 5 #332.
		// Now an arena getter, site S1232.
		initializerExpressionOutputTypeSig := prgrm.CXTypeSignatureFromArrayGet(initializerExpression.OutputsGet(prgrm)[0])
		if initializerExpressionOutputTypeSig.Type == ast.TypeCXArgumentDeprecate {
			// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
			// Now an arena getter, site S1233.
			initializerExpressionOutputArg := prgrm.CXArgFromArrayGet(ast.CXArgumentIndex(initializerExpressionOutputTypeSig.Meta))
			initOut := initializerExpressionOutputArg
			initOutIdx := ast.CXArgumentIndex(initializerExpressionOutputTypeSig.Meta)

			// CX checks the output of an expression to determine if it's being passed
			// by value or by reference, so we copy this property from the initializer's
			// output, in case of something like var foo *i32 = &bar
			// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
			// Now an arena getter, site S1772.
			prgrm.CXArgGet(ast.CXArgumentIndex(declSpecIdx)).PassBy = initOut.PassBy

			// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
			// Now an arena getter, site S1234.
			initOutTypeSigIdx = ast.CXTypeSignatureOfCXArgAlloc(prgrm, prgrm.CXArgFromArrayGet(initOutIdx))
		} else if initializerExpressionOutputTypeSig.Type == ast.TypeAtomic || initializerExpressionOutputTypeSig.Type == ast.TypePointerAtomic {
			initOutTypeSigIdx = initializerExpression.OutputsGet(prgrm)[0]
		} else if initializerExpressionOutputTypeSig.Type == ast.TypeStruct || initializerExpressionOutputTypeSig.Type == ast.TypeSliceAtomic {
			// A slice result read whole or by index, as in var c ui8 = f()[1].
			initOutTypeSigIdx = initializerExpression.OutputsGet(prgrm)[0]
		} else {
			CompileErrorStatementAdd(prgrm, "type is not known")
			return
		}

		prgrm.CXAtomicOps[cxExprAtomicOpIdx].OutputAdd(prgrm, localVarIdx)
		prgrm.CXAtomicOps[cxExprAtomicOpIdx].InputAdd(prgrm, initOutTypeSigIdx)

		// OBJMODEL: state.CXExpressionMng.CXExpressionAlloc(), phase 4 #346.
		// Now an object copy, site S1236.
		(*initializer)[len(*initializer)-1] = *exprCXLine
		(*initializer) = append(*initializer, *expr)

	} else {
		// ELSE it's an expression with an operator

		expr := (*initializer)[len(*initializer)-1]
		// OBJMODEL: state.CXAtomicOperatorMng.CXAtomicOperatorGet(gid), phase 5 #342.
		// Now an arena getter, site S1237.
		cxExprAtomicOp, err := prgrm.CXAtomicOpGet(expr.Index)
		if err != nil {
			CompileErrorStatementFailureAdd(prgrm, err)
			return
		}

		// THEN the expression has outputs created from the result of
		// handling a dot notation initializer, and it needs to be replaced
		// ELSE we simply add it using `OutputAdd`
		if len(cxExprAtomicOp.OutputsGet(prgrm)) > 0 {
			// declSpecIdx := prgrm.CXArgInArrayAdd(declarationSpecifiers)
			// OBJMODEL: state.CXTypeSignatureMng.CXTypeSignatureRelease(gid), phase 4 #331.
			// Now a dropped object, site S1238.
			cxExprAtomicOp.Outputs.Fields = nil

		}
		cxExprAtomicOp.OutputAdd(prgrm, localVarIdx)
	}
}

// LocalDeclare() creates a local variable inside a function.
//
// Returns a list of expressions that contains the initialization, if any.
//
// Input arguments description:
//
//	prgrm - a CXProgram that contains all the data and arrays of the program.
//	declarator - contains the name of the var.
//	declaration_specifiers - contains the type build of the var.
//	initializer - if doesInitialize is true then this contains the initial
//				  value of the var.
//	doesInitialize - true if var is initialized or given a value.
func LocalDeclare(prgrm *ast.CXProgram, declarator *ast.CXArgument, declarationSpecifiers *ast.CXArgument,
	initializer []ast.CXExpression, doesInitialize bool) []ast.CXExpression {
	if _, fits := declarationArgSize(declarationSpecifiers); !fits {
		prgrm.CXProgramCompileErrorAddDebug(ast.CompileErrorCodeDeclarationTooLarge, declarator.ArgDetails, ast.CompileErrorOperands{int64(declarator.NameGid)})
	}

	currFn, err := prgrm.CurrentFunctionGet()
	if err != nil {
		// TODO: improve error handling
		CompileErrorStatementAdd(prgrm, "error getting current function")
		return nil
	}
	currFn.LocalVariableNameAdd(declarator.NameGid)

	pkg, err := prgrm.CurrentPackageGet()
	if err != nil {
		CompileErrorStatementFailureAdd(prgrm, err)
		return nil
	}

	// OBJMODEL: state.CXExpressionMng.CXExpressionAlloc(), phase 4 #346.
	// Now a constructor call, site S1239.
	declCXLine := CXLineExpressionCurrentMake(prgrm)
	// Declaration expression to handle the inline initialization.
	// For example, `var foo i32 = 11` needs to be divided into two expressions:
	// one that declares `foo`, and another that assigns 11 to `foo`
	// OBJMODEL: state.CXExpressionMng.CXExpressionAlloc(), phase 4 #346.
	// Now a constructor call, site S1240.
	decl := ast.AtomicOperatorExpressionMake(prgrm, nil)
	expressionIdx := decl.Index
	prgrm.CXAtomicOps[expressionIdx].Package = ast.CXPackageIndex(pkg.Index)

	declarationSpecifiers.NameGid = declarator.NameGid
	_, declaratorLine, declaratorColumn := ast.CXArgumentDebugPosition(prgrm, declarator.ArgDetails)
	declaratorDetails := prgrm.CxIrState.CXArgumentDebugMng.CXArgumentDebugGet(declarationSpecifiers.ArgDetails)
	declaratorDetails.FileLine, declaratorDetails.FileColumn = declaratorLine, declaratorColumn
	declarationSpecifiers.Package = ast.CXPackageIndex(pkg.Index)
	declarationSpecifiers.PreviouslyDeclared = true
	declSpecIdx := ast.CXArgumentIndex(declarationSpecifiers.Index)

	// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
	// Now an arena getter, site S1242.
	localVarTypeSigIdx := ast.CXTypeSignatureOfCXArgAlloc(prgrm, prgrm.CXArgFromArrayGet(declSpecIdx))
	prgrm.CXAtomicOps[expressionIdx].OutputAdd(prgrm, localVarTypeSigIdx)
	// Only the name and line of the declarator are used.
	prgrm.CXArgBuilderRelease(declarator)

	// Checking if something is supposed to be initialized
	// and if `initializer` actually contains something.
	// If `initializer` is `nil`, this means that an expression
	// equivalent to nil was used, such as `[]i32{}`.
	if doesInitialize && initializer != nil {
		outputlessValueCheck(prgrm, initializer)
		localInitializationResolve(prgrm, pkg, &initializer, localVarTypeSigIdx, declSpecIdx)
		prgrm.CXArgUnlessNamedRelease(declarationSpecifiers, localVarTypeSigIdx)

		// OBJMODEL: state.CXExpressionMng (manager storage) or []CXExpressionGid, phase 4 #346.
		// Now a slice of objects, site S1244.
		return append([]ast.CXExpression{*declCXLine, *decl}, initializer...)
	} else {
		// There is no initialization.
		// OBJMODEL: state.CXExpressionMng.CXExpressionAlloc(), phase 4 #346.
		// Now a constructor call, site S1245.
		expr := ast.AtomicOperatorExpressionMake(prgrm, nil)
		cxAtomicOpIdx := expr.Index
		prgrm.CXAtomicOps[cxAtomicOpIdx].Package = ast.CXPackageIndex(pkg.Index)
		prgrm.CXAtomicOps[cxAtomicOpIdx].OutputAdd(prgrm, localVarTypeSigIdx)
		prgrm.CXArgUnlessNamedRelease(declarationSpecifiers, localVarTypeSigIdx)

		// OBJMODEL: state.CXExpressionMng (manager storage) or []CXExpressionGid, phase 4 #346.
		// Now a slice of objects, site S1246.
		return []ast.CXExpression{*declCXLine, *expr}
	}

}

// GlobalRedeclarationCheck reports whether declarator declares a global of
// the current package a second time, and records the error. The first
// declaration gives the global the position of its name, which pass two
// meets again. A global without a debug record is declared once it has an
// offset.
func GlobalRedeclarationCheck(prgrm *ast.CXProgram, declarator *ast.CXArgument) bool {
	pkg, err := prgrm.CurrentPackageGet()
	if err != nil {
		return false
	}
	glbl, err := pkg.GlobalGet(prgrm, declarator.NameGid)
	if err != nil {
		return false
	}
	file, line, column := ast.CXArgumentDebugPosition(prgrm, declarator.ArgDetails)
	firstFile, firstLine, firstColumn := ast.CXArgumentDebugPosition(prgrm, glbl.ArgDetails)
	if glbl.ArgDetails == ast.CXArgumentDebugGidNil {
		if !glbl.Offset.Valid() {
			return false
		}
	} else if firstLine == 0 {
		details := prgrm.CxIrState.CXArgumentDebugMng.CXArgumentDebugGet(glbl.ArgDetails)
		details.FileName, details.FileLine, details.FileColumn = file, line, column
		return false
	} else if firstFile == file && firstLine == line && firstColumn == column {
		return false
	}
	prgrm.CXProgramCompileErrorAddPosition(ast.CompileErrorCodeRedeclaredBlock, file, line, column, ast.CompileErrorOperands{int64(declarator.NameGid), int64(firstFile), int64(firstLine), int64(firstColumn)})
	return true
}

// GlobalValue is a value of var a, b = x, y as pass one reads it, the type
// of a literal or types.UNDEFINED, and the positions of its start and of the
// token after it.
type GlobalValue struct {
	GlobalValueType        valuetypes.Code
	GlobalValueStartLine   int
	GlobalValueStartColumn int
	GlobalValueEndLine     int
	GlobalValueEndColumn   int
}

// GlobalsDeclare declares the globals of var a, b T and var a, b T = x, y.
// Pass one passes each value in passOneValues, and pass two the values. A
// spec without a type, var a, b = x, y, takes the type of each literal value
// in pass one, and the inference pass of t9-cx-compiler-parsing gives the others the
// type of their value. Pass two then only adds the initializer.
func GlobalsDeclare(prgrm *ast.CXProgram, names []*ast.CXArgument, spec *ast.CXArgument, values [][]ast.CXExpression, passOneValues []GlobalValue, initialized bool) {
	count := len(values)
	if passOneValues != nil {
		count = len(passOneValues)
	}
	// A literal is one value, which only a call of several results is not.
	if initialized && count == 1 && len(names) > 1 && (passOneValues == nil || spec != nil || passOneValues[0].GlobalValueType == valuetypes.UNDEFINED) {
		globalsDeclareResults(prgrm, names, spec, values, passOneValues)
		return
	}
	if initialized && count != len(names) {
		file, line, column := ast.CXArgumentDebugPosition(prgrm, names[0].ArgDetails)
		prgrm.CXProgramCompileErrorAddPosition(ast.CompileErrorCodeAssignmentCount, file, line, column, ast.CompileErrorOperands{int64(len(names)), int64(count)})
		initialized = false
		if spec == nil {
			// The names are invalid, so their uses report nothing more.
			for _, globalArgument := range names {
				if !GlobalRedeclarationCheck(prgrm, globalArgument) {
					GlobalInPackageDeclare(prgrm, nil, globalArgument, DeclarationSpecifiersBasic(prgrm, valuetypes.INVALID), nil, false)
				}
			}
			return
		}
	}
	for i, globalArgument := range names {
		nameSpec := spec
		if spec != nil && i < len(names)-1 {
			nameSpec = argumentCopy(prgrm, spec)
		}
		if nameSpec == nil && passOneValues != nil {
			code := passOneValues[i].GlobalValueType
			if code == valuetypes.UNDEFINED {
				if !GlobalRedeclarationCheck(prgrm, globalArgument) {
					globalDeferredAdd(prgrm, globalArgument, passOneValues[i], 0, 0)
				}
				continue
			}
			nameSpec = DeclarationSpecifiersBasic(prgrm, code)
		} else if nameSpec == nil {
			glbl := globalDeclared(prgrm, globalArgument)
			if glbl == nil {
				file, line, column := ast.CXArgumentDebugPosition(prgrm, globalArgument.ArgDetails)
				prgrm.CXProgramCompileErrorAddPosition(ast.CompileErrorCodeGlobalTypeUnknown, file, line, column, ast.CompileErrorOperands{int64(globalArgument.NameGid)})
				// Its uses report nothing more.
				nameSpec = DeclarationSpecifiersBasic(prgrm, valuetypes.INVALID)
			} else {
				if !GlobalRedeclarationCheck(prgrm, globalArgument) && initialized && values[i] != nil {
					globalInitializerResolve(prgrm, values[i], glbl.Index)
				}
				prgrm.CXArgBuilderRelease(globalArgument)
				continue
			}
		}
		if GlobalRedeclarationCheck(prgrm, globalArgument) {
			continue
		}
		var initializer []ast.CXExpression
		if initialized && values != nil {
			initializer = values[i]
		}
		GlobalInPackageDeclare(prgrm, nil, globalArgument, nameSpec, initializer, initialized && values != nil)
	}
}

// globalsDeclareResults declares the globals of var a, b = f() and of var
// a, b T = f(), each of which takes one result of f. Pass one declares them,
// with the inference pass for a value without a type, and pass two makes the
// call write every global, which the count of its results checks.
func globalsDeclareResults(prgrm *ast.CXProgram, names []*ast.CXArgument, spec *ast.CXArgument, values [][]ast.CXExpression, passOneValues []GlobalValue) {
	if passOneValues != nil {
		for i, globalArgument := range names {
			if GlobalRedeclarationCheck(prgrm, globalArgument) {
				continue
			}
			if spec == nil {
				globalDeferredAdd(prgrm, globalArgument, passOneValues[0], i, len(names))
				continue
			}
			nameSpec := spec
			if i < len(names)-1 {
				nameSpec = argumentCopy(prgrm, spec)
			}
			GlobalInPackageDeclare(prgrm, nil, globalArgument, nameSpec, nil, false)
		}
		return
	}
	pkg, err := prgrm.CurrentPackageGet()
	if err != nil {
		CompileErrorStatementFailureAdd(prgrm, err)
		return
	}
	var globalIdxs []ast.CXTypeSignatureIndex
	var others []stringpool.StringGid
	for i, globalArgument := range names {
		glbl, err := pkg.GlobalGet(prgrm, globalArgument.NameGid)
		if err != nil || typeSignatureInvalid(prgrm, glbl) {
			// The global has its error, so the value reports nothing more.
			return
		}
		globalIdxs = append(globalIdxs, glbl.Index)
		if i > 0 {
			others = append(others, globalArgument.NameGid)
		}
	}
	globalValue := values[0]
	call := &prgrm.CXAtomicOps[globalValue[len(globalValue)-1].Index]
	operator := prgrm.CxIrState.CxIrStateFunctionGetOrNil(call.Callee)
	results := 1
	if operator != nil && len(call.OutputsGet(prgrm)) == 0 {
		results = len(operator.OutputsGet(prgrm))
	}
	if results != len(names) {
		file, line, column := ast.CXArgumentDebugPosition(prgrm, names[0].ArgDetails)
		prgrm.CXProgramCompileErrorAddPosition(ast.CompileErrorCodeAssignmentCount, file, line, column, ast.CompileErrorOperands{int64(len(names)), int64(results)})
		return
	}
	start := len(prgrm.SysInitExpressions)
	call.Outputs = nil
	for _, glblIdx := range globalIdxs {
		call.OutputAdd(prgrm, glblIdx)
	}
	prgrm.SysInitExpressions = append(prgrm.SysInitExpressions, globalValue...)
	prgrm.CXProgramGlobalInitializerAdd(prgrm.CurrentPackage, names[0].NameGid, start, others...)
	for _, globalArgument := range names {
		prgrm.CXArgBuilderRelease(globalArgument)
	}
}

// globalDeferredAdd records the global name of var name = value, whose value
// is not a literal, for the inference pass of t9-cx-compiler-parsing. The global of
// var a, b = f() takes the result at result of f, which has results.
func globalDeferredAdd(prgrm *ast.CXProgram, globalArgument *ast.CXArgument, globalValue GlobalValue, resultIndex int, results int) {
	pkg, err := prgrm.CurrentPackageGet()
	if err != nil {
		CompileErrorStatementFailureAdd(prgrm, err)
		return
	}
	file, _, _ := ast.CXArgumentDebugPosition(prgrm, globalArgument.ArgDetails)
	prgrm.CXProgramGlobalDeferredAdd(ast.GlobalDeferred{
		GlobalDeferredDeclarator:  ast.CXArgumentIndex(globalArgument.Index),
		GlobalDeferredPackage:     ast.CXPackageIndex(pkg.Index),
		GlobalDeferredFile:        file,
		GlobalDeferredStartLine:   globalValue.GlobalValueStartLine,
		GlobalDeferredStartColumn: globalValue.GlobalValueStartColumn,
		GlobalDeferredEndLine:     globalValue.GlobalValueEndLine,
		GlobalDeferredEndColumn:   globalValue.GlobalValueEndColumn,
		GlobalDeferredResult:      resultIndex,
		GlobalDeferredResults:     results,
	})
}

// globalDeclared is the global of the current package that name names when
// an earlier pass gave it its type, or nil.
func globalDeclared(prgrm *ast.CXProgram, globalArgument *ast.CXArgument) *ast.CXTypeSignature {
	pkg, err := prgrm.CurrentPackageGet()
	if err != nil {
		return nil
	}
	glbl, err := pkg.GlobalGet(prgrm, globalArgument.NameGid)
	if err != nil {
		return nil
	}
	if glbl.Type == ast.TypeCXArgumentDeprecate {
		if !prgrm.CXArgGet(ast.CXArgumentIndex(glbl.Meta)).Offset.Valid() {
			return nil
		}
	} else if !glbl.Offset.Valid() {
		return nil
	}
	return glbl
}

// DeclarationSpecifiersCopy copies the type spec of var a, b T for the
// second name and on.
func DeclarationSpecifiersCopy(prgrm *ast.CXProgram, spec *ast.CXArgument) *ast.CXArgument {
	return argumentCopy(prgrm, spec)
}

// globalPlaceholderAdd adds to pkg the global that declarator names, with no
// type yet, as Preliminarystage adds the globals it finds. The global then
// keeps its argument, as a global Preliminarystage found does, which the
// name of var ( g = T{...} ) or of var g = T{x: 1, on its own line is not.
func globalPlaceholderAdd(prgrm *ast.CXProgram, pkg *ast.CXPackage, declarator *ast.CXArgument) {
	file, line, column := ast.CXArgumentDebugPosition(prgrm, declarator.ArgDetails)
	_, arg := ast.ArgumentMake(prgrm, declarator.NameGid, file, line)
	if arg.ArgDetails != ast.CXArgumentDebugGidNil {
		prgrm.CxIrState.CXArgumentDebugMng.CXArgumentDebugGet(arg.ArgDetails).FileColumn = column
	}
	arg.Offset = valuetypes.InvalidPointer
	arg.Package = ast.CXPackageIndex(pkg.Index)
	pkg.GlobalAdd(prgrm, ast.CXArgumentIndex(arg.Index))
}
