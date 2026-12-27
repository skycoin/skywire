// Package putils cmd/skywire-cli/cliutil/putils/putils.go c4-vis-cli
package putils

import "github.com/skycoin/skywire/cmd/skywire-cli/cliutil/pterm"

// TreeFromLeveledList builds a TreeNode tree like putils. The first item is expected at
// level 0, under the returned root, and level jumps clamp to parent+1.
func TreeFromLeveledList(items pterm.LeveledList) pterm.TreeNode {
	root := &pterm.TreeNode{}
	// stack[i] points at the last node emitted at level i.
	stack := []*pterm.TreeNode{root}
	for _, it := range items {
		lvl := min(max(it.Level, 0), len(stack)-1)
		parent := stack[lvl]
		parent.Children = append(parent.Children, pterm.TreeNode{Text: it.Text})
		node := &parent.Children[len(parent.Children)-1]
		stack = append(stack[:lvl+1], node)
	}
	return *root
}
