// Package treestore pkg/cxo/treestore/schema.go c2-net-cxo
//
// Key value store over CXO, as a content addressed graph of TreeNode levels, so only changed
// entries are resent. Paths are slash separated, and subscribers connect by feed PK.
package treestore

import (
	"github.com/skycoin/skywire/pkg/cxo/skyobject/registry"
)

// TreeNode is one level of the tree on the wire. Entries are found by Name with a linear
// scan, so keep each level small to moderate.
type TreeNode struct {
	Children registry.Refs `skyobject:"schema=cxo.treestore.TreeEntry"`
}

// TreeEntry is one named position, with exactly one of Sub or Leaf set. Leaf values are
// inline, so move them to a registry.Ref if they grow large.
type TreeEntry struct {
	Name string
	Sub  registry.Ref `skyobject:"schema=cxo.treestore.TreeNode"`
	Leaf []byte
}

// treeEntrySchema is the registered name of TreeEntry.
const treeEntrySchema = "cxo.treestore.TreeEntry"

// Registry registers the TreeStore schema types, shared by publisher and subscriber.
var Registry = registry.NewRegistry(func(r *registry.Reg) {
	r.Register("cxo.treestore.TreeNode", TreeNode{})
	r.Register(treeEntrySchema, TreeEntry{})
})
