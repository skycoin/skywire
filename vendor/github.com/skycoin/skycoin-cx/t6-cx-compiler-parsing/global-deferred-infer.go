package parsing

import (
	"bytes"
	"strconv"
	"strings"

	valuetypes "github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
	opcodetable "github.com/skycoin/skycoin-cx/t1-cx-core-opcodetable"
	stringpool "github.com/skycoin/skycoin-cx/t2-cx-core-stringpool"
	ast "github.com/skycoin/skycoin-cx/t3-cx-core-ast"
	astbuild "github.com/skycoin/skycoin-cx/t4-cx-compiler-astbuild"
	fullparsing "github.com/skycoin/skycoin-cx/t5-cx-compiler-fullparsing" // thin: only Identifiers; no depth gain
)

// globalsDeferredInfer gives each global pass one deferred from index from on
// the type of its value, as Go does
// (https://go.dev/ref/spec#Variable_declarations). The functions and the
// other globals are declared, and a global whose value names another deferred
// global is typed after it. A cycle among them is an initialization cycle
// (https://go.dev/ref/spec#Package_initialization).
func globalsDeferredInfer(prgrm *ast.CXProgram, sources []string, fileNames []ast.CXSourceFilePathText, from int) {
	deferred := append([]ast.GlobalDeferred(nil), prgrm.CxIrState.CxIrStateGlobalsDeferred[from:]...)
	prgrm.CxIrState.CxIrStateGlobalsDeferred = prgrm.CxIrState.CxIrStateGlobalsDeferred[:from]
	if len(deferred) == 0 {
		return
	}

	sourceOf := make(map[ast.SourceFileGid]string, len(sources))
	for i, source := range sources {
		file := ast.SourceFileGidNil
		if i < len(fileNames) {
			file = prgrm.CXProgramSourceFileIntern(fileNames[i])
		}
		sourceOf[file] = source
	}

	byName := make(map[globalDeferredKey]int, len(deferred))
	for i := range deferred {
		byName[globalDeferredKeyOf(prgrm, &deferred[i])] = i
	}
	texts := make([]string, len(deferred))
	dependencies := make([][]int, len(deferred))
	for i := range deferred {
		texts[i] = globalDeferredText(sourceOf[deferred[i].GlobalDeferredFile], &deferred[i])
		pkg, err := prgrm.PackageFromArrayGet(deferred[i].GlobalDeferredPackage)
		if err != nil {
			continue
		}
		for _, reference := range fullparsing.Identifiers(texts[i]) {
			if j, found := byName[globalDeferredReferenceKey(prgrm, pkg, deferred[i].GlobalDeferredFile, reference)]; found {
				dependencies[i] = append(dependencies[i], j)
			}
		}
	}

	const (
		visitNew = iota
		visitOpen
		visitDone
	)
	visits := make([]int, len(deferred))
	failed := make([]bool, len(deferred))
	var open []int
	var visit func(i int)
	visit = func(i int) {
		visits[i] = visitOpen
		open = append(open, i)
		for _, j := range dependencies[i] {
			switch visits[j] {
			case visitNew:
				visit(j)
			case visitOpen:
				start := len(open) - 1
				for open[start] != j {
					start--
				}
				cycle := open[start:]
				globalsCycleReport(prgrm, deferred, cycle)
				for _, k := range cycle {
					failed[k] = true
				}
			}
			if failed[j] {
				failed[i] = true
			}
		}
		open = open[:len(open)-1]
		visits[i] = visitDone
		globalDeferredDeclare(prgrm, &deferred[i], texts[i], failed[i])
	}
	for i := range deferred {
		if visits[i] == visitNew {
			visit(i)
		}
	}
}

// globalDeferredText is the text of the value of deferred in source.
func globalDeferredText(source string, deferred *ast.GlobalDeferred) string {
	start := sourceOffset(source, deferred.GlobalDeferredStartLine, deferred.GlobalDeferredStartColumn)
	end := sourceOffset(source, deferred.GlobalDeferredEndLine, deferred.GlobalDeferredEndColumn)
	if start < 0 || end < start {
		return ""
	}
	return source[start:end]
}

// sourceOffset is the byte offset of line and column, both from 1, in source,
// or -1. A column counts bytes, as the lexers do.
func sourceOffset(source string, line int, column int) int {
	offset := 0
	for ; line > 1; line-- {
		next := strings.IndexByte(source[offset:], '\n')
		if next < 0 {
			return -1
		}
		offset += next + 1
	}
	offset += column - 1
	if offset > len(source) {
		return len(source)
	}
	return offset
}

