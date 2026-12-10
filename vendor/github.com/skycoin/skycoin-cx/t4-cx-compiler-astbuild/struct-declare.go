package astbuild

import (
	"sort"

	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
	"github.com/skycoin/skycoin-cx/t1-cx-core-opcodetable"
	stringpool "github.com/skycoin/skycoin-cx/t2-cx-core-stringpool"
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
)

// StructDeclare takes a name of a struct and a slice of fields representing
// the members and adds the struct to the package.
//
// Input arguments description:
//
//		prgrm - a CXProgram that contains all the data and arrays of the program.
//		structName - name of the struct to declare.
//	 structFields - fields of the struct to be added.
//	 file, line, column - the position of the name. Both passes declare each
//				   struct, and a struct of the package declared at another
//				   position is a redeclaration.
func StructDeclare(prgrm *ast.CXProgram, structName ast.CXNameText, structFields []*ast.CXArgument, file ast.SourceFileGid, line int, column int) {
	// Make sure we are inside a package.
	pkg, err := prgrm.CurrentPackageGet()
	if err != nil {
		// FIXME: Should give a relevant error message
		CompileErrorStatementFailureAdd(prgrm, err)
		return
	}

	// Make sure a struct with the same name is not yet defined.
	strct, err := prgrm.StructGet(prgrm.CXProgramNameIntern(structName), pkg.NameGid)
	if err != nil {
		// FIXME: Should give a relevant error message
		CompileErrorStatementFailureAdd(prgrm, err)
		return
	}

	if strct.FileLine != 0 && (strct.FileName != file || strct.FileLine != line || strct.FileColumn != column) {
		prgrm.CXProgramCompileErrorAddPosition(ast.CompileErrorCodeRedeclaredBlock, file, line, column, ast.CompileErrorOperands{int64(strct.NameGid), int64(strct.FileName), int64(strct.FileLine), int64(strct.FileColumn)})
		for _, field := range structFields {
			prgrm.CXArgBuilderRelease(field)
		}
		return
	}
	strct.FileName, strct.FileLine, strct.FileColumn = file, line, column

	// OBJMODEL: state.CXTypeSignatureMng.CXTypeSignatureRelease(gid), phase 4 #331.
	// Now a dropped object, site S1208.
	strct.Fields = nil
	var structSizeBytes valuetypes.Pointer
	for _, field := range structFields {
		fieldSizeBytes, fits := declarationArgSize(field)
		if !fits || !declarationSizeSumFits(structSizeBytes, fieldSizeBytes) {
			prgrm.CXProgramCompileErrorAddDebug(ast.CompileErrorCodeDeclarationTooLarge, field.ArgDetails, ast.CompileErrorOperands{int64(field.NameGid)})
			prgrm.CXArgBuilderRelease(field)
		} else if _, err := strct.FieldGet(prgrm, field.NameGid); err == nil {
			prgrm.CXProgramCompileErrorAddDebug(ast.CompileErrorCodeStructFieldMultiplyDefined, field.ArgDetails, ast.CompileErrorOperands{int64(field.NameGid)})
			prgrm.CXArgBuilderRelease(field)
		} else if inner := declareStructArgValueStruct(field); inner != nil && declareStructContains(prgrm, inner, strct) {
			prgrm.CXProgramCompileErrorAddDebug(ast.CompileErrorCodeStructRecursive, field.ArgDetails, ast.CompileErrorOperands{int64(strct.NameGid)})
			prgrm.CXArgBuilderRelease(field)
		} else {
			structSizeBytes += fieldSizeBytes
			strct.FieldAdd(prgrm, field)
		}
	}
}

// declareStructArgValueStruct returns the struct arg holds as a plain value,
// or nil for no struct or one behind a pointer, slice or array (issue-233).
func declareStructArgValueStruct(arg *ast.CXArgument) *ast.CXStruct {
	for _, decl := range arg.DeclarationSpecifiers {
		if decl == opcodetable.DeclarationPointer || decl == opcodetable.DeclarationSlice || decl == opcodetable.DeclarationArray {
			return nil
		}
	}
	return arg.StructType
}

