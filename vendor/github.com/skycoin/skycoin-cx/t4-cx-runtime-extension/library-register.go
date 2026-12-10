// Package extension registers the CX functions of a Go module that binds a
// library for CX, such as github.com/0magnet/cx-tcell, so a cx built with the
// module calls them by name as it calls a built-in. The module stays outside
// skycoin-cx, and a main package links it, see docs/Wrappinggolanglibraries.md.
package extension

import (
	"fmt"
	"strings"

	"github.com/skycoin/skycoin-cx/t0-cx-core-syspackages"
	"github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
	"github.com/skycoin/skycoin-cx/t1-cx-core-opcodetable"
	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
)

// Library is what a binding module registers: its functions, the CX packages
// they belong to, and the --enable name that gates them.
type Library struct {
	// LibraryName is the name --enable and --disable take. A library with a
	// name reaches the host, so a run calls its functions only when --enable
	// names it. "" makes them always callable, as sys/string is.
	LibraryName string
	// LibraryPackageRegister adds the CX packages and structs of the library
	// to each new program. Nil adds an empty package for each package the
	// function names start with.
	LibraryPackageRegister func(prgrm *ast.CXProgram)
	// LibraryRunEnd runs after each program run of cx, so the library gives
	// back what a program left open, such as a terminal screen. It may be nil.
	LibraryRunEnd    func()
	LibraryFunctions []Function
}

// Function is one CX function of a library.
type Function struct {
	// FunctionName is the name a CX program calls, package and function,
	// such as tcell.CellSet.
	FunctionName string
	// FunctionInputs and FunctionOutputs are the CX types separated by
	// spaces, as the opcode tables write them: an atomic type such as i32 or
	// str, a slice such as []ui8, or a struct as name:package.Struct.
	FunctionInputs  string
	FunctionOutputs string
	// FunctionRun runs the function on the old loop. It reads inputs and
	// writes outputs with the getters and setters of ast.CXValue.
	FunctionRun ast.OpcodeGoFunction
	// FunctionVmRun is the vm form of a function that takes and returns
	// only scalars, nil when it runs on the old loop only.
	FunctionVmRun ast.ExtensionVmFunction
}

// LibraryRegister registers library before any program compiles, and
// returns the problem when a name is taken or a type is unknown. A run under
// --executor=auto runs a program on the old loop when a function it calls has
// no vm form. No cx build core and no native executable runs a registered
// function.
func LibraryRegister(library Library) error {
	libraryRow := -1
	if library.LibraryName != "" {
		libraryName := syspackages.PackageLibraryName(library.LibraryName)
		if _, builtIn := opcodetable.LibraryByName(libraryName); builtIn || ast.ExtensionLibraryByName(libraryName) >= 0 {
			return fmt.Errorf("library %s is already registered", library.LibraryName)
		}
		libraryRow = len(ast.ExtensionLibraries)
	}
	functions := make([]ast.ExtensionFunction, 0, len(library.LibraryFunctions))
	var packageNames []syspackages.PackageName
	for _, function := range library.LibraryFunctions {
		packageName, _, found := strings.Cut(function.FunctionName, ".")
		if !found || packageName == "" {
			return fmt.Errorf("function %q is not package.Function", function.FunctionName)
		}
		builtinName := opcodetable.CXBuiltinName(function.FunctionName)
		if _, taken := ast.NativeNames.NativeNameIndexText(builtinName); taken {
			return fmt.Errorf("function %s is already a built-in or registered", function.FunctionName)
		}
		if function.FunctionRun == nil {
			return fmt.Errorf("function %s has no handler", function.FunctionName)
		}
		inputs, err := parametersParse(function.FunctionInputs)
		if err != nil {
			return fmt.Errorf("function %s inputs: %w", function.FunctionName, err)
		}
		outputs, err := parametersParse(function.FunctionOutputs)
		if err != nil {
			return fmt.Errorf("function %s outputs: %w", function.FunctionName, err)
		}
		functions = append(functions, ast.ExtensionFunction{
			ExtensionFunctionName:      builtinName,
			ExtensionFunctionNameBytes: []byte(builtinName),
			ExtensionFunctionLibrary:   libraryRow,
			ExtensionFunctionInputs:    inputs,
			ExtensionFunctionOutputs:   outputs,
			ExtensionFunctionRun:       function.FunctionRun,
			ExtensionFunctionVmRun:     function.FunctionVmRun,
		})
		if !packageNameListed(packageNames, syspackages.PackageName(packageName)) {
			packageNames = append(packageNames, syspackages.PackageName(packageName))
		}
	}
	if libraryRow >= 0 {
		ast.ExtensionLibraries = append(ast.ExtensionLibraries, ast.ExtensionLibrary{ExtensionLibraryName: syspackages.PackageLibraryName(library.LibraryName)})
	}
	for _, function := range functions {
		ast.NativeNames.NativeNameIndexAdd(ast.ExtensionFunctionCodeFirst+len(ast.ExtensionFunctions), function.ExtensionFunctionName)
		ast.ExtensionFunctions = append(ast.ExtensionFunctions, function)
	}
	for _, packageName := range packageNames {
		if !syspackages.PackageDefault(packageName) {
			syspackages.DefaultPackages = append(syspackages.DefaultPackages, packageName)
		}
	}
	packageRegister := library.LibraryPackageRegister
	if packageRegister == nil {
		packageRegister = func(prgrm *ast.CXProgram) {
			for _, packageName := range packageNames {
				PackageRegister(prgrm, packageName)
			}
		}
	}
	ast.ExtensionPackageRegisters = append(ast.ExtensionPackageRegisters, packageRegister)
	if library.LibraryRunEnd != nil {
		ast.ExtensionRunEnds = append(ast.ExtensionRunEnds, library.LibraryRunEnd)
	}
	return nil
}

