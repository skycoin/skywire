package astbuild

import (
	"math/bits"

	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
	"github.com/skycoin/skycoin-cx/t1-cx-core-opcodetable"
	stringpool "github.com/skycoin/skycoin-cx/t2-cx-core-stringpool"
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
)

// DeclarationSpecifiers is called to build a type of a variable or parameter.
//
// It is called repeatedly while the type is parsed.
//
// Returns the new type build from `declSpec` and `opTyp`.
//
// Input arguments description:
//
//	declSpec:     The incoming type
//	arrayLengths: The lengths of the array if `opTyp` = cxcore.DeclarationArray
//	opTyp:        The type of modification to `declSpec` (array of, pointer to, ...)
func DeclarationSpecifiers(declSpec *ast.CXArgument, arrayLengths []valuetypes.Pointer, opTyp int) *ast.CXArgument {
	switch opTyp {
	case opcodetable.DeclarationPointer:
		declSpec.DeclarationSpecifiers = append(declSpec.DeclarationSpecifiers, opcodetable.DeclarationPointer)
		declSpec.SizeBytes = valuetypes.PointerSizeBytes

		if declSpec.Type == valuetypes.STR || declSpec.StructType != nil {
			declSpec.PointerTargetType = declSpec.Type
			declSpec.Type = valuetypes.POINTER
		}

		return declSpec
	case opcodetable.DeclarationArray:
		for range arrayLengths {
			declSpec.DeclarationSpecifiers = append(declSpec.DeclarationSpecifiers, opcodetable.DeclarationArray)
		}
		// Lengths are outermost first, as written: [2][3]i32 is {2, 3}.
		arg := declSpec
		arg.Lengths = append(append([]valuetypes.Pointer{}, arrayLengths...), arg.Lengths...)

		return arg
	case opcodetable.DeclarationSlice:
		arg := declSpec
		arg.DeclarationSpecifiers = append(arg.DeclarationSpecifiers, opcodetable.DeclarationSlice)
		arg.Lengths = append([]valuetypes.Pointer{0}, arg.Lengths...)

		return arg
	case opcodetable.DeclarationBasic:
		arg := declSpec

		return arg
	case opcodetable.DeclarationFunc:
		// A function type, func (i32) (bool), whose value is the
		// CXFunctionGid of a function as an i64, skycoin-cx#895. Its
		// specifier replaces the basic one TypeSet gave it.
		if last := len(declSpec.DeclarationSpecifiers) - 1; last >= 0 && declSpec.DeclarationSpecifiers[last] == opcodetable.DeclarationBasic {
			declSpec.DeclarationSpecifiers = declSpec.DeclarationSpecifiers[:last]
		}
		declSpec.DeclarationSpecifiers = append(declSpec.DeclarationSpecifiers, opcodetable.DeclarationFunc)
		declSpec.SizeBytes = valuetypes.FUNC.Size()
		return declSpec
	}

	return nil
}

// DeclarationSpecifiersBasic() returns a type specifier created from one of the builtin types.
func DeclarationSpecifiersBasic(prgrm *ast.CXProgram, typeCode valuetypes.Code) *ast.CXArgument {
	_, arg := ast.ArgumentMake(prgrm, stringpool.StringGidNil, CurrentFile, LineNo)
	arg.TypeSet(typeCode)
	return DeclarationSpecifiers(arg, []valuetypes.Pointer{0}, opcodetable.DeclarationBasic)
}

