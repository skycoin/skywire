package astbuild

// ImportScopeName is the word before an import into scope, the CX keyword
// file or none.
type ImportScopeName string

const (
	// ImportScopePackage brings the names into the whole package.
	ImportScopePackage ImportScopeName = ""
	// ImportScopeFile brings the names into the file of the import only.
	ImportScopeFile ImportScopeName = "file"
)
