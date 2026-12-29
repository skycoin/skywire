package agentserver

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	api "github.com/skycoin/skycoin-cx-agents/agent-server-api-go"
)

// A snapshot holds files only, so the folders a turn made are kept beside it,
// one path below spiffs/ a line, parents first. Until the turn ends the file
// of the turn's start lists every folder there was.

func (s *server) turnFoldersStartPath(runIdentifier string, n int) string {
	return filepath.Join(s.runDir(runIdentifier), fmt.Sprintf("turn-%d.folders-start.txt", n))
}

func (s *server) turnFoldersMadePath(runIdentifier string, n int) string {
	return filepath.Join(s.runDir(runIdentifier), fmt.Sprintf("turn-%d.folders-made.txt", n))
}

// folderList lists the folders below root, parents first.
func folderList(root string) ([]string, error) {
	var folders []string
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || !entry.IsDir() || path == root {
			return err
		}
		below, err := filepath.Rel(root, path)
		folders = append(folders, filepath.ToSlash(below))
		return err
	})
	return folders, err
}

// turnFoldersStart keeps the folders there are before turn n.
func (s *server) turnFoldersStart(runRecord api.Run, n int) error {
	folders, err := folderList(s.sandboxSpiffs(runRecord.Sandbox))
	if err != nil {
		return err
	}
	return fileWriteAtomic(s.turnFoldersStartPath(runRecord.Identifier, n), []byte(strings.Join(folders, "\n")))
}

// turnFoldersEnd keeps the folders turn n made. A turn without a start list
// made none that are known.
func (s *server) turnFoldersEnd(runRecord api.Run, n int) error {
	start, err := os.ReadFile(s.turnFoldersStartPath(runRecord.Identifier, n))
	if err != nil {
		return err
	}
	before := map[string]bool{}
	for _, folder := range strings.Split(string(start), "\n") {
		before[folder] = true
	}
	folders, err := folderList(s.sandboxSpiffs(runRecord.Sandbox))
	if err != nil {
		return err
	}
	var made []string
	for _, folder := range folders {
		if !before[folder] {
			made = append(made, folder)
		}
	}
	if len(made) > 0 {
		if err := fileWriteAtomic(s.turnFoldersMadePath(runRecord.Identifier, n), []byte(strings.Join(made, "\n"))); err != nil {
			return err
		}
	}
	return os.Remove(s.turnFoldersStartPath(runRecord.Identifier, n))
}

// turnFoldersMadeRemove removes the folders that turn n and the turns after it
// made, when selected takes them and they are empty.
func (s *server) turnFoldersMadeRemove(runRecord api.Run, n int, selected func(string) bool) {
	for turn := len(runRecord.Turns); turn >= n && turn > 0; turn-- {
		made, err := os.ReadFile(s.turnFoldersMadePath(runRecord.Identifier, turn))
		if err != nil {
			continue
		}
		folders := strings.Split(string(made), "\n")
		for i := len(folders) - 1; i >= 0; i-- {
			clean, err := pathClean(folders[i])
			if err != nil || clean == "." || clean != folders[i] || !selected(clean) {
				continue
			}
			target := filepath.Join(s.sandboxSpiffs(runRecord.Sandbox), filepath.FromSlash(clean))
			if found, err := os.Lstat(target); err == nil && found.IsDir() {
				os.Remove(target) // fails on a folder that holds something
			}
		}
	}
}

// revertTurn is the first turn that a revert takes back, or 0 for a snapshot.
func (s *server) revertTurn(runRecord api.Run, before string) int {
	turn := 0
	switch kind, rest, _ := strings.Cut(before, ":"); kind {
	case "run":
		turn = 1
	case "turn":
		fmt.Sscan(rest, &turn)
	case "op":
		if event, err := s.eventFind(runRecord.Identifier, rest); err == nil {
			turn = event.Turn
		}
	}
	return turn
}
