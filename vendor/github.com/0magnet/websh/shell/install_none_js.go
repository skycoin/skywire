//go:build js && wasm && noinstall

package shell

import (
	"context"
	"errors"

	"mvdan.cc/sh/v3/interp"
)

var errInstallNotBuiltIn = errors.New("this websh is built without install")

// programLinkRead finds no program links, as only install writes them.
func (s *Shell) programLinkRead(string) (programLink, bool) { return programLink{}, false }

func (s *Shell) packageEnsure(context.Context, string, *interp.HandlerContext) error {
	return errInstallNotBuiltIn
}

func (s *Shell) programStoreEnsure(context.Context, string, programLink, *interp.HandlerContext) error {
	return errInstallNotBuiltIn
}
