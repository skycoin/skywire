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

// PackageClass is one row of PackageClassTable.
type PackageClass struct {
	// PackageClassName is the import name after SysPrefix.
	PackageClassName string
	PackageClassKind PackageKind
	// PackageClassLibraryNames are the --enable libraries of the package, as
	// in opcodetable.LibraryTable.
	PackageClassLibraryNames []string
	// PackageClassGoPackages are the module directories that implement only
	// libraries, so the core packages such as t3-cx-core-ast are not listed.
	PackageClassGoPackages []string
	// PackageClassCommandGroups are the host command groups of
	// docs/Sandbox.md section 2 that the package maps to.
	PackageClassCommandGroups []string
	// PackageClassChainAllowed is true when chain mode accepts the package.
	PackageClassChainAllowed bool
	// PackageClassNamesProposed are the import paths proposed in
	// docs/Libraries.md. Nothing uses them yet.
	PackageClassNamesProposed []string
}

// PackageHostCommandLayer is the package that runs host commands. No
// utility package may import it.
const PackageHostCommandLayer = "t0-cx-runtime-hostcommand"

// PackageClassTable classifies every name of DefaultPackages, in name
// order. Read only.
var PackageClassTable = [...]PackageClass{
	{"al", PackageKindSystem, nil, []string{"t6-cx-library-graphics"}, nil, false, []string{"sys/audio"}},
	{"cipher", PackageKindUtility, []string{"cipher"}, []string{"t4-cx-library-cipher", "t0-cx-library-cipherstate"}, nil, false, []string{"cipher"}},
	{"compiler", PackageKindUtility, []string{"compiler"}, []string{"t4-cx-library-compileropcodes"}, nil, false, []string{"compiler"}},
	{"cx", PackageKindUtility, nil, nil, nil, true, []string{"cx"}},
	{"cxir", PackageKindUtility, []string{"cxir"}, []string{"t4-cx-library-cxiropcodes"}, nil, false, []string{"cxir"}},
	{"cxshell", PackageKindSystem, []string{"cxshell"}, []string{"t2-cx-library-cxshell", "t5-cx-library-cxshellopcodes"}, []string{"shell"}, false, []string{"sys/shell"}},
	{"gl", PackageKindSystem, nil, []string{"t6-cx-library-graphics"}, []string{"graphics"}, false, []string{"sys/gpu"}},
	{"glfw", PackageKindSystem, nil, []string{"t6-cx-library-graphics"}, []string{"graphics", "input"}, false, []string{"sys/window"}},
	{"gltext", PackageKindSystem, nil, []string{"t6-cx-library-graphics"}, []string{"graphics"}, false, []string{"sys/gputext"}},
	{"meta", PackageKindUtility, []string{"meta"}, []string{"t4-cx-library-metaopcodes"}, nil, false, []string{"meta"}},
	{"net", PackageKindSystem, []string{"net"}, []string{"t4-cx-library-netopcodes", "t1-cx-library-networkbatch"}, []string{"net"}, false, []string{"sys/net"}},
	{"os", PackageKindSystem, []string{"file", "terminal"}, []string{"t4-cx-library-osopcodes", "t5-cx-library-fileopcodes", "t0-cx-library-filetable", "t1-cx-runtime-sandbox", "t2-cx-runtime-fileprovider", "t4-cx-library-terminalopcodes", "t1-cx-library-terminalos", "t0-cx-library-terminal"}, []string{"file", "terminal"}, false, []string{"sys/fs", "sys/term", "sys/proc"}},
	{"osproc", PackageKindSystem, []string{"osproc"}, []string{"t5-cx-library-fileopcodes"}, []string{"program", "environment"}, false, []string{"sys/proc", "sys/env"}},
	{"reflect", PackageKindUtility, []string{"reflect"}, []string{"t4-cx-library-reflectopcodes", "t2-cx-library-reflecttable"}, nil, false, []string{"reflect"}},
	{"regexp", PackageKindUtility, nil, []string{"t4-cx-library-regexp"}, nil, true, []string{"regexp"}},
	{"serialize", PackageKindUtility, []string{"serialize"}, []string{"t4-cx-library-serializeopcodes"}, nil, false, []string{"serialize"}},
	{"string", PackageKindUtility, nil, nil, nil, true, []string{"string"}},
	{"time", PackageKindSystem, nil, []string{"t4-cx-library-osopcodes"}, []string{"clock"}, false, []string{"sys/time"}},
}

// PackageKindOf returns the kind of the built-in package name, without
// SysPrefix, and PackageKindNone when name is not built in.
func PackageKindOf(name string) PackageKind {
	for _, class := range PackageClassTable {
		if class.PackageClassName == name {
			return class.PackageClassKind
		}
	}
	return PackageKindNone
}
