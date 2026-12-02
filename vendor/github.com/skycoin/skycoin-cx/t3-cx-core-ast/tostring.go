package ast

import (
	"bytes"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/skycoin/skycoin-cx/t0-cx-core-syspackages" // thin: only IsDefaultPackage; no depth gain

	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
	"github.com/skycoin/skycoin-cx/t1-cx-core-opcodetable"
	stringpool "github.com/skycoin/skycoin-cx/t2-cx-core-stringpool"
)

// ToString returns the abstract syntax tree of a CX program in a
// string format.
func ToString(cxprogram *CXProgram) string {
	var ast3 string
	// ast3 += "Program\n" //why is top line "Program" ???

	StrPackagesBuild(cxprogram, &ast3) //what does this do?

	return ast3
}

// buildStrImports is an auxiliary function for `toString`. It builds
// string representation all the imported packages of `pkg`.
func buildStrImports(prgrm *CXProgram, pkg *CXPackage, ast *string) {
	if len(pkg.Imports) > 0 {
		*ast += "\tImports\n"
	}

	count := 0
	for _, impIdx := range slices.Sorted(maps.Values(pkg.Imports)) {
		// OBJMODEL: state.CXPackageMng.CXPackageGet(gid), phase 5 #362.
		// Now an arena getter, site S0476.
		impPkg, err := prgrm.PackageFromArrayGet(impIdx)
		if err != nil {
			continue
		}
		*ast += fmt.Sprintf("\t\t%d.- Import: %s\n", count, prgrm.CXProgramNameText(impPkg.Name))
		count++
	}
}

// buildStrGlobals is an auxiliary function for `toString`. It builds
// string representation of all the global variables of `pkg`.
func buildStrGlobals(prgrm *CXProgram, pkg *CXPackage, ast *string) {
	if len(pkg.Globals.Fields) > 0 {
		*ast += "\tGlobals\n"
	}

	for idx, glblIdx := range pkg.Globals.Fields {
		// OBJMODEL: state.CXTypeSignatureMng.CXTypeSignatureGet(gid), phase 5 #332.
		// Now an arena getter, site S0477.
		glbl := prgrm.CXTypeSignatureFromArrayGet(glblIdx)

		*ast += fmt.Sprintf("\t\t%d.- Global: %s %s\n", idx, prgrm.CXProgramNameText(glbl.Name), FormattedTypeGet(prgrm, glbl))
	}
}

// buildStrStructs is an auxiliary function for `toString`. It builds
// string representation of all the structures defined in `pkg`.
func buildStrStructs(prgrm *CXProgram, pkg *CXPackage, ast *string) {
	if len(pkg.Structs) > 0 {
		*ast += "\tStructs\n"
	}

	count := 0
	for _, strctIdx := range slices.Sorted(maps.Values(pkg.Structs)) {
		strct := prgrm.CXStructs[strctIdx]
		*ast += fmt.Sprintf("\t\t%d.- Struct: %s\n", count, prgrm.CXProgramNameText(strct.Name))

		for k, typeSignatureIdx := range strct.Fields {
			// OBJMODEL: state.CXTypeSignatureMng.CXTypeSignatureGet(gid), phase 5 #332.
			// Now an arena getter, site S0478.
			typeSignature := prgrm.CXTypeSignatureFromArrayGet(typeSignatureIdx)

			*ast += fmt.Sprintf("\t\t\t%d.- Field: %s %s\n",
				k, prgrm.CXProgramNameText(typeSignature.Name), FormattedTypeGet(prgrm, typeSignature))

		}

		count++
	}
}

