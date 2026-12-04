package syspackages

import (
	"fmt"
	"strings"
)

// PackageName is the name of a built-in package without SysPrefix, the
// name a CX program uses for it, such as os or cipher.
type PackageName string

// PackageImportPathText is the path of a CX import declaration, such as
// sys/os or a workspace package path.
type PackageImportPathText string

// DefaultPackages are the built-in packages, implemented in the compiler and
// runtime. Each is imported as SysPrefix + name, see docs/Conventions.md rule 14.
var DefaultPackages = []PackageName{
	// temporary solution until we can implement these packages in pure CX I guess
	//"al", "gl", "glfw", "time", "http", "os", "explorer", "aff", "gltext", "cx", "json", "regexp", "cipher", "tcp",
	"al", "gl", "glfw", "time", "os", "gltext", "cx", "cipher", "compiler", "cxir", "meta", "net", "reflect", "regexp", "serialize", "osproc", "cxshell", "string",
}

// SysPrefix is the import path prefix of the built-in packages. It stays an
// untyped constant so the compile error formats can join it to their text.
const SysPrefix = "sys/"

// PackageDefault reports whether ident is the name of a built-in package.
func PackageDefault(ident PackageName) bool {
	for _, core := range DefaultPackages {
		if core == ident {
			return true
		}
	}
	return false
}

// ImportBuiltin reports whether path refers to a built-in package, correctly
// or not, so the loaders must not look for it in the workspace.
func ImportBuiltin(path PackageImportPathText) bool {
	return strings.HasPrefix(string(path), SysPrefix) || PackageDefault(PackageName(path))
}

// ImportCheck returns an error when path names a built-in package that does
// not exist or omits SysPrefix.
func ImportCheck(path PackageImportPathText) error {
	if packageName, found := strings.CutPrefix(string(path), SysPrefix); found {
		if !PackageDefault(PackageName(packageName)) {
			return fmt.Errorf("unknown built-in package %q", path)
		}
		return nil
	}
	if PackageDefault(PackageName(path)) {
		return fmt.Errorf("built-in package %s is imported as \"%s%s\"", path, SysPrefix, path)
	}
	return nil
}
