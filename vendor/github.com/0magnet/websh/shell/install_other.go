//go:build !(js && wasm)

package shell

// appletsRegisterPlatform adds nothing off a page: install and uninstall
// keep programs in a browser's program store.
func appletsRegisterPlatform() {}