// globalsCycleReport records the initialization cycle of the deferred globals
// cycle, each of which refers to the next and the last to the first, at the
// first.
func globalsCycleReport(prgrm *ast.CXProgram, deferred []ast.GlobalDeferred, cycle []int) {
	globalNames := make([]string, len(cycle))
	for i, index := range cycle {
		globalNames[i] = globalsCycleName(prgrm, deferred[cycle[0]].GlobalDeferredPackage, globalDeferredKeyOf(prgrm, &deferred[index]))
	}
	first := prgrm.CXArgGet(deferred[cycle[0]].GlobalDeferredDeclarator)
	file, line, column := ast.CXArgumentDebugPosition(prgrm, first.ArgDetails)
	prgrm.CXProgramCompileErrorAddPosition(ast.CompileErrorCodeInitializationCycle, file, line, column, ast.CompileErrorOperands{int64(first.NameGid), ast.CompileErrorOperandIntern(prgrm, globalsCycleText(globalNames))})
}

// globalsCycleName is the name of the global of key in the error of a cycle
// that starts in the package first, with its package when it is another.
func globalsCycleName(prgrm *ast.CXProgram, first ast.CXPackageIndex, key globalDeferredKey) string {
	globalName := string(prgrm.CXProgramNameText(key.globalDeferredKeyName))
	if key.globalDeferredKeyPackage == first {
		return globalName
	}
	pkg, err := prgrm.PackageFromArrayGet(key.globalDeferredKeyPackage)
	if err != nil {
		return globalName
	}
	return string(prgrm.CXProgramNameText(pkg.NameGid)) + "." + globalName
}

// globalsCycleText is the chain of references of the cycle of the globals
// globalNames, as Go prints it.
func globalsCycleText(globalNames []string) string {
	if len(globalNames) == 1 {
		return globalNames[0] + " refers to itself"
	}
	chain := make([]string, len(globalNames))
	for i, globalName := range globalNames {
		chain[i] = globalName + " refers to " + globalNames[(i+1)%len(globalNames)]
	}
	return strings.Join(chain, ", ")
}

// globalDeferredDeclare declares the global of deferred with the type of its
// value text, or with types.INVALID after an error. Its uses then report
// nothing more.
func globalDeferredDeclare(prgrm *ast.CXProgram, deferred *ast.GlobalDeferred, text string, failed bool) {
	pkg, err := prgrm.PackageFromArrayGet(deferred.GlobalDeferredPackage)
	if err != nil {
		astbuild.CompileErrorStatementFailureAdd(prgrm, err)
		return
	}
	declarator := prgrm.CXArgGet(deferred.GlobalDeferredDeclarator)
	var spec *ast.CXArgument
	if !failed {
		var reported bool
		spec, reported = globalDeferredType(prgrm, pkg, deferred, text)
		if spec == nil && !reported && !globalsInvalidNamed(prgrm, pkg, deferred.GlobalDeferredFile, text) {
			file, line, column := ast.CXArgumentDebugPosition(prgrm, declarator.ArgDetails)
			prgrm.CXProgramCompileErrorAddPosition(ast.CompileErrorCodeGlobalTypeUnknown, file, line, column, ast.CompileErrorOperands{int64(declarator.NameGid)})
		}
	}
	currentPackage := prgrm.CurrentPackage
	prgrm.CurrentPackage = ast.CXPackageIndex(pkg.Index)
	if spec == nil {
		spec = astbuild.DeclarationSpecifiersBasic(prgrm, valuetypes.INVALID)
	}
	astbuild.GlobalInPackageDeclare(prgrm, pkg, declarator, spec, nil, false)
	prgrm.CurrentPackage = currentPackage
	prgrm.CxIrState.CxIrStateMngGrowBoundary(prgrm.ProgramStderrWriterOf())
}

// globalsInvalidNamed reports whether text, in file of pkg, names a global
// whose type is invalid, whose error is recorded.
func globalsInvalidNamed(prgrm *ast.CXProgram, pkg *ast.CXPackage, file ast.SourceFileGid, text string) bool {
	for _, reference := range fullparsing.Identifiers(text) {
		glbl := globalsKeyGlobal(prgrm, globalDeferredReferenceKey(prgrm, pkg, file, reference))
		if glbl != nil && glbl.Type == ast.TypeAtomic && valuetypes.Code(glbl.Meta) == valuetypes.INVALID {
			return true
		}
	}
	return false
}

