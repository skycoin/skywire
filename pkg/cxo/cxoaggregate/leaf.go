// Package cxoaggregate pkg/cxo/cxoaggregate/leaf.go c3-net-discovery
//
// Tree-walk helpers for the aggregators. They tolerate a partial fill, where an unfetched
// object reads as absent, so small leaves can still be recovered.
package cxoaggregate

import (
	"errors"

	"github.com/skycoin/skywire/pkg/cxo/skyobject/registry"
	"github.com/skycoin/skywire/pkg/cxo/treestore"

	skycipher "github.com/skycoin/skycoin/src/cipher"
)

// LeafByName returns the leaf stored directly under n at the given name, without recursion.
func LeafByName(pack registry.Pack, n *treestore.TreeNode, name string) ([]byte, bool) {
	count, err := n.Children.Len(pack)
	if err != nil {
		return nil, false
	}
	for i := range count {
		var entry treestore.TreeEntry
		if _, err := n.Children.ValueByIndex(pack, i, &entry); err != nil {
			if errors.Is(err, registry.ErrInvalidRefs) {
				break // the length is wrong, there is no further child
			}
			continue
		}
		if entry.Name == name && len(entry.Leaf) > 0 {
			return entry.Leaf, true
		}
	}
	return nil, false
}

// ChildByIndex fetches only the child at index, so it needs a dense level in sorted name
// order. It reports a miss if that child is not named want.
func ChildByIndex(pack registry.Pack, n *treestore.TreeNode, index int, want string) (leaf []byte, sub *treestore.TreeNode, ok bool) {
	if index < 0 {
		return nil, nil, false
	}
	count, err := n.Children.Len(pack)
	if err != nil || index >= count {
		return nil, nil, false
	}
	var entry treestore.TreeEntry
	if _, err := n.Children.ValueByIndex(pack, index, &entry); err != nil {
		return nil, nil, false
	}
	if entry.Name != want {
		return nil, nil, false
	}
	if len(entry.Leaf) > 0 {
		return entry.Leaf, nil, true
	}
	if entry.Sub.Hash != (skycipher.SHA256{}) {
		var s treestore.TreeNode
		if err := entry.Sub.Value(pack, &s); err != nil {
			return nil, nil, false
		}
		return nil, &s, true
	}
	return nil, nil, false
}

// ChildByNameSorted binary searches n's children in O(log N) fetches. It needs the level
// sorted by name, not dense.
func ChildByNameSorted(pack registry.Pack, n *treestore.TreeNode, name string) (leaf []byte, sub *treestore.TreeNode, ok bool) {
	count, err := n.Children.Len(pack)
	if err != nil {
		return nil, nil, false
	}
	lo, hi := 0, count-1
	for lo <= hi {
		mid := int(uint(lo+hi) >> 1)
		var entry treestore.TreeEntry
		if _, err := n.Children.ValueByIndex(pack, mid, &entry); err != nil {
			return nil, nil, false // unreadable child: the search can't continue
		}
		switch {
		case entry.Name < name:
			lo = mid + 1
		case entry.Name > name:
			hi = mid - 1
		default:
			if len(entry.Leaf) > 0 {
				return entry.Leaf, nil, true
			}
			if entry.Sub.Hash != (skycipher.SHA256{}) {
				var s treestore.TreeNode
				if err := entry.Sub.Value(pack, &s); err != nil {
					return nil, nil, false
				}
				return nil, &s, true
			}
			return nil, nil, false
		}
	}
	return nil, nil, false
}

// ChildByName returns n's child leaf or sub-node by name. An unfetched child gives
// ok=false instead of an error. Exactly one of leaf or sub is set on ok.
func ChildByName(pack registry.Pack, n *treestore.TreeNode, name string) (leaf []byte, sub *treestore.TreeNode, ok bool) {
	count, err := n.Children.Len(pack)
	if err != nil {
		return nil, nil, false
	}
	for i := range count {
		var entry treestore.TreeEntry
		if _, err := n.Children.ValueByIndex(pack, i, &entry); err != nil {
			if errors.Is(err, registry.ErrInvalidRefs) {
				break // the length is wrong, there is no further child
			}
			continue // this child's index object wasn't fetched; skip it
		}
		if entry.Name != name {
			continue
		}
		if len(entry.Leaf) > 0 {
			return entry.Leaf, nil, true
		}
		if entry.Sub.Hash != (skycipher.SHA256{}) {
			var s treestore.TreeNode
			if err := entry.Sub.Value(pack, &s); err != nil {
				return nil, nil, false // sub-node object not fetched
			}
			return nil, &s, true
		}
		return nil, nil, false
	}
	return nil, nil, false
}
