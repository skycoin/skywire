package syspackages

// PackageModuleDirectoryName is a package directory of this module, such
// as t4-cx-library-cipher.
type PackageModuleDirectoryName string

// PackageHostCommandLayer is the package that runs host commands. No
// utility package may import it.
const PackageHostCommandLayer PackageModuleDirectoryName = "t0-cx-runtime-hostcommand"
