package extension

import (
	"fmt"
	"strings"

	"github.com/skycoin/skycoin-cx/t0-cx-core-syspackages"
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