// declareStructContains reports whether a value of strct holds target by
// value. Declared structs never hold themselves, so the walk ends.
func declareStructContains(prgrm *ast.CXProgram, strct *ast.CXStruct, target *ast.CXStruct) bool {
	if strct == target {
		return true
	}
	for _, fieldIdx := range strct.Fields {
		field := prgrm.CXTypeSignatureFromArrayGet(fieldIdx)
		var inner *ast.CXStruct
		switch field.Type {
		case ast.TypeStruct:
			inner = prgrm.CXTypeSignatureStructFromArrayGet(field.Meta).StructType
		case ast.TypeCXArgumentDeprecate:
			inner = declareStructArgValueStruct(prgrm.CXArgFromArrayGet(ast.CXArgumentIndex(field.Meta)))
		}
		if inner != nil && declareStructContains(prgrm, inner, target) {
			return true
		}
	}
	return false
}

// packageDeclaration is the name and position of a type, function or global.
type packageDeclaration struct {
	packageName stringpool.StringGid
	file        ast.SourceFileGid
	line        int
	column      int
}

// PackageRedeclarationCheck records each name that pkg declares as two of a
// type, a function and a global, at the later declaration. A second
// declaration of the same kind is recorded where it is declared.
func PackageRedeclarationCheck(prgrm *ast.CXProgram, pkg *ast.CXPackage) {
	var declarations []packageDeclaration
	for _, strctIdx := range pkg.Structs {
		strct := prgrm.StructFromArrayGet(strctIdx)
		declarations = append(declarations, packageDeclaration{strct.NameGid, strct.FileName, strct.FileLine, strct.FileColumn})
	}
	methods := make(map[ast.CXFunctionGid]bool, len(pkg.Methods))
	for _, fnIdx := range pkg.Methods {
		methods[fnIdx] = true
	}
	for _, fnIdx := range pkg.Functions {
		if !methods[fnIdx] {
			fn := prgrm.CxIrState.CXFunctionMng.CXFunctionGet(fnIdx)
			declarations = append(declarations, packageDeclaration{fn.NameGid, fn.FileName, fn.FileLine, fn.FileColumn})
		}
	}
	for _, glblIdx := range pkg.Globals.Fields {
		glbl := prgrm.CXTypeSignatureFromArrayGet(glblIdx)
		file, line, column := ast.CXArgumentDebugPosition(prgrm, glbl.ArgDetails)
		declarations = append(declarations, packageDeclaration{glbl.NameGid, file, line, column})
	}
	sort.Slice(declarations, func(left, right int) bool {
		a, b := &declarations[left], &declarations[right]
		if a.file != b.file {
			return a.file < b.file
		}
		if a.line != b.line {
			return a.line < b.line
		}
		return a.column < b.column
	})
	first := make(map[stringpool.StringGid]int, len(declarations))
	for index, declaration := range declarations {
		if declaration.line <= 0 {
			continue
		}
		other, ok := first[declaration.packageName]
		if !ok {
			first[declaration.packageName] = index
			continue
		}
		prev := &declarations[other]
		prgrm.CXProgramCompileErrorAddPosition(ast.CompileErrorCodeRedeclaredBlock, declaration.file, declaration.line, declaration.column, ast.CompileErrorOperands{int64(declaration.packageName), int64(prev.file), int64(prev.line), int64(prev.column)})
	}
}

// StructSizesResolve gives the structs and globals of packages the sizes of
// the struct types declared after them. Pass one sizes a struct type where it
// is used, so a type declared later counted as empty and a global got too
// little memory, skycoin-cx#727. Pass two declares the structs again.
func StructSizesResolve(prgrm *ast.CXProgram, packages []*ast.CXPackage) {
	resolved := make(map[*ast.CXStruct]bool)
	for _, pkg := range packages {
		// pkg.Structs is a map, so the structs go in the order they were added.
		strctIdxs := make([]ast.CXStructIndex, 0, len(pkg.Structs))
		for _, strctIdx := range pkg.Structs {
			strctIdxs = append(strctIdxs, strctIdx)
		}
		sort.Slice(strctIdxs, func(left, right int) bool { return strctIdxs[left] < strctIdxs[right] })
		for _, strctIdx := range strctIdxs {
			structSizeResolve(prgrm, prgrm.StructFromArrayGet(strctIdx), resolved)
		}
	}
	for _, pkg := range packages {
		for _, glblIdx := range pkg.Globals.Fields {
			structGlobalStorageResolve(prgrm, pkg, prgrm.CXTypeSignatureFromArrayGet(glblIdx), resolved)
		}
	}
}