// globalDeferredType is the type spec of the value text of deferred, which it
// compiles as the value of a short declaration in a function made for it. The
// function and its expressions are dropped, and pass two compiles the value
// again in the init function. It keeps the errors of the value, which pass two
// does not record again. It returns nil and whether the value had errors when
// the value has no type a global can take.
func globalDeferredType(prgrm *ast.CXProgram, pkg *ast.CXPackage, deferred *ast.GlobalDeferred, text string) (*ast.CXArgument, bool) {
	if text == "" {
		return nil, false
	}
	functionName := globalsUnusedName(prgrm, "cxGlobalInitializer", text, func(functionNameGid stringpool.StringGid) bool {
		_, found := pkg.Functions[functionNameGid]
		return found
	})
	valueName := globalsUnusedName(prgrm, "cxGlobalValue", text, nil)

	errorList := &prgrm.CxIrState.CompileErrorList
	records := len(errorList.CompileErrorListRecords)
	compileFailed := errorList.CompileErrorListFailed
	functionsLive := prgrm.CXProgramFunctionLiveSlots()
	atomicOps := len(prgrm.CXAtomicOps)
	currentFile, lineNo, lineText := astbuild.CurrentFile, astbuild.LineNo, astbuild.LineText
	currentPackage := prgrm.CurrentPackage
	currentFunction := pkg.CurrentFunction
	temporaryVariableCounter := astbuild.TemporaryVariableCounter

	astbuild.CurrentFile = deferred.GlobalDeferredFile
	prgrm.CurrentPackage = ast.CXPackageIndex(pkg.Index)
	_, fn := ast.FunctionMake(prgrm, functionName, deferred.GlobalDeferredFile, 0)
	fnIdx := pkg.FunctionAdd(prgrm, fn)
	astbuild.ScopeGlobalsInitializer = true
	Passtwo(bytes.NewBufferString(globalDeferredSource(prgrm, pkg, deferred, text, functionName, valueName)))
	astbuild.ScopeGlobalsInitializer = false

	spec := globalValueSpec(prgrm, prgrm.CxIrState.CXFunctionMng.CXFunctionGet(fnIdx), valueName)
	// An error of the declaration made for the value leaves the spec unusable.
	failed := len(errorList.CompileErrorListRecords) > records
	reported := globalDeferredErrorsKeep(prgrm, deferred, records, functionName, valueName)

	delete(pkg.Functions, functionName)
	if !reported {
		errorList.CompileErrorListFailed = compileFailed
	}
	prgrm.CXProgramFunctionReleaseNew(functionsLive)
	prgrm.CXAtomicOps = prgrm.CXAtomicOps[:atomicOps]
	astbuild.CurrentFile, astbuild.LineNo, astbuild.LineText = currentFile, lineNo, lineText
	prgrm.CurrentPackage = currentPackage
	pkg.CurrentFunction = currentFunction
	astbuild.TemporaryVariableCounter = temporaryVariableCounter
	if failed {
		return nil, reported
	}
	return spec, false
}

// globalsUnusedName is a name that starts with namePrefix, is not in text and
// is not taken.
func globalsUnusedName(prgrm *ast.CXProgram, namePrefix ast.CXNameText, text string, taken func(stringpool.StringGid) bool) stringpool.StringGid {
	candidateName := namePrefix
	for i := 1; ; i++ {
		if !strings.Contains(text, string(candidateName)) {
			gid := prgrm.CXProgramNameIntern(candidateName)
			if taken == nil || !taken(gid) {
				return gid
			}
		}
		candidateName = namePrefix + ast.CXNameText(strconv.Itoa(i))
	}
}

// globalDeferredSource is a file of the package of deferred with the function
// functionName, whose body declares valueName := text. The text keeps its
// line and column, so its uses are not taken for a declaration.
func globalDeferredSource(prgrm *ast.CXProgram, pkg *ast.CXPackage, deferred *ast.GlobalDeferred, text string, functionName stringpool.StringGid, valueName stringpool.StringGid) string {
	var file strings.Builder
	file.WriteString("package ")
	file.Write(prgrm.CXProgramNameBytes(pkg.NameGid))
	file.WriteString("; func ")
	file.Write(prgrm.CXProgramNameBytes(functionName))
	file.WriteString("() {")
	line := deferred.GlobalDeferredStartLine
	if line < 2 {
		line = 2
	}
	for i := 2; i < line; i++ {
		file.WriteByte('\n')
	}
	names := string(prgrm.CXProgramNameText(valueName))
	if deferred.GlobalDeferredResults > 1 {
		// var a, b = f() takes one of the results of f.
		results := make([]string, deferred.GlobalDeferredResults)
		for i := range results {
			results[i] = names + "Other" + strconv.Itoa(i)
		}
		results[deferred.GlobalDeferredResult] = names
		names = strings.Join(results, ", ")
	}
	file.WriteString(" " + names + " :=\n")
	file.WriteString(strings.Repeat(" ", deferred.GlobalDeferredStartColumn-1))
	file.WriteString(text)
	file.WriteString("\n}\n")
	return file.String()
}

// globalValueSpec is the type spec of the local valueName that fn declares,
// or nil when it has no type a global can take. A local in a block has the
// name n:valueName.
func globalValueSpec(prgrm *ast.CXProgram, fn *ast.CXFunction, valueName stringpool.StringGid) *ast.CXArgument {
	valueNameBytes := prgrm.CXProgramNameBytes(valueName)
	for _, expr := range fn.Expressions {
		if expr.Type == ast.CXOperationTypeLine {
			continue
		}
		op := &prgrm.CXAtomicOps[expr.Index]
		for _, output := range op.OutputsGet(prgrm) {
			sig := prgrm.CXTypeSignatureFromArrayGet(output)
			if text := prgrm.CXProgramNameBytes(sig.NameGid); bytes.Equal(text, valueNameBytes) || len(text) > len(valueNameBytes) && text[len(text)-len(valueNameBytes)-1] == ':' && bytes.HasSuffix(text, valueNameBytes) {
				return globalSpecOfSignature(prgrm, sig)
			}
		}
	}
	return nil
}