// PackageRegister adds the empty CX package packageName to prgrm, unless it
// has one, for a LibraryPackageRegister that adds structs to it after.
func PackageRegister(prgrm *ast.CXProgram, packageName syspackages.PackageName) {
	if _, found := prgrm.Packages[prgrm.CXProgramNameIntern(ast.CXNameText(packageName))]; found {
		return
	}
	prgrm.PackageAdd(ast.PackageMake(prgrm.CXProgramNameIntern(ast.CXNameText(packageName))))
}

// LibrariesEnabledSet enables only the registered libraries enable names and
// then disables those disable names, each a comma separated list as --enable
// and --disable take, and returns the entries that name none.
func LibrariesEnabledSet(enable string, disable string) (unknown []string) {
	for row := range ast.ExtensionLibraries {
		ast.ExtensionLibraries[row].ExtensionLibraryEnabled = false
	}
	for _, list := range [...]struct {
		listText    string
		listEnables bool
	}{{enable, true}, {disable, false}} {
		for _, libraryName := range strings.Split(list.listText, ",") {
			libraryName = strings.TrimSpace(libraryName)
			if libraryName == "" {
				continue
			}
			if row := ast.ExtensionLibraryByName(syspackages.PackageLibraryName(libraryName)); row >= 0 {
				ast.ExtensionLibraries[row].ExtensionLibraryEnabled = list.listEnables
				continue
			}
			unknown = append(unknown, libraryName)
		}
	}
	return unknown
}

func packageNameListed(packageNames []syspackages.PackageName, packageName syspackages.PackageName) bool {
	for _, listed := range packageNames {
		if listed == packageName {
			return true
		}
	}
	return false
}

// parametersParse reads a signature of CX types separated by spaces.
func parametersParse(text string) ([]ast.ExtensionParameter, error) {
	var parameters []ast.ExtensionParameter
	for _, typeName := range strings.Fields(text) {
		parameter := ast.ExtensionParameter{ExtensionParameterForm: opcodetable.OpcodeParameterFormAtomic}
		if parameterName, structName, found := strings.Cut(typeName, ":"); found {
			packageName, structType, qualified := strings.Cut(structName, ".")
			if !qualified {
				return nil, fmt.Errorf("struct %q is not name:package.Struct", typeName)
			}
			parameter.ExtensionParameterForm = opcodetable.OpcodeParameterFormStruct
			parameter.ExtensionParameterStructPackage = syspackages.PackageName(packageName)
			parameter.ExtensionParameterStructType = opcodetable.CXStructName(structType)
			parameter.ExtensionParameterName = opcodetable.CXParameterName(parameterName)
			parameters = append(parameters, parameter)
			continue
		}
		if element, slice := strings.CutPrefix(typeName, "[]"); slice {
			parameter.ExtensionParameterForm = opcodetable.OpcodeParameterFormSlice
			typeName = element
		}
		typeCode, known := typeCodeOf(valuetypes.CXTypeName(typeName))
		if !known {
			return nil, fmt.Errorf("unknown type %q", typeName)
		}
		parameter.ExtensionParameterType = typeCode
		parameters = append(parameters, parameter)
	}
	return parameters, nil
}

func typeCodeOf(typeName valuetypes.CXTypeName) (valuetypes.Code, bool) {
	for typeCode := valuetypes.BOOL; typeCode < valuetypes.COUNT; typeCode++ {
		if typeCode.TypeName() == typeName {
			return typeCode, true
		}
	}
	return 0, false
}