// buildStrFunctions is an auxiliary function for `toString`. It builds
// string representation of all the functions defined in `pkg`.
func buildStrFunctions(prgrm *CXProgram, pkg *CXPackage, ast1 *string) {
	if len(pkg.Functions) > 0 {
		*ast1 += "\tFunctions\n"
	}

	// We need to declare the counter outside so we can
	// ignore the increment from the `*init` function. Functions print in
	// declaration order, the order of their indexes.
	var j int
	for _, fnIdx := range slices.Sorted(maps.Values(pkg.Functions)) {
		fn := prgrm.CxIrState.CXFunctionMng.CXFunctionGet(fnIdx)

		if fn.Name == prgrm.CxIrState.CxIrStateNameSysInit {
			continue
		}
		_, err := pkg.SelectFunction(prgrm, fn.Name)
		if err != nil {
			continue
		}

		var inps bytes.Buffer
		var outs bytes.Buffer

		getFormattedParam(prgrm, fn.InputsGet(prgrm), pkg, &inps)
		getFormattedParam(prgrm, fn.OutputsGet(prgrm), pkg, &outs)

		*ast1 += fmt.Sprintf("\t\t%d.- Function: %s (%s) (%s)\n",
			j, prgrm.CXProgramNameText(fn.Name), inps.String(), outs.String())

		for k, expr := range fn.Expressions {
			var inps bytes.Buffer
			var outs bytes.Buffer
			var opName1 string
			var lbl string

			// OBJMODEL: state.CXAtomicOperatorMng.CXAtomicOperatorGet(gid), phase 5 #342.
			// Now an arena getter, site S0480.
			cxAtomicOp, err := prgrm.CXAtomicOpGet(expr.Index)
			if err != nil {
				continue
			}

			callee := prgrm.CxIrState.CxIrStateFunctionGetOrNil(cxAtomicOp.Callee)
			// Adding label in case a `goto` statement was used for the expression.
			if cxAtomicOp.Label != stringpool.StringGidNil {
				lbl = " <<" + prgrm.CXProgramNameText(cxAtomicOp.Label) + ">>"
			} else {
				lbl = ""
			}

			// Determining operator's name.
			if callee != nil {
				if callee.BuiltIn() {

					opName1 = callee.BuiltInName()
				} else {
					opName1 = prgrm.CXProgramNameText(callee.Name)
				}
			}

			getFormattedParam(prgrm, cxAtomicOp.InputsGet(prgrm), pkg, &inps)
			getFormattedParam(prgrm, cxAtomicOp.OutputsGet(prgrm), pkg, &outs)

			if expr.Type == CXOperationTypeLine {
				// OBJMODEL: state.CXLineMng.CXLineGet(gid), phase 5 #312.
				// Now an arena getter, site S0482.
				cxLine, _ := prgrm.CXLineGet(expr.Index)
				*ast1 += fmt.Sprintf("\t\t\t%d.- Line: %v: %s\n",
					k,
					cxLine.LineNumber,
					strings.TrimSpace(prgrm.CXProgramNameText(cxLine.LineStr)))
			} else if callee != nil {
				assignOp := ""
				if outs.Len() > 0 {
					assignOp = " = "
				}
				*ast1 += fmt.Sprintf("\t\t\t%d.- Expression%s: %s%s%s(%s)\n",
					k,
					lbl,
					outs.String(),
					assignOp,
					opName1,
					inps.String(),
				)
			} else {
				// Then it's a variable declaration. These are represented
				// by expressions without operators that only have outputs.
				cxAtomicOpOutputs := cxAtomicOp.OutputsGet(prgrm)
				// OBJMODEL: state.CXTypeSignatureMng.CXTypeSignatureGet(gid), phase 5 #332.
				// Now an arena getter, site S0483.
				cxAtomicOpOutputTypeSignature := prgrm.CXTypeSignatureFromArrayGet(cxAtomicOpOutputs[len(cxAtomicOpOutputs)-1])
				if len(cxAtomicOpOutputs) > 0 {
					*ast1 += fmt.Sprintf("\t\t\t%d.- Declaration%s: %s %s\n",
						k,
						lbl,
						prgrm.CXProgramNameText(cxAtomicOpOutputTypeSignature.Name),
						FormattedTypeGet(prgrm, cxAtomicOpOutputTypeSignature))
				}
			}
		}

		j++
	}
}

// StrPackagesBuild is an auxiliary function for `ToString`. It starts the
// process of building string format of the abstract syntax tree of a CX program.
func StrPackagesBuild(prgrm *CXProgram, ast *string) {
	// We need to declare the counter outside so we can
	// ignore the increments from core or stdlib packages.
	var i int
	for _, pkgIdx := range packagesOrdered(prgrm) {
		// OBJMODEL: state.CXPackageMng.CXPackageGet(gid), phase 5 #362.
		// Now an arena getter, site S0484.
		pkg, err := prgrm.PackageFromArrayGet(pkgIdx)
		if err != nil {
			continue
		}

		if syspackages.PackageDefault(prgrm.CXProgramNameText(pkg.Name)) {
			continue
		}

		*ast += fmt.Sprintf("%d.- Package: %s\n", i, prgrm.CXProgramNameText(pkg.Name))

		buildStrImports(prgrm, pkg, ast)
		buildStrGlobals(prgrm, pkg, ast)
		buildStrStructs(prgrm, pkg, ast)
		buildStrFunctions(prgrm, pkg, ast)

		i++
	}
}

