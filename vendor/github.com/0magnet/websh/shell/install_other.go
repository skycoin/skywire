//go:build !(js && wasm)

package shell

// appletsRegisterPlatform adds nothing off a page: install and uninstall
// keep programs in a browser's program store.
func appletsRegisterPlatform() {}

// platformSetup has nothing to do off a page, where no package is mounted.
func (s *Shell) platformSetup() {}
