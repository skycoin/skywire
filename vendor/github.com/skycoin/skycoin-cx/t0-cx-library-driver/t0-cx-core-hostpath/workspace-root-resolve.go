package hostpath

import (
	"fmt"
	"path/filepath"
)

// sourceDirectoryElementText is the directory of a workspace or a saved
// program that holds the package sources.
const sourceDirectoryElementText = "src"

// WorkspaceRoot is the workspace directory that imports resolve under, the
// CXPATH of the cx command.
type WorkspaceRoot struct {
	parts pathBaseRelative
}

// WorkspaceRootResolve picks the workspace from the --cxpath flag, made
// absolute, else from the CXPATH environment value, else cx in the home
// directory that homeDirectoryRead returns. The command reads the
// environment and passes it in, as check-environment.sh asks. The workspace
// is a project base, so an import below it is checked from the workspace down.
// VIOLATION HOST-010: F, resolves a path from the working directory of the host. It moves to cx-host.
func WorkspaceRootResolve(flagText string, environmentText string, homeDirectoryRead func() (string, error)) (WorkspaceRoot, error) {
	rootText := environmentText
	if flagText != "" {
		absolute, err := filepath.Abs(flagText)
		if err != nil {
			return WorkspaceRoot{}, fmt.Errorf("--cxpath %s: %w", flagText, err)
		}
		rootText = absolute
	}
	if rootText == "" {
		home, err := homeDirectoryRead()
		if err != nil {
			return WorkspaceRoot{}, fmt.Errorf("CXPATH is not set and there is no home directory: %w", err)
		}
		if home == "" {
			return WorkspaceRoot{}, fmt.Errorf("CXPATH is not set and there is no home directory: %w", &PathRefusal{PathRefusalCode: PathRefusalCodeEmpty})
		}
		rootText = filepath.Join(home, "cx")
	}
	parts, refusal := pathDirectorySplit(rootText, BaseKindProject)
	if refusal != nil {
		return WorkspaceRoot{}, fmt.Errorf("workspace: %w", refusal)
	}
	return WorkspaceRoot{parts: parts}, nil
}

// SourceDirectoryJoin returns the src directory of the workspace.
func (workspaceRoot WorkspaceRoot) SourceDirectoryJoin() (Path, error) {
	parts, refusal := workspaceRoot.parts.childJoin(sourceDirectoryElementText)
	if refusal != nil {
		return Path{}, refusal
	}
	return Path{parts: parts}, nil
}