// packagesOrdered returns the packages of prgrm with each one after the
// packages it imports, in the order they were declared or imported, so -ast
// prints the same order on every run.
func packagesOrdered(prgrm *CXProgram) []CXPackageIndex {
	ordered := make([]CXPackageIndex, 0, len(prgrm.Packages))
	visited := map[CXPackageIndex]bool{}
	var visit func(pkgIdx CXPackageIndex)
	visit = func(pkgIdx CXPackageIndex) {
		if visited[pkgIdx] {
			return
		}
		visited[pkgIdx] = true
		if pkg, err := prgrm.PackageFromArrayGet(pkgIdx); err == nil {
			for _, impIdx := range slices.Sorted(maps.Values(pkg.Imports)) {
				visit(impIdx)
			}
		}
		ordered = append(ordered, pkgIdx)
	}
	for _, pkgIdx := range slices.Sorted(maps.Values(prgrm.Packages)) {
		visit(pkgIdx)
	}
	return ordered
}

// getFormattedParam is an auxiliary function for `ToString`. It formats the
// name of a `CXExpression`'s input and output parameters (`CXArgument`s). Examples
// of these formattings are "pkg.foo[0]", "&*foo.field1". The result is written to
// `buf`.
func getFormattedParam(prgrm *CXProgram, paramTypeSigIdxs []CXTypeSignatureIndex, pkg *CXPackage, buf *bytes.Buffer) {
	for i, paramTypeSigIdx := range paramTypeSigIdxs {
		// OBJMODEL: state.CXTypeSignatureMng.CXTypeSignatureGet(gid), phase 5 #332.
		// Now an arena getter, site S0485.
		paramTypeSig := prgrm.CXTypeSignatureFromArrayGet(paramTypeSigIdx)

		// Checking if this argument comes from an imported package.
		externalPkg := false
		if CXPackageIndex(pkg.Index) != paramTypeSig.Package {
			externalPkg = true
		}

		if paramTypeSig.Type == TypeCXArgumentDeprecate {
			// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
			// Now an arena getter, site S0486.
			param := prgrm.CXArgFromArrayGet(CXArgumentIndex(paramTypeSig.Meta))

			buf.WriteString(fmt.Sprintf("%s %s", FormattedNameGet(prgrm, param, externalPkg, pkg), FormattedTypeGet(prgrm, paramTypeSig)))
		} else {
			name := prgrm.CXProgramNameText(paramTypeSig.Name)

			// If it's a literal, just override the name with LiteralPlaceholder.
			if paramTypeSig.Name == stringpool.StringGidNil {
				name = opcodetable.LiteralPlaceholder
			}

			// TODO: Check if external pkg and pkg name shown are correct
			if externalPkg {
				name = fmt.Sprintf("%s.%s", prgrm.CXProgramNameText(pkg.Name), name)
			}

			buf.WriteString(fmt.Sprintf("%s %s", name, FormattedTypeGet(prgrm, paramTypeSig)))
		}

		if i != len(paramTypeSigIdxs)-1 {
			buf.WriteString(", ")
		}

	}
}

// SignatureStringOfFunction returns the signature string of a function.
func SignatureStringOfFunction(prgrm *CXProgram, pkg *CXPackage, f *CXFunction) string {
	var ins bytes.Buffer
	var outs bytes.Buffer

	getFormattedParam(prgrm, f.InputsGet(prgrm), pkg, &ins)
	getFormattedParam(prgrm, f.OutputsGet(prgrm), pkg, &outs)

	return fmt.Sprintf("func %s(%s) (%s)",
		prgrm.CXProgramNameText(f.Name), ins.String(), outs.String())
}

