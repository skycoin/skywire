package syspackages

// PackageKind says whether a built-in package touches host state, see
// docs/Libraries.md.
type PackageKind uint8

// Package kinds.
const (
	PackageKindNone PackageKind = iota
	// PackageKindSystem reaches host state: the network, files, the GPU and
	// windows, audio, processes, the terminal, the clock, the environment or
	// the shell. Only these issue the host commands of docs/Sandbox.md.
	PackageKindSystem
	// PackageKindUtility is a computation inside the program, such as text,
	// encoding, hashing, parsing or reading the program itself.
	PackageKindUtility
)

// PackageLibraryName is a library that --enable takes, as in
// opcodetable.LibraryTable.
type PackageLibraryName string

// PackageModuleDirectoryName is a package directory of this module, such
// as t4-cx-library-cipher.
type PackageModuleDirectoryName string

// PackageHostCommandGroupName is a host command group of docs/Sandbox.md
// section 2, such as file or net.
type PackageHostCommandGroupName string

// PackageClass is one row of PackageClassTable.
type PackageClass struct {
	// PackageClassName is the import name after SysPrefix.
	PackageClassName PackageName
	PackageClassKind PackageKind
	// PackageClassLibraryNames are the --enable libraries of the package, as
	// in opcodetable.LibraryTable.
	PackageClassLibraryNames []PackageLibraryName
	// PackageClassGoPackages are the module directories that implement only
	// libraries, so the core packages such as t3-cx-core-ast are not listed.
	PackageClassGoPackages []PackageModuleDirectoryName
	// PackageClassCommandGroups are the host command groups of
	// docs/Sandbox.md section 2 that the package maps to.
	PackageClassCommandGroups []PackageHostCommandGroupName
	// PackageClassChainAllowed is true when chain mode accepts the package.
	PackageClassChainAllowed bool
	// PackageClassNamesProposed are the import paths proposed in
	// docs/Libraries.md. Nothing uses them yet.
	PackageClassNamesProposed []PackageImportPathText
}

// PackageHostCommandLayer is the package that runs host commands. No
// utility package may import it.
const PackageHostCommandLayer PackageModuleDirectoryName = "t0-cx-runtime-hostcommand"

// PackageClassTable classifies every name of DefaultPackages, in name
// order. Read only.
var PackageClassTable = [...]PackageClass{
	{"al", PackageKindSystem, nil, []PackageModuleDirectoryName{"t6-cx-library-graphics"}, nil, false, []PackageImportPathText{"sys/audio"}},
	{"cipher", PackageKindUtility, []PackageLibraryName{"cipher"}, []PackageModuleDirectoryName{"t4-cx-library-cipher", "t0-cx-library-cipherstate"}, nil, false, []PackageImportPathText{"cipher"}},
	{"compiler", PackageKindUtility, []PackageLibraryName{"compiler"}, []PackageModuleDirectoryName{"t4-cx-library-compileropcodes"}, nil, false, []PackageImportPathText{"compiler"}},
	{"cx", PackageKindUtility, nil, nil, nil, true, []PackageImportPathText{"cx"}},
	{"cxir", PackageKindUtility, []PackageLibraryName{"cxir"}, []PackageModuleDirectoryName{"t4-cx-library-cxiropcodes"}, nil, false, []PackageImportPathText{"cxir"}},
	{"cxshell", PackageKindSystem, []PackageLibraryName{"cxshell"}, []PackageModuleDirectoryName{"t2-cx-library-cxshell", "t5-cx-library-cxshellopcodes"}, []PackageHostCommandGroupName{"shell"}, false, []PackageImportPathText{"sys/shell"}},
	{"gl", PackageKindSystem, []PackageLibraryName{"graphics"}, []PackageModuleDirectoryName{"t6-cx-library-graphics"}, []PackageHostCommandGroupName{"graphics"}, false, []PackageImportPathText{"sys/gpu"}},
	{"glfw", PackageKindSystem, nil, []PackageModuleDirectoryName{"t6-cx-library-graphics"}, []PackageHostCommandGroupName{"graphics", "input"}, false, []PackageImportPathText{"sys/window"}},
	{"gltext", PackageKindSystem, nil, []PackageModuleDirectoryName{"t6-cx-library-graphics"}, []PackageHostCommandGroupName{"graphics"}, false, []PackageImportPathText{"sys/gputext"}},
	{"meta", PackageKindUtility, []PackageLibraryName{"meta"}, []PackageModuleDirectoryName{"t4-cx-library-metaopcodes"}, nil, false, []PackageImportPathText{"meta"}},
	{"net", PackageKindSystem, []PackageLibraryName{"net"}, []PackageModuleDirectoryName{"t4-cx-library-netopcodes", "t1-cx-library-networkbatch"}, []PackageHostCommandGroupName{"net"}, false, []PackageImportPathText{"sys/net"}},
	{"os", PackageKindSystem, []PackageLibraryName{"file", "terminal"}, []PackageModuleDirectoryName{"t4-cx-library-osopcodes", "t5-cx-library-fileopcodes", "t0-cx-library-filetable", "t1-cx-runtime-sandbox", "t2-cx-runtime-fileprovider", "t4-cx-library-terminalopcodes", "t1-cx-library-terminalos", "t0-cx-library-terminal"}, []PackageHostCommandGroupName{"file", "terminal"}, false, []PackageImportPathText{"sys/fs", "sys/term", "sys/proc"}},
	{"osproc", PackageKindSystem, []PackageLibraryName{"osproc"}, []PackageModuleDirectoryName{"t5-cx-library-fileopcodes"}, []PackageHostCommandGroupName{"program", "environment"}, false, []PackageImportPathText{"sys/proc", "sys/env"}},
	{"reflect", PackageKindUtility, []PackageLibraryName{"reflect"}, []PackageModuleDirectoryName{"t4-cx-library-reflectopcodes", "t2-cx-library-reflecttable"}, nil, false, []PackageImportPathText{"reflect"}},
	{"regexp", PackageKindUtility, nil, []PackageModuleDirectoryName{"t4-cx-library-regexp"}, nil, true, []PackageImportPathText{"regexp"}},
	{"serialize", PackageKindUtility, []PackageLibraryName{"serialize"}, []PackageModuleDirectoryName{"t4-cx-library-serializeopcodes"}, nil, false, []PackageImportPathText{"serialize"}},
	{"string", PackageKindUtility, nil, nil, nil, true, []PackageImportPathText{"string"}},
	{"time", PackageKindSystem, []PackageLibraryName{"clock"}, []PackageModuleDirectoryName{"t4-cx-library-osopcodes"}, []PackageHostCommandGroupName{"clock"}, false, []PackageImportPathText{"sys/time"}},
}

// PackageKindOf returns the kind of the built-in package packageName, without
// SysPrefix, and PackageKindNone when packageName is not built in.
func PackageKindOf(packageName PackageName) PackageKind {
	for _, class := range PackageClassTable {
		if class.PackageClassName == packageName {
			return class.PackageClassKind
		}
	}
	return PackageKindNone
}
