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
