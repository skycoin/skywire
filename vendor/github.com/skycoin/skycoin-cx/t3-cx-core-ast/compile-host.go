package ast

import (
	"errors"

	"github.com/skycoin/skycoin-cx/t0-cx-core-syspackages"
)

// CompileHost holds what the compiler asks of the computer, which the caller
// of the compiler gives it. The compiler itself opens no file and reads no clock.
type CompileHost struct {
	// CompileHostPackageRead gives the source files of the package an import
	// names, or an error whose text says why there are none.
	CompileHostPackageRead func(prgrm *CXProgram, importPath syspackages.PackageImportPathText) ([]CompileSource, error)
	// CompileHostStageBegin and CompileHostStageEnd time a stage of the compile.
	CompileHostStageBegin func(stage CompileStageText)
	CompileHostStageEnd   func(stage CompileStageText)
}

// errCompilePackageReadMissing refuses an import when the caller reads none.
var errCompilePackageReadMissing = errors.New("the caller of the compiler reads no packages")

// PackageRead is CompileHostPackageRead, or an error without one.
func (host *CompileHost) PackageRead(prgrm *CXProgram, importPath syspackages.PackageImportPathText) ([]CompileSource, error) {
	if host.CompileHostPackageRead == nil {
		return nil, errCompilePackageReadMissing
	}
	return host.CompileHostPackageRead(prgrm, importPath)
}

// StageBegin tells the caller that stage starts.
func (host *CompileHost) StageBegin(stage CompileStageText) {
	if host.CompileHostStageBegin != nil {
		host.CompileHostStageBegin(stage)
	}
}

// StageEnd tells the caller that stage ended.
func (host *CompileHost) StageEnd(stage CompileStageText) {
	if host.CompileHostStageEnd != nil {
		host.CompileHostStageEnd(stage)
	}
}
