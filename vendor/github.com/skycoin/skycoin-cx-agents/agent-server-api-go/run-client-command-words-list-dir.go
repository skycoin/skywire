package agentserverapi

import (
	"io/fs"
	"path/filepath"
	"sort"
	"strings"
)

// RunClientCommandWords splits an osproc.Run command into its words as
// skycoin-cx does: at spaces, tabs and line ends, with single or double
// quotes grouping a word and no escapes. It returns false for an
// unterminated quote. A host that answers osproc.Run in Go matches the run
// client command by these words.
func RunClientCommandWords(command string) ([]string, bool) {
	var words []string
	var word strings.Builder
	inWord := false
	var quote rune
	for _, c := range command {
		switch {
		case quote != 0:
			if c == quote {
				quote = 0
			} else {
				word.WriteRune(c)
			}
		case c == '\'' || c == '"':
			quote = c
			inWord = true
		case c == ' ' || c == '\t' || c == '\n' || c == '\r':
			if inWord {
				words = append(words, word.String())
				word.Reset()
				inWord = false
			}
		default:
			word.WriteRune(c)
			inWord = true
		}
	}
	if quote != 0 {
		return words, false
	}
	if inWord {
		words = append(words, word.String())
	}
	return words, true
}

// RunClientListDirText is what the listdir operation of a run client prints
// for root: the regular files under it, recursively, as paths relative to
// root in byte order, one per line, as backendstore listdir prints them.
func RunClientListDirText(root string) (string, error) {
	var names []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Type().IsRegular() {
			rel, err := filepath.Rel(root, path)
			if err != nil {
				return err
			}
			names = append(names, filepath.ToSlash(rel))
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	sort.Strings(names)
	var listing strings.Builder
	for _, fileName := range names {
		listing.WriteString(fileName + "\n")
	}
	return listing.String(), nil
}