// structSizeResolve sizes the fields of strct from the structs they hold,
// which it resolves first. resolved is false for a struct whose fields are
// being resolved and true once they are.
func structSizeResolve(prgrm *ast.CXProgram, strct *ast.CXStruct, resolved map[*ast.CXStruct]bool) {
	if strct == nil {
		return
	}
	if _, seen := resolved[strct]; seen {
		return
	}
	resolved[strct] = false
	for _, fieldIdx := range strct.Fields {
		field := prgrm.CXTypeSignatureFromArrayGet(fieldIdx)
		switch field.Type {
		case ast.TypeStruct:
			structSizeResolve(prgrm, prgrm.CXTypeSignatureStructFromArrayGet(field.Meta).StructType, resolved)
		case ast.TypeCXArgumentDeprecate:
			structArgSizeResolve(prgrm, prgrm.CXArgFromArrayGet(ast.CXArgumentIndex(field.Meta)), resolved)
		default:
			continue
		}
		// The signature of a field holds its size in Offset.
		field.Offset = field.SizeGet(prgrm, false)
	}
	resolved[strct] = true
}

// structArgSizeResolve gives arg, a value, array or slice of a struct, the
// size of its resolved struct. A pointer keeps the size of a pointer. A struct
// that holds itself, through a slice or an array as issue-233 does, keeps the
// size pass one gave it.
func structArgSizeResolve(prgrm *ast.CXProgram, arg *ast.CXArgument, resolved map[*ast.CXStruct]bool) {
	if arg.StructType == nil {
		return
	}
	for _, decl := range arg.DeclarationSpecifiers {
		if decl == opcodetable.DeclarationPointer {
			return
		}
	}
	structSizeResolve(prgrm, arg.StructType, resolved)
	if resolved[arg.StructType] {
		arg.SizeBytes = arg.StructType.StructSizeGet(prgrm)
	}
}

// structGlobalStorageResolve moves the global glbl of pkg to new zeroed
// memory when its resolved struct type needs more than pass one gave it.
// Nothing refers to the old memory before pass two.
func structGlobalStorageResolve(prgrm *ast.CXProgram, pkg *ast.CXPackage, glbl *ast.CXTypeSignature, resolved map[*ast.CXStruct]bool) {
	if glbl.Type != ast.TypeCXArgumentDeprecate {
		return
	}
	arg := prgrm.CXArgFromArrayGet(ast.CXArgumentIndex(glbl.Meta))
	if arg.StructType == nil || !arg.Offset.Valid() {
		return
	}
	given, _ := declarationArgSize(arg)
	structArgSizeResolve(prgrm, arg, resolved)
	needed, fits := declarationArgSize(arg)
	if needed <= given {
		return
	}
	if !fits || !declarationSizeSumFits(prgrm.Data.StartsAt+prgrm.Data.SizeBytes, needed) {
		prgrm.CXProgramCompileErrorAddDebug(ast.CompileErrorCodeDeclarationTooLarge, arg.ArgDetails, ast.CompileErrorOperands{int64(arg.NameGid)})
		return
	}
	currentPackage := prgrm.CurrentPackage
	prgrm.CurrentPackage = ast.CXPackageIndex(pkg.Index)
	storage := PrimaryWrite(prgrm, arg.Type, make([]byte, needed), true)
	prgrm.CurrentPackage = currentPackage
	arg.Offset = storage.Offset
	if glbl.Offset.Valid() {
		glbl.Offset = storage.Offset
	}
	prgrm.CXArgBuilderRelease(storage)
}