// getFormattedDerefs is an auxiliary function for `FormattedNameGet`. This
// function formats indexing and pointer dereferences associated to `arg`.
func getFormattedDerefs(prgrm *CXProgram, arg *CXArgument, includePkg bool, pkg *CXPackage) string {
	name := ""

	argPkg := pkg
	// Checking if we should include `arg`'s package name.
	if includePkg {
		name = fmt.Sprintf("%s.%s", prgrm.CXProgramNameText(argPkg.Name), prgrm.CXProgramNameText(arg.Name))
	} else {
		name = prgrm.CXProgramNameText(arg.Name)
	}

	// If it's a literal, just override the name with LiteralPlaceholder.
	if arg.Name == stringpool.StringGidNil {
		name = opcodetable.LiteralPlaceholder
	}

	// Checking if we have indexing operations, e.g. foo[2][1]
	for _, idxIdx := range arg.Indexes {
		// OBJMODEL: state.CXTypeSignatureMng.CXTypeSignatureGet(gid), phase 5 #332.
		// Now an arena getter, site S0498.
		idx := prgrm.CXTypeSignatureFromArrayGet(idxIdx)
		// Checking if the value is in data segment.
		// If this is the case, we can safely display it.
		idxValue := ""
		if idx.Offset > prgrm.Stack.Size {
			// Then it's a literal.
			idxI32 := valuetypes.PtrRead(prgrm.Memory, idx.Offset)
			idxValue = fmt.Sprintf("%d", idxI32)
		} else {
			// Then let's just print the variable name.
			idxValue = prgrm.CXProgramNameText(idx.Name)
		}

		name = fmt.Sprintf("%s[%s]", name, idxValue)
	}

	return name
}

// FormattedNameGet reads `arg.DereferenceOperations` and builds a string that
// depicts how an argument is being accessed. Example outputs: "foo[3]",
// "**bar", "foo.bar[0]". If `includePkg` is `true`, the argument name will
// include the package name that contains it, such as in "pkg.foo".
func FormattedNameGet(prgrm *CXProgram, arg *CXArgument, includePkg bool, pkg *CXPackage) string {
	// Getting formatted name which does not include fields.
	name := getFormattedDerefs(prgrm, arg, includePkg, pkg)

	// Adding as suffixes all the fields.
	for _, fldIdx := range arg.Fields {
		// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
		// Now an arena getter, site S0499.
		fld := prgrm.CXArgFromArrayGet(fldIdx)
		name = fmt.Sprintf("%s.%s", name, getFormattedDerefs(prgrm, fld, includePkg, pkg))
	}

	// Checking if we're referencing `arg`.
	if arg.PassBy == opcodetable.PassByReference {
		name = "&" + name
	}

	return name
}

// formatParameters returns a string containing a list of the formatted types of
// each of `params`, enclosed in parethesis. This function is used only when
// formatting functions as first-class objects.
func formatParameters(prgrm *CXProgram, params []CXTypeSignatureIndex) string {
	types := "("
	for i, paramIdx := range params {
		// OBJMODEL: state.CXTypeSignatureMng.CXTypeSignatureGet(gid), phase 5 #332.
		// Now an arena getter, site S0500.
		param := prgrm.CXTypeSignatureFromArrayGet(paramIdx)
		types += FormattedTypeGet(prgrm, param)
		if i != len(params)-1 {
			types += ", "
		}
	}
	types += ")"

	return types
}

