package cxprogramhost

import (
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	cxagents "github.com/skycoin/skycoin-cx-agents"
)

// BuiltInAgentName is the folder argument that runs the cx-agent sources
// built into this package, so the host needs no copy of them.
const BuiltInAgentName = "cx-agent"

// builtInAgentArguments replaces a cx-agent folder argument with the path of
// the built in sources, written fresh under a new folder in root. The
// returned folder is empty when nothing was written.
func builtInAgentArguments(arguments []string, root string) (replaced []string, folder string, err error) {
	for index, argument := range arguments {
		if strings.HasPrefix(argument, "-") || strings.HasPrefix(argument, "+") {
			continue
		}
		if argument != BuiltInAgentName {
			return arguments, "", nil
		}
		folder, err = os.MkdirTemp(root, "cx-agent-")
		if err != nil {
			return nil, "", err
		}
		agentFolder, err := builtInAgentWrite(folder)
		if err != nil {
			_ = os.RemoveAll(folder)
			return nil, "", err
		}
		replaced = slices.Clone(arguments)
		replaced[index] = agentFolder
		return replaced, folder, nil
	}
	return arguments, "", nil
}

// builtInAgentWrite writes the built in cx-agent folder under root and
// returns its path.
func builtInAgentWrite(root string) (string, error) {
	err := fs.WalkDir(cxagents.CxAgentFolder, "t0-cx-agent-cx", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		target := filepath.Join(root, filepath.FromSlash(path))
		if entry.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		content, err := cxagents.CxAgentFolder.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(target, content, 0o644)
	})
	return filepath.Join(root, "t0-cx-agent-cx"), err
}
