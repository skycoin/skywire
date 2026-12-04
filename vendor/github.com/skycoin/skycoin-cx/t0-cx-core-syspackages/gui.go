package syspackages

// GuiPackages are the built-in packages that exist only in a cx built with
// the cxfx tag, `make build-gui`.
var GuiPackages = []PackageName{"al", "gl", "glfw", "gltext"}

// GuiPackage reports whether packageName is one of GuiPackages.
func GuiPackage(packageName PackageName) bool {
	for _, gui := range GuiPackages {
		if gui == packageName {
			return true
		}
	}
	return false
}