// globalSpecOfSignature is the type spec of the type of sig, built as the
// parser builds the spec of the type written out, or nil for a type that
// cannot be written, such as an invalid one.
func globalSpecOfSignature(prgrm *ast.CXProgram, sig *ast.CXTypeSignature) *ast.CXArgument {
	reference := sig.PassBy == opcodetable.PassByReference
	switch sig.Type {
	case ast.TypeAtomic:
		return globalSpecPointer(globalSpecBasic(prgrm, valuetypes.Code(sig.Meta)), reference)
	case ast.TypePointerAtomic:
		return globalSpecPointer(globalSpecBasic(prgrm, valuetypes.Code(sig.Meta)), !sig.Deref)
	case ast.TypeArrayAtomic, ast.TypePointerArrayAtomic:
		array := prgrm.CXTypeSignatureArrayFromArrayGet(sig.Meta)
		spec := globalSpecBasic(prgrm, valuetypes.Code(array.Meta))
		if spec == nil || len(array.Lengths) <= len(array.Indexes) {
			return nil
		}
		spec = astbuild.DeclarationSpecifiers(spec, append([]valuetypes.Pointer(nil), array.Lengths[len(array.Indexes):]...), opcodetable.DeclarationArray)
		if sig.Type == ast.TypePointerArrayAtomic {
			reference = !sig.Deref
		}
		return globalSpecPointer(spec, reference)
	case ast.TypeSliceAtomic, ast.TypePointerSliceAtomic:
		array := prgrm.CXTypeSignatureArrayFromArrayGet(sig.Meta)
		spec := globalSpecBasic(prgrm, valuetypes.Code(array.Meta))
		if spec == nil || len(array.Lengths) <= len(array.Indexes) {
			return nil
		}
		for range array.Lengths[len(array.Indexes):] {
			spec = astbuild.DeclarationSpecifiers(spec, []valuetypes.Pointer{0}, opcodetable.DeclarationSlice)
		}
		if sig.Type == ast.TypePointerSliceAtomic {
			reference = !sig.Deref
		}
		return globalSpecPointer(spec, reference)
	case ast.TypeStruct, ast.TypePointerStruct:
		details := prgrm.CXTypeSignatureStructFromArrayGet(sig.Meta)
		if len(details.Fields) > 0 || details.StructType == nil {
			return nil
		}
		if sig.Type == ast.TypePointerStruct {
			reference = !sig.Deref
		}
		return globalSpecPointer(globalSpecStruct(prgrm, details.StructType), reference)
	case ast.TypeCXArgumentDeprecate:
		return globalSpecOfArgument(prgrm, prgrm.CXArgGet(ast.CXArgumentIndex(sig.Meta)))
	}
	return nil
}

// globalSpecOfArgument is the type spec of the type of the declared local
// arg, or nil.
func globalSpecOfArgument(prgrm *ast.CXProgram, arg *ast.CXArgument) *ast.CXArgument {
	if len(arg.Fields) > 0 || len(arg.Indexes) > 0 || len(arg.DeclarationSpecifiers) == 0 {
		return nil
	}
	var spec *ast.CXArgument
	switch {
	case arg.StructType != nil:
		// A slice of structs has a basic first specifier.
		spec = globalSpecStruct(prgrm, arg.StructType)
	case arg.DeclarationSpecifiers[0] == opcodetable.DeclarationBasic:
		code := arg.Type
		if code == valuetypes.POINTER {
			code = arg.PointerTargetType
		}
		spec = globalSpecBasic(prgrm, code)
	}
	if spec == nil {
		return nil
	}
	arrays := 0
	for _, decl := range arg.DeclarationSpecifiers[1:] {
		switch decl {
		case opcodetable.DeclarationArray:
			arrays++
			spec = astbuild.DeclarationSpecifiers(spec, []valuetypes.Pointer{0}, opcodetable.DeclarationArray)
		case opcodetable.DeclarationSlice:
			spec = astbuild.DeclarationSpecifiers(spec, []valuetypes.Pointer{0}, opcodetable.DeclarationSlice)
		case opcodetable.DeclarationPointer:
			spec = astbuild.DeclarationSpecifiers(spec, nil, opcodetable.DeclarationPointer)
		default:
			return nil
		}
	}
	if len(arg.Lengths) != len(spec.Lengths) {
		return nil
	}
	spec.Lengths = append([]valuetypes.Pointer(nil), arg.Lengths...)
	return spec
}

