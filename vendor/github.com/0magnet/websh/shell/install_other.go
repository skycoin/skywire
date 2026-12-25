//go:build !(js && wasm) || noinstall

package shell

// appletsRegisterPlatform adds nothing off a page or without install: programs
// are kept in a browser's program store.
func appletsRegisterPlatform() {}

// platformSetup has nothing to do off a page, where no package is mounted.
func (s *Shell) platformSetup() {}
