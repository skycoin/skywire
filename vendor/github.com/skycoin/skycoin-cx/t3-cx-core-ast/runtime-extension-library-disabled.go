package ast

// RuntimeExtensionLibraryDisabled is the panic value of a call into a
// registered library the run did not enable, its row of ExtensionLibraries.
type RuntimeExtensionLibraryDisabled struct {
	ExtensionFunctionLibrary int
}

func (disabled RuntimeExtensionLibraryDisabled) Error() string {
	return string(extensionLibraryDisabledText(disabled.ExtensionFunctionLibrary))
}