// globalSpecBasic is the spec of the basic type code, or nil for a type that
// cannot be written.
func globalSpecBasic(prgrm *ast.CXProgram, code valuetypes.Code) *ast.CXArgument {
	switch code {
	case valuetypes.UNDEFINED, valuetypes.INVALID, valuetypes.IDENTIFIER, valuetypes.POINTER, valuetypes.STRUCT, valuetypes.FUNC:
		return nil
	}
	return astbuild.DeclarationSpecifiersBasic(prgrm, code)
}

// globalSpecStruct is the spec of the struct strct, as DeclarationSpecifiersStruct builds it.
func globalSpecStruct(prgrm *ast.CXProgram, strct *ast.CXStruct) *ast.CXArgument {
	if strct == nil {
		return nil
	}
	_, arg := ast.ArgumentMake(prgrm, stringpool.StringGidNil, astbuild.CurrentFile, astbuild.LineNo)
	arg.Type = valuetypes.STRUCT
	arg.StructType = strct
	arg.SizeBytes = strct.StructSizeGet(prgrm)
	arg.Package = prgrm.CurrentPackage
	arg.DeclarationSpecifiers = append(arg.DeclarationSpecifiers, opcodetable.DeclarationStruct)
	return arg
}

// globalSpecPointer is spec, or a pointer to it when pointer is true.
func globalSpecPointer(spec *ast.CXArgument, pointer bool) *ast.CXArgument {
	if spec == nil || !pointer {
		return spec
	}
	return astbuild.DeclarationSpecifiers(spec, nil, opcodetable.DeclarationPointer)
}

// globalDeferredErrorsKeep drops the errors recorded from index records on
// that are not in the value of deferred or that name the function or the
// local made for it, and reports whether any is left.
func globalDeferredErrorsKeep(prgrm *ast.CXProgram, deferred *ast.GlobalDeferred, records int, functionName stringpool.StringGid, valueName stringpool.StringGid) bool {
	errorList := &prgrm.CxIrState.CompileErrorList
	kept := errorList.CompileErrorListRecords[:records]
	countMismatch := false
	for _, record := range errorList.CompileErrorListRecords[records:] {
		if deferred.GlobalDeferredResults > 1 && record.CompileErrorRecordCode == ast.CompileErrorCodeAssignmentCount {
			// The count of var a, b = f() is reported once, at a.
			countMismatch = true
			if deferred.GlobalDeferredResult == 0 {
				record.CompileErrorRecordFile, record.CompileErrorRecordLine, record.CompileErrorRecordColumn = ast.CXArgumentDebugPosition(prgrm, prgrm.CXArgGet(deferred.GlobalDeferredDeclarator).ArgDetails)
				kept = append(kept, record)
			}
			continue
		}
		if !globalsRecordNames(record, functionName, valueName) && record.CompileErrorRecordFile == deferred.GlobalDeferredFile && globalsPositionBefore(deferred.GlobalDeferredStartLine, deferred.GlobalDeferredStartColumn, record.CompileErrorRecordLine, record.CompileErrorRecordColumn) && globalsPositionBefore(record.CompileErrorRecordLine, record.CompileErrorRecordColumn, deferred.GlobalDeferredEndLine, deferred.GlobalDeferredEndColumn) {
			kept = append(kept, record)
		}
	}
	errorList.CompileErrorListRecords = kept
	return len(kept) > records || countMismatch
}

// globalsPositionBefore reports whether line and column are at or before
// otherLine and otherColumn. A column of 0 is anywhere on its line.
func globalsPositionBefore(line int, column int, otherLine int, otherColumn int) bool {
	return line < otherLine || line == otherLine && (column <= otherColumn || column == 0 || otherColumn == 0)
}

// globalsInitializersOrder orders the initializers of the globals in
// SysInitExpressions as Go does
// (https://go.dev/ref/spec#Package_initialization). The globals of a package
// come after those of the packages it imports, whatever order the files have.
// A global comes after the globals its initializer refers to, directly or
// through the functions it calls, and the globals that are ready keep their
// order. A cycle of references is an initialization cycle, recorded here
// unless a global of it is invalid, whose error is recorded.
func globalsInitializersOrder(prgrm *ast.CXProgram) {
	initializers := prgrm.CxIrState.CxIrStateGlobalInitializers
	prgrm.CxIrState.CxIrStateGlobalInitializers = nil
	ordered := make([]ast.CXExpression, 0, len(prgrm.SysInitExpressions))
	next := 0
	var packages []ast.CXPackageIndex
	runs := map[ast.CXPackageIndex][]ast.GlobalInitializer{}
	for _, initializer := range initializers {
		ordered = append(ordered, prgrm.SysInitExpressions[next:initializer.GlobalInitializerStart]...)
		next = initializer.GlobalInitializerEnd
		if _, found := runs[initializer.GlobalInitializerPackage]; !found {
			packages = append(packages, initializer.GlobalInitializerPackage)
		}
		runs[initializer.GlobalInitializerPackage] = append(runs[initializer.GlobalInitializerPackage], initializer)
	}
	functions := map[ast.CXFunctionGid][]globalsInitializerReference{}
	for _, group := range globalsPackageOrder(prgrm, packages) {
		var run []ast.GlobalInitializer
		for _, pkgIdx := range group {
			run = append(run, runs[pkgIdx]...)
		}
		for _, index := range globalsInitializersRunOrder(prgrm, run, functions) {
			ordered = append(ordered, prgrm.SysInitExpressions[run[index].GlobalInitializerStart:run[index].GlobalInitializerEnd]...)
		}
	}
	prgrm.SysInitExpressions = append(ordered, prgrm.SysInitExpressions[next:]...)
}