// FormattedTypeGet builds a string with the CXGO type representation of `arg`.
func FormattedTypeGet(prgrm *CXProgram, typeSig *CXTypeSignature) string {
	typ := ""

	if typeSig.Type == TypeCXArgumentDeprecate {
		// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
		// Now an arena getter, site S0501.
		expressionOutputArg := prgrm.CXArgFromArrayGet(CXArgumentIndex(typeSig.Meta))
		typ = formattedTypeCXArgGet(prgrm, expressionOutputArg)
	} else if typeSig.Type == TypeAtomic {
		typ = valuetypes.Code(typeSig.Meta).Name()

		if typeSig.PassBy == opcodetable.PassByReference {
			typ = "*" + typ
		}
	} else if typeSig.Type == TypePointerAtomic {
		typ = valuetypes.Code(typeSig.Meta).Name()
		if !typeSig.Deref {
			typ = "*" + typ
		}
	} else if typeSig.Type == TypeArrayAtomic {
		// OBJMODEL: state.CXTypeSignature_ArrayMng.CXTypeSignature_ArrayGet(gid), phase 5 #317.
		// Now an arena getter, site S0502.
		arraySignature := prgrm.CXTypeSignatureArrayFromArrayGet(typeSig.Meta)

		arrLen := len(arraySignature.Lengths) - len(arraySignature.Indexes)
		if arrLen != 0 {
			dims := arraySignature.Lengths[len(arraySignature.Indexes):]
			for i := len(dims) - 1; i >= 0; i-- {
				typ = fmt.Sprintf("[%d]%s", dims[i], typ)
			}
		}

		typ += valuetypes.Code(arraySignature.Meta).Name()
		if typeSig.PassBy == opcodetable.PassByReference {
			typ = "*" + typ
		}
	} else if typeSig.Type == TypePointerArrayAtomic {
		// OBJMODEL: state.CXTypeSignature_ArrayMng.CXTypeSignature_ArrayGet(gid), phase 5 #317.
		// Now an arena getter, site S0503.
		arraySignature := prgrm.CXTypeSignatureArrayFromArrayGet(typeSig.Meta)

		arrLen := len(arraySignature.Lengths) - len(arraySignature.Indexes)
		if arrLen != 0 {
			dims := arraySignature.Lengths[len(arraySignature.Indexes):]
			for i := len(dims) - 1; i >= 0; i-- {
				typ = fmt.Sprintf("[%d]%s", dims[i], typ)
			}
		}

		typ += valuetypes.Code(arraySignature.Meta).Name()
		if !typeSig.Deref {
			typ = "*" + typ
		}

	} else if typeSig.Type == TypeSliceAtomic {
		// OBJMODEL: state.CXTypeSignature_ArrayMng.CXTypeSignature_ArrayGet(gid), phase 5 #317.
		// Now an arena getter, site S0504.
		arraySignature := prgrm.CXTypeSignatureArrayFromArrayGet(typeSig.Meta)

		arrLen := len(arraySignature.Lengths) - len(arraySignature.Indexes)
		if arrLen != 0 {
			for i := 0; i < len(arraySignature.Lengths[len(arraySignature.Indexes):]); i++ {
				typ = fmt.Sprintf("[]%s", typ)
			}
		}

		typ += valuetypes.Code(arraySignature.Meta).Name()
		if typeSig.PassBy == opcodetable.PassByReference {
			typ = "*" + typ
		}
	} else if typeSig.Type == TypePointerSliceAtomic {
		// OBJMODEL: state.CXTypeSignature_ArrayMng.CXTypeSignature_ArrayGet(gid), phase 5 #317.
		// Now an arena getter, site S0505.
		arraySignature := prgrm.CXTypeSignatureArrayFromArrayGet(typeSig.Meta)

		arrLen := len(arraySignature.Lengths) - len(arraySignature.Indexes)
		if arrLen != 0 {
			for i := 0; i < len(arraySignature.Lengths[len(arraySignature.Indexes):]); i++ {
				typ = fmt.Sprintf("[]%s", typ)
			}
		}

		typ += valuetypes.Code(arraySignature.Meta).Name()
		if !typeSig.Deref {
			typ = "*" + typ
		}
	} else if typeSig.Type == TypeStruct {
		// OBJMODEL: state.CXTypeSignature_StructMng.CXTypeSignature_StructGet(gid), phase 5 #322.
		// Now an arena getter, site S0506.
		structDetails := prgrm.CXTypeSignatureStructFromArrayGet(typeSig.Meta)
		lenFlds := len(structDetails.Fields)
		if lenFlds > 0 {
			// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
			// Now an arena getter, site S0507.
			fld := prgrm.CXArgFromArrayGet(structDetails.Fields[lenFlds-1])
			fld = fld.AssignmentElementGet(prgrm)

			// TODO: to be replaced with correct
			// way of getting type, that is not
			// dependent on CXArg.
			typ = formattedTypeCXArgGet(prgrm, fld)
		} else {
			typ = prgrm.CXProgramNameText(structDetails.StructType.Name)

			if typeSig.PassBy == opcodetable.PassByReference {
				typ = "*" + typ
			}
		}

	} else if typeSig.Type == TypePointerStruct {
		// OBJMODEL: state.CXTypeSignature_StructMng.CXTypeSignature_StructGet(gid), phase 5 #322.
		// Now an arena getter, site S0508.
		structDetails := prgrm.CXTypeSignatureStructFromArrayGet(typeSig.Meta)
		lenFlds := len(structDetails.Fields)
		if lenFlds > 0 {
			// OBJMODEL: state.CXArgumentMng.CXArgumentGet(gid), phase 5 #327.
			// Now an arena getter, site S0509.
			fld := prgrm.CXArgFromArrayGet(structDetails.Fields[lenFlds-1])
			fld = fld.AssignmentElementGet(prgrm)

			// TODO: to be replaced with correct
			// way of getting type, that is not
			// dependent on CXArg.
			typ = formattedTypeCXArgGet(prgrm, fld)
		} else {
			typ = prgrm.CXProgramNameText(structDetails.StructType.Name)

			if !typeSig.Deref {
				typ = "*" + typ
			}
		}
	} else {
		typ = "unknown"
	}

	return typ
}

