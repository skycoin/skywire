// Package ptyfswebdav pkg/ptyfswebdav/listing_cache.go c3-vis-pty
package ptyfswebdav

import (
	"path"
	"strings"
	"sync"
	"time"

	"github.com/skycoin/skywire/pkg/ptyfsdocuments"
)

// listingKeep is how long a listing answers for the files in it. A client asks
// for every file of a folder it lists, and for many names that do not exist.
const listingKeep = 5 * time.Second

// listingsMax is the number of entries at which old ones are removed.
const listingsMax = 256

type listingSeen struct {
	at     time.Time
	docs   []ptyfsdocuments.Document
	byName map[string]int
	// changed holds the names changed through the drive since.
	changed map[string]bool
}

type documentSeen struct {
	at  time.Time
	doc ptyfsdocuments.Document
}

// listingCache holds what the peer said last. The zero value is ready.
type listingCache struct {
	mu        sync.Mutex
	changes   uint64
	listings  map[string]*listingSeen
	documents map[string]documentSeen
}

// changeCount returns a number that grows with each change through the drive.
// What was asked before a change is not kept.
func (c *listingCache) changeCount() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.changes
}

// document looks name up. known is false when the peer has to be asked.
func (c *listingCache) document(name string) (doc ptyfsdocuments.Document, known, exists bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if d, ok := c.documents[name]; ok && time.Since(d.at) < listingKeep {
		return d.doc, true, true
	}
	dir, base := path.Split(name)
	l := c.listings[path.Clean(dir)]
	if base == "" || l == nil || time.Since(l.at) >= listingKeep || l.changed[base] {
		return doc, false, false
	}
	i, ok := l.byName[base]
	if !ok {
		return doc, true, false
	}
	return l.docs[i], true, true
}

// listing returns the listing of the directory name while nothing in it changed.
func (c *listingCache) listing(name string) ([]ptyfsdocuments.Document, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	l := c.listings[name]
	if l == nil || time.Since(l.at) >= listingKeep || len(l.changed) > 0 {
		return nil, false
	}
	return l.docs, true
}

func (c *listingCache) listingAdd(name string, docs []ptyfsdocuments.Document, changes uint64) {
	byName := make(map[string]int, len(docs))
	for i, doc := range docs {
		byName[doc.Name] = i
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if changes != c.changes {
		return
	}
	c.oldRemove()
	c.listings[name] = &listingSeen{at: time.Now(), docs: docs, byName: byName, changed: map[string]bool{}}
}

func (c *listingCache) documentAdd(name string, doc ptyfsdocuments.Document, changes uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if changes != c.changes {
		return
	}
	c.oldRemove()
	c.documents[name] = documentSeen{at: time.Now(), doc: doc}
}

// oldRemove makes the maps and drops expired entries. c.mu is held.
func (c *listingCache) oldRemove() {
	if c.listings == nil {
		c.listings, c.documents = map[string]*listingSeen{}, map[string]documentSeen{}
	}
	if len(c.listings)+len(c.documents) < listingsMax {
		return
	}
	for name, l := range c.listings {
		if time.Since(l.at) >= listingKeep {
			delete(c.listings, name)
		}
	}
	for name, d := range c.documents {
		if time.Since(d.at) >= listingKeep {
			delete(c.documents, name)
		}
	}
}

// forget drops what is known of name, which changed, and of all below it.
func (c *listingCache) forget(name string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.changes++
	dir, base := path.Split(name)
	dir = path.Clean(dir)
	delete(c.documents, dir)
	if l := c.listings[dir]; l != nil {
		l.changed[base] = true
	}
	below := strings.TrimSuffix(name, "/") + "/"
	for at := range c.listings {
		if at == name || strings.HasPrefix(at, below) {
			delete(c.listings, at)
		}
	}
	for at := range c.documents {
		if at == name || strings.HasPrefix(at, below) {
			delete(c.documents, at)
		}
	}
}