// globalsInitializersRunOrder returns the order of the initializers of run,
// of one package or of packages that import each other.
func globalsInitializersRunOrder(prgrm *ast.CXProgram, run []ast.GlobalInitializer, functions map[ast.CXFunctionGid][]globalsInitializerReference) []int {
	byName := make(map[globalDeferredKey]int, len(run))
	for i, initializer := range run {
		byName[globalDeferredKey{initializer.GlobalInitializerPackage, initializer.GlobalInitializerName}] = i
		for _, other := range initializer.GlobalInitializerOthers {
			byName[globalDeferredKey{initializer.GlobalInitializerPackage, other}] = i
		}
	}
	dependencies := make([][]globalsInitializerReference, len(run))
	for i, initializer := range run {
		pkg, err := prgrm.PackageFromArrayGet(initializer.GlobalInitializerPackage)
		if err != nil {
			astbuild.CompileErrorStatementFailureAdd(prgrm, err)
			return nil
		}
		for _, reference := range globalsInitializerReferences(prgrm, pkg, prgrm.SysInitExpressions[initializer.GlobalInitializerStart:initializer.GlobalInitializerEnd], functions) {
			if _, found := byName[reference.globalsInitializerReferenceKey]; found {
				dependencies[i] = append(dependencies[i], reference)
			}
		}
	}

	order := make([]int, 0, len(run))
	done := make([]bool, len(run))
	for len(order) < len(run) {
		progress := false
		for i := range run {
			if done[i] {
				continue
			}
			ready := true
			for _, reference := range dependencies[i] {
				if j := byName[reference.globalsInitializerReferenceKey]; !done[j] {
					ready = false
					break
				}
			}
			if ready {
				done[i] = true
				order = append(order, i)
				progress = true
				// The earliest global that is ready goes first.
				break
			}
		}
		if !progress {
			// The globals of the cycle go next, so the others may become ready.
			for _, i := range globalsInitializersCycleReport(prgrm, run, byName, dependencies, done) {
				done[i] = true
				order = append(order, i)
			}
		}
	}
	return order
}

// globalsInitializersCycleReport records a cycle among the initializers of
// run that are not done, at its first global, unless a global of it is
// invalid, and returns the initializers of the cycle.
func globalsInitializersCycleReport(prgrm *ast.CXProgram, run []ast.GlobalInitializer, byName map[globalDeferredKey]int, dependencies [][]globalsInitializerReference, done []bool) []int {
	first := 0
	for done[first] {
		first++
	}
	// Following the first reference that is not done from first ends in a cycle.
	var path []int
	var via [][]stringpool.StringGid
	position := map[int]int{}
	for i := first; ; {
		if at, found := position[i]; found {
			path, via = path[at:], via[at:]
			break
		}
		position[i] = len(path)
		path = append(path, i)
		for _, reference := range dependencies[i] {
			if j := byName[reference.globalsInitializerReferenceKey]; !done[j] {
				via = append(via, reference.globalsInitializerReferenceVia)
				i = j
				break
			}
		}
	}
	// The cycle starts at its earliest global, as the source reads.
	start := 0
	for k := range path {
		if path[k] < path[start] {
			start = k
		}
	}
	path = append(path[start:], path[:start]...)
	via = append(via[start:], via[:start]...)

	names := make([]string, len(path))
	for k, index := range path {
		names[k] = globalsCycleName(prgrm, run[path[0]].GlobalInitializerPackage, globalDeferredKey{run[index].GlobalInitializerPackage, run[index].GlobalInitializerName})
	}
	var chain []string
	for k, index := range path {
		glbl := globalsInitializerGlobal(prgrm, &run[index])
		if glbl != nil && glbl.Type == ast.TypeAtomic && valuetypes.Code(glbl.Meta) == valuetypes.INVALID {
			return path
		}
		from := names[k]
		for _, function := range via[k] {
			chain = append(chain, from+" refers to "+string(prgrm.CXProgramNameText(function)))
			from = string(prgrm.CXProgramNameText(function))
		}
		chain = append(chain, from+" refers to "+names[(k+1)%len(path)])
	}
	text := strings.Join(chain, ", ")
	if len(chain) == 1 {
		text = names[0] + " refers to itself"
	}
	glbl := globalsInitializerGlobal(prgrm, &run[path[0]])
	if glbl == nil {
		return path
	}
	file, line, column := ast.CXArgumentDebugPosition(prgrm, globalsArgDetails(prgrm, glbl))
	prgrm.CXProgramCompileErrorAddPosition(ast.CompileErrorCodeInitializationCycle, file, line, column, ast.CompileErrorOperands{int64(run[path[0]].GlobalInitializerName), ast.CompileErrorOperandIntern(prgrm, text)})
	return path
}