func formattedTypeCXArgGet(prgrm *CXProgram, arg *CXArgument) string {
	typ := ""
	elt := arg.AssignmentElementGet(prgrm)

	// Lengths are outermost first and specifiers innermost first, and a slice
	// takes a length of 0, so [2][]i32 has lengths {2, 0}.
	arrDeclCount := len(elt.Lengths) - 1
	// looping declaration specifiers
	for _, spec := range elt.DeclarationSpecifiers {
		switch spec {
		case opcodetable.DeclarationPointer:
			typ = "*" + typ
		case opcodetable.DeclarationDeref:
			typ = typ[1:]
		case opcodetable.DeclarationArray:
			if arrDeclCount >= 0 {
				typ = fmt.Sprintf("[%d]%s", elt.Lengths[arrDeclCount], typ)
			} else {
				typ = "[?]" + typ
			}
			arrDeclCount--
		case opcodetable.DeclarationSlice:
			typ = "[]" + typ
			arrDeclCount--
		case opcodetable.DeclarationIndexing:
		default:
			// base type
			if elt.StructType != nil {
				// then it's struct type
				typ += prgrm.CXProgramNameText(elt.StructType.Name)
			} else {
				if elt.Type == valuetypes.POINTER {
					typ += elt.PointerTargetType.Name()
				} else {
					// then it's basic type
					typ += elt.Type.Name()
				}

				// If it's a function, let's add the inputs and outputs.
				if elt.Type == valuetypes.FUNC {
					// if elt.IsLocalDeclaration {
					// Then it's a local variable, which can be assigned to a
					// lambda function, for example.
					// typ += formatParameters(prgrm, prgrm.IndexArgsToPointerArgsConvert(elt.Inputs))
					// typ += formatParameters(prgrm, prgrm.IndexArgsToPointerArgsConvert(elt.Outputs))
					// } else {
					// Then it refers to a named function defined in a package.
					// OBJMODEL: state.CXPackageMng.CXPackageGet(gid), phase 5 #362.
					// Now an arena getter, site S0510.
					pkg, err := prgrm.PackageFromArrayGet(arg.Package)
					if err != nil {
						prgrm.CXProgramCompileErrorAddDebug(CompileErrorCodeMessage, elt.ArgDetails, CompileErrorOperands{prgrm.CXProgramCompileErrorText(err.Error())})
						return typ
					}

					fn, err := pkg.FunctionGet(prgrm, elt.Name)
					if err == nil {
						// Adding list of inputs and outputs types.
						typ += formatParameters(prgrm, fn.InputsGet(prgrm))
						typ += formatParameters(prgrm, fn.OutputsGet(prgrm))
					}
					// }
				}
			}
		}
	}
	return typ

}

// SignatureStringOfStruct returns the signature string of a struct.
func SignatureStringOfStruct(prgrm *CXProgram, s *CXStruct) string {
	fields := ""
	for _, typeSignatureIdx := range s.Fields {
		// OBJMODEL: state.CXTypeSignatureMng.CXTypeSignatureGet(gid), phase 5 #332.
		// Now an arena getter, site S0511.
		typeSignature := prgrm.CXTypeSignatureFromArrayGet(typeSignatureIdx)
		fields += fmt.Sprintf(" %s %s;", prgrm.CXProgramNameText(typeSignature.Name), FormattedTypeGet(prgrm, typeSignature))
	}

	return fmt.Sprintf("%s struct {%s }", prgrm.CXProgramNameText(s.Name), fields)
}

// ArgumentFormattedType is the CX spelling of the type of arg.
func ArgumentFormattedType(prgrm *CXProgram, arg *CXArgument) string {
	return formattedTypeCXArgGet(prgrm, arg)
}
