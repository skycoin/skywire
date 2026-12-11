package syspackages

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