// globalsInitializerGlobal is the global that initializer sets, or nil after
// an error, which it records.
func globalsInitializerGlobal(prgrm *ast.CXProgram, initializer *ast.GlobalInitializer) *ast.CXTypeSignature {
	pkg, err := prgrm.PackageFromArrayGet(initializer.GlobalInitializerPackage)
	if err != nil {
		astbuild.CompileErrorStatementFailureAdd(prgrm, err)
		return nil
	}
	glbl, err := pkg.GlobalGet(prgrm, initializer.GlobalInitializerName)
	if err != nil {
		astbuild.CompileErrorStatementFailureAdd(prgrm, err)
		return nil
	}
	return glbl
}

// globalsArgDetails is the debug record of the global glbl.
func globalsArgDetails(prgrm *ast.CXProgram, glbl *ast.CXTypeSignature) ast.CXArgumentDebugGid {
	if glbl.Type == ast.TypeCXArgumentDeprecate {
		return prgrm.CXArgGet(ast.CXArgumentIndex(glbl.Meta)).ArgDetails
	}
	return glbl.ArgDetails
}

// globalsInitializerReferences returns the globals that the expressions of an
// initializer of pkg, which are not compiled yet, refer to by name, and those
// that the functions they call refer to.
func globalsInitializerReferences(prgrm *ast.CXProgram, pkg *ast.CXPackage, exprs []ast.CXExpression, functions map[ast.CXFunctionGid][]globalsInitializerReference) []globalsInitializerReference {
	var references []globalsInitializerReference
	for _, expr := range exprs {
		if expr.Type == ast.CXOperationTypeLine {
			continue
		}
		op := &prgrm.CXAtomicOps[expr.Index]
		for _, input := range op.InputsGet(prgrm) {
			globalsSignatureNames(prgrm, prgrm.CXTypeSignatureFromArrayGet(input), func(key globalDeferredKey, _ valuetypes.Pointer) {
				if globalsKeyGlobal(prgrm, key) != nil {
					references = append(references, globalsInitializerReference{globalsInitializerReferenceKey: key})
				}
			})
		}
		references = append(references, globalsFunctionReferences(prgrm, op.Callee, functions)...)
		if expr.TypeMethodCall() {
			references = append(references, globalsFunctionReferences(prgrm, globalsMethodCalled(prgrm, pkg, op), functions)...)
		}
	}
	return references
}

// globalsMethodCalled returns the method that op, a method call of an
// initializer that is not compiled yet, calls on a global, as g.m() or
// g.f.m() do, or CXFunctionGidNil when its receiver is not a global.
func globalsMethodCalled(prgrm *ast.CXProgram, pkg *ast.CXPackage, op *ast.CXAtomicOperator) ast.CXFunctionGid {
	inputs := op.InputsGet(prgrm)
	if len(inputs) == 0 {
		return ast.CXFunctionGidNil
	}
	sig := prgrm.CXTypeSignatureFromArrayGet(inputs[0])
	if sig.Type != ast.TypeCXArgumentDeprecate {
		return ast.CXFunctionGidNil
	}
	receiver := prgrm.CXArgGet(ast.CXArgumentIndex(sig.Meta))
	glbl, err := pkg.GlobalGet(prgrm, receiver.NameGid)
	if err != nil || len(receiver.Fields) == 0 {
		return ast.CXFunctionGidNil
	}
	strct := glbl.StructTypeGet(prgrm)
	for _, fieldIdx := range receiver.Fields[:len(receiver.Fields)-1] {
		if strct == nil {
			return ast.CXFunctionGidNil
		}
		field, err := strct.FieldGet(prgrm, prgrm.CXArgGet(fieldIdx).NameGid)
		if err != nil {
			return ast.CXFunctionGidNil
		}
		strct = field.StructTypeGet(prgrm)
	}
	if strct == nil {
		return ast.CXFunctionGidNil
	}
	strctPkg, err := prgrm.PackageFromArrayGet(strct.Package)
	if err != nil {
		return ast.CXFunctionGidNil
	}
	method, err := strctPkg.MethodGet(prgrm, strct.NameGid, prgrm.CXArgGet(receiver.Fields[len(receiver.Fields)-1]).NameGid)
	if err != nil {
		return ast.CXFunctionGidNil
	}
	return method
}