// DeclarationSpecifiersStruct() declares a struct. The errors of a missing
// struct or package are at currentFile, lineNo and column, where the type
// name starts, or at the token the parser is at for a column of 0.
func DeclarationSpecifiersStruct(prgrm *ast.CXProgram, ident ast.CXNameText, pkgName ast.CXNameText,
	external bool, currentFile ast.SourceFileGid, lineNo int, column int) *ast.CXArgument {
	pkg, err := prgrm.CurrentPackageGet()
	if err != nil {
		CompileErrorStatementFailureAdd(prgrm, err)
		return nil
	}
	if column == 0 {
		column = prgrm.CXProgramCompileErrorColumn(currentFile, lineNo)
	}

	identGid := prgrm.CXProgramNameIntern(ident)
	var strct *ast.CXStruct
	if external {
		// custom type in an imported package
		imp, err := pkg.ImportGet(prgrm, prgrm.CXProgramNameIntern(pkgName))
		if err != nil {
			prgrm.CXProgramCompileErrorAddPosition(ast.CompileErrorCodeText, currentFile, lineNo, column, ast.CompileErrorOperands{ast.CompileErrorOperandIntern(prgrm, err.Error())})

			return declarationSpecifiersMissing(prgrm, currentFile, lineNo)
		}

		strct, err = prgrm.StructGet(identGid, imp.NameGid)
		if err != nil {
			// A package whose import failed has no types, and its import is the
			// error. Its uses report nothing more.
			if prgrm.CXProgramImportFailed(imp.NameGid) {
				return declarationSpecifiersMissing(prgrm, currentFile, lineNo)
			}
			prgrm.CXProgramCompileErrorAddPosition(ast.CompileErrorCodeText, currentFile, lineNo, column, ast.CompileErrorOperands{ast.CompileErrorOperandIntern(prgrm, err.Error())})

			return declarationSpecifiersMissing(prgrm, currentFile, lineNo)
		}
	} else {
		// custom type in the current package, or one an import into scope brings in
		strct, err = prgrm.StructGet(identGid, pkg.NameGid)
		if err != nil {
			if scopedStruct := importScopedStruct(prgrm, pkg, currentFile, identGid); scopedStruct != nil {
				strct, err = scopedStruct, nil
			}
		}
		if err != nil {
			prgrm.CXProgramCompileErrorAddPosition(ast.CompileErrorCodeText, currentFile, lineNo, column, ast.CompileErrorOperands{ast.CompileErrorOperandIntern(prgrm, err.Error())})

			return declarationSpecifiersMissing(prgrm, currentFile, lineNo)
		}
	}

	_, arg := ast.ArgumentMake(prgrm, stringpool.StringGidNil, currentFile, lineNo)
	arg.Type = valuetypes.STRUCT
	arg.StructType = strct
	arg.SizeBytes = strct.StructSizeGet(prgrm)
	arg.Package = ast.CXPackageIndex(pkg.Index)
	arg.DeclarationSpecifiers = append(arg.DeclarationSpecifiers, opcodetable.DeclarationStruct)

	return arg
}

// declarationSpecifiersMissing stands in for a type that does not exist, after
// its error. The variables of the type are declared types.INVALID, so their
// uses report nothing more.
func declarationSpecifiersMissing(prgrm *ast.CXProgram, currentFile ast.SourceFileGid, lineNo int) *ast.CXArgument {
	placeholder := declarationSpecifiersPlaceholder(prgrm, currentFile, lineNo)
	placeholder.Type = valuetypes.INVALID
	return placeholder
}

// declarationSpecifiersPlaceholder stands in for a type that failed to resolve
// after its compile error is recorded, so parsing goes on without a nil.
func declarationSpecifiersPlaceholder(prgrm *ast.CXProgram, currentFile ast.SourceFileGid, lineNo int) *ast.CXArgument {
	_, arg := ast.ArgumentMake(prgrm, stringpool.StringGidNil, currentFile, lineNo)
	arg.TypeSet(valuetypes.UNDEFINED)
	arg.SizeBytes = 0
	return arg
}

// declarationSizeLimit caps a declaration, a frame and the data segment at the
// range of 32 bit pointers, so offsets never wrap in either build.
const declarationSizeLimit = uint64(valuetypes.MaxUint32)

// declarationArgSize returns the bytes a declaration of arg takes, and false
// when they pass declarationSizeLimit. It follows ast.ArgSizeGet.
func declarationArgSize(arg *ast.CXArgument) (valuetypes.Pointer, bool) {
	// The last specifier is the outermost, so [3]*i32 is an array of pointers.
	for i := len(arg.DeclarationSpecifiers) - 1; i >= 0; i-- {
		switch arg.DeclarationSpecifiers[i] {
		case opcodetable.DeclarationArray:
			total, lengths := uint64(arg.SizeBytes), arg.Lengths
			if direct, behind := arg.DirectDimensions(); behind {
				total, lengths = uint64(valuetypes.PointerSizeBytes), lengths[:direct]
			} else if dims := arg.ArraySliceDimensions(); dims > 0 {
				total, lengths = uint64(valuetypes.PointerSizeBytes), lengths[:dims]
			}
			for _, elementCount := range lengths {
				high, low := bits.Mul64(total, uint64(elementCount))
				if high != 0 || low > declarationSizeLimit {
					return 0, false
				}
				total = low
			}
			return valuetypes.Pointer(total), true
		case opcodetable.DeclarationPointer:
			return arg.SizeBytes, true
		case opcodetable.DeclarationSlice:
			return valuetypes.PointerSizeBytes, true
		}
	}
	return arg.SizeBytes, uint64(arg.SizeBytes) <= declarationSizeLimit
}

// declarationSizeSumFits reports whether sizeBytes more after used stay
// within declarationSizeLimit.
func declarationSizeSumFits(used valuetypes.Pointer, sizeBytes valuetypes.Pointer) bool {
	return uint64(used)+uint64(sizeBytes) <= declarationSizeLimit
}
