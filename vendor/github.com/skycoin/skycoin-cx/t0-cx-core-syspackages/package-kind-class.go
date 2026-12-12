package syspackages

// PackageClassTable classifies every name of DefaultPackages, in name
// order. Read only.
var PackageClassTable = [...]PackageClass{
	{"al", PackageKindSystem, nil, []PackageModuleDirectoryName{"t6-cx-library-graphics"}, nil, []PackageImportPathText{"sys/audio"}},
	{"cipher", PackageKindUtility, []PackageLibraryName{"cipher"}, []PackageModuleDirectoryName{"t4-cx-library-cipher", "t0-cx-library-cipherstate"}, nil, []PackageImportPathText{"cipher"}},
	{"compiler", PackageKindUtility, []PackageLibraryName{"compiler"}, []PackageModuleDirectoryName{"t4-cx-library-compileropcodes"}, nil, []PackageImportPathText{"compiler"}},
	{"cx", PackageKindUtility, nil, nil, nil, []PackageImportPathText{"cx"}},
	{"cxir", PackageKindUtility, []PackageLibraryName{"cxir"}, []PackageModuleDirectoryName{"t4-cx-library-cxiropcodes"}, nil, []PackageImportPathText{"cxir"}},
	{"cxshell", PackageKindSystem, []PackageLibraryName{"cxshell"}, []PackageModuleDirectoryName{"t2-cx-library-cxshell", "t5-cx-library-cxshellopcodes"}, []PackageHostCommandGroupName{"shell"}, []PackageImportPathText{"sys/shell"}},
	{"gl", PackageKindSystem, []PackageLibraryName{"graphics"}, []PackageModuleDirectoryName{"t6-cx-library-graphics"}, []PackageHostCommandGroupName{"graphics"}, []PackageImportPathText{"sys/gpu"}},
	{"glfw", PackageKindSystem, nil, []PackageModuleDirectoryName{"t6-cx-library-graphics"}, []PackageHostCommandGroupName{"graphics", "input"}, []PackageImportPathText{"sys/window"}},
	{"gltext", PackageKindSystem, nil, []PackageModuleDirectoryName{"t6-cx-library-graphics"}, []PackageHostCommandGroupName{"graphics"}, []PackageImportPathText{"sys/gputext"}},
	{"meta", PackageKindUtility, []PackageLibraryName{"meta"}, []PackageModuleDirectoryName{"t4-cx-library-metaopcodes"}, nil, []PackageImportPathText{"meta"}},
	{"net", PackageKindSystem, []PackageLibraryName{"net"}, []PackageModuleDirectoryName{"t4-cx-library-netopcodes", "t1-cx-library-networkbatch"}, []PackageHostCommandGroupName{"net"}, []PackageImportPathText{"sys/net"}},
	{"os", PackageKindSystem, []PackageLibraryName{"file", "terminal"}, []PackageModuleDirectoryName{"t4-cx-library-osopcodes", "t5-cx-library-fileopcodes", "t0-cx-library-driver/t0-cx-library-filetable", "t0-cx-library-driver/t1-cx-runtime-sandbox", "t2-cx-runtime-fileprovider", "t4-cx-library-terminalopcodes", "t1-cx-library-terminalos", "t0-cx-library-terminal"}, []PackageHostCommandGroupName{"file", "terminal"}, []PackageImportPathText{"sys/fs", "sys/term", "sys/proc"}},
	{"osproc", PackageKindSystem, []PackageLibraryName{"osproc"}, []PackageModuleDirectoryName{"t5-cx-library-fileopcodes"}, []PackageHostCommandGroupName{"program", "environment"}, []PackageImportPathText{"sys/proc", "sys/env"}},
	{"reflect", PackageKindUtility, []PackageLibraryName{"reflect"}, []PackageModuleDirectoryName{"t4-cx-library-reflectopcodes", "t2-cx-library-reflecttable"}, nil, []PackageImportPathText{"reflect"}},
	{"regexp", PackageKindUtility, nil, []PackageModuleDirectoryName{"t4-cx-library-regexp"}, nil, []PackageImportPathText{"regexp"}},
	{"serialize", PackageKindUtility, []PackageLibraryName{"serialize"}, []PackageModuleDirectoryName{"t4-cx-library-serializeopcodes"}, nil, []PackageImportPathText{"serialize"}},
	{"string", PackageKindUtility, nil, nil, nil, []PackageImportPathText{"string"}},
	{"time", PackageKindSystem, []PackageLibraryName{"clock"}, []PackageModuleDirectoryName{"t4-cx-library-osopcodes"}, []PackageHostCommandGroupName{"clock"}, []PackageImportPathText{"sys/time"}},
}