// globalsFunctionReferences returns the globals that the compiled function fnIdx refers to, directly or through the functions it
// calls, each through fnIdx.
func globalsFunctionReferences(prgrm *ast.CXProgram, fnIdx ast.CXFunctionGid, functions map[ast.CXFunctionGid][]globalsInitializerReference) []globalsInitializerReference {
	fn := prgrm.CxIrState.CxIrStateFunctionGetOrNil(fnIdx)
	if fn == nil || fn.BuiltIn() {
		return nil
	}
	if references, found := functions[fnIdx]; found {
		return references
	}
	// A recursive call meets nil here.
	functions[fnIdx] = nil
	var direct []globalsInitializerReference
	var called []globalsInitializerReference
	seen := map[globalDeferredKey]bool{}
	for _, expr := range fn.Expressions {
		if expr.Type == ast.CXOperationTypeLine {
			continue
		}
		op := &prgrm.CXAtomicOps[expr.Index]
		for _, sigs := range [][]ast.CXTypeSignatureIndex{op.InputsGet(prgrm), op.OutputsGet(prgrm)} {
			for _, sigIdx := range sigs {
				globalsSignatureNames(prgrm, prgrm.CXTypeSignatureFromArrayGet(sigIdx), func(key globalDeferredKey, offset valuetypes.Pointer) {
					if seen[key] {
						return
					}
					if glbl := globalsKeyGlobal(prgrm, key); glbl != nil && globalsOffset(prgrm, glbl) == offset {
						seen[key] = true
						direct = append(direct, globalsInitializerReference{globalsInitializerReferenceKey: key})
					}
				})
			}
		}
		called = append(called, globalsFunctionReferences(prgrm, op.Callee, functions)...)
	}
	references := make([]globalsInitializerReference, 0, len(direct)+len(called))
	for _, reference := range append(direct, called...) {
		via := append([]stringpool.StringGid{fn.NameGid}, reference.globalsInitializerReferenceVia...)
		references = append(references, globalsInitializerReference{globalsInitializerReferenceKey: reference.globalsInitializerReferenceKey, globalsInitializerReferenceVia: via})
	}
	functions[fnIdx] = references
	return references
}

// globalsKeyGlobal is the global of key, or nil when there is none.
func globalsKeyGlobal(prgrm *ast.CXProgram, key globalDeferredKey) *ast.CXTypeSignature {
	if key.globalDeferredKeyPackage < 0 {
		return nil
	}
	pkg, err := prgrm.PackageFromArrayGet(key.globalDeferredKeyPackage)
	if err != nil {
		return nil
	}
	glbl, err := pkg.GlobalGet(prgrm, key.globalDeferredKeyName)
	if err != nil {
		return nil
	}
	return glbl
}

// globalsSignatureNames calls use with the package, name and offset of sig
// and of the indexes it reads.
func globalsSignatureNames(prgrm *ast.CXProgram, sig *ast.CXTypeSignature, use func(globalDeferredKey, valuetypes.Pointer)) {
	if sig.Type != ast.TypeCXArgumentDeprecate {
		use(globalDeferredKey{sig.Package, sig.NameGid}, sig.Offset)
		return
	}
	arg := prgrm.CXArgGet(ast.CXArgumentIndex(sig.Meta))
	use(globalDeferredKey{arg.Package, arg.NameGid}, arg.Offset)
	for _, index := range arg.Indexes {
		globalsSignatureNames(prgrm, prgrm.CXTypeSignatureFromArrayGet(index), use)
	}
}

// globalsOffset is the offset of the global glbl.
func globalsOffset(prgrm *ast.CXProgram, glbl *ast.CXTypeSignature) valuetypes.Pointer {
	if glbl.Type == ast.TypeCXArgumentDeprecate {
		return prgrm.CXArgGet(ast.CXArgumentIndex(glbl.Meta)).Offset
	}
	return glbl.Offset
}

// globalsRecordNames reports whether an operand of record is one of names.
func globalsRecordNames(record ast.CompileErrorRecord, names ...stringpool.StringGid) bool {
	for _, operand := range record.CompileErrorRecordOperands {
		for _, wantedNameGid := range names {
			if operand == int64(wantedNameGid) {
				return true
			}
		}
	}
	return false
}

// globalsMethodResultsDeclare makes the result variables of the method calls
// of the initializers, as box.Area() in var area = box.Area(), locals of the
// init function fn. Pass two made them locals of the function it was in.
func globalsMethodResultsDeclare(prgrm *ast.CXProgram, fn *ast.CXFunction) {
	for _, expr := range prgrm.SysInitExpressions {
		if !expr.TypeMethodCall() {
			continue
		}
		for _, output := range prgrm.CXAtomicOps[expr.Index].OutputsGet(prgrm) {
			outputNameGid := prgrm.CXTypeSignatureFromArrayGet(output).NameGid
			if bytes.HasPrefix(prgrm.CXProgramNameBytes(outputNameGid), []byte(opcodetable.MethodResultPrefix)) && !fn.LocalVariableDeclared(outputNameGid) {
				fn.LocalVariableNameAdd(outputNameGid)
			}
		}
	}
}
