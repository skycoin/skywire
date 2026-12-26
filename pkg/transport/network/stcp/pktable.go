// Package stcp pkg/transport/network/stcp/pktable.go c2-net-transport
package stcp

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/skycoin/skywire/pkg/cipher"
)

const expectedFieldsLen = 2

// PKTable associates public keys to tcp addresses.
type PKTable interface {
	Addr(pk cipher.PubKey) (string, bool)
	PubKey(addr string) (cipher.PubKey, bool)
	SetAddr(pk cipher.PubKey, addr string)
	Count() int
}

type memoryTable struct {
	// mu guards entries and reverse, as concurrent autoconnect dials call SetAddr.
	mu      sync.RWMutex
	entries map[cipher.PubKey]string
	reverse map[string]cipher.PubKey
}

// NewTable instantiates a memory implementation of PKTable.
func NewTable(entries map[cipher.PubKey]string) PKTable {
	if entries == nil {
		// Make the map, as callers pass nil and the first SetAddr would panic.
		entries = make(map[cipher.PubKey]string)
	}
	reverse := make(map[string]cipher.PubKey, len(entries))
	for pk, addr := range entries {
		reverse[addr] = pk
	}

	return &memoryTable{
		entries: entries,
		reverse: reverse,
	}
}

// NewTableFromFile is similar to NewTable, but grabs predefined values
// from a file specified in 'path'.
func NewTableFromFile(path string) (PKTable, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}

	f, err := os.Open(filepath.Clean(path))
	if err != nil {
		return nil, err
	}

	defer func() {
		if err := f.Close(); err != nil {
			// No module logger is in scope in this low-level table package;
			// route to stderr rather than leaking a raw line to stdout.
			fmt.Fprintln(os.Stderr, "stcp: failed to close pk-table file:", err)
		}
	}()

	var (
		entries = make(map[cipher.PubKey]string)
		s       = bufio.NewScanner(f)
	)

	for s.Scan() {
		fields := strings.Fields(s.Text())

		if len(fields) != expectedFieldsLen {
			return nil, errors.New("pk file is invalid: each line should have two fields")
		}

		var pk cipher.PubKey
		if err := pk.UnmarshalText([]byte(fields[0])); err != nil {
			return nil, fmt.Errorf("pk file is invalid: each line should have two fields: %w", err)
		}

		entries[pk] = fields[1]
	}

	return NewTable(entries), nil
}

// Addr obtains the address associated with the given public key.
func (mt *memoryTable) Addr(pk cipher.PubKey) (string, bool) {
	mt.mu.RLock()
	defer mt.mu.RUnlock()
	addr, ok := mt.entries[pk]
	return addr, ok
}

// PubKey obtains the public key associated with the given public key.
func (mt *memoryTable) PubKey(addr string) (cipher.PubKey, bool) {
	mt.mu.RLock()
	defer mt.mu.RUnlock()
	pk, ok := mt.reverse[addr]
	return pk, ok
}

// SetAddr associates a public key with an address at runtime.
func (mt *memoryTable) SetAddr(pk cipher.PubKey, addr string) {
	mt.mu.Lock()
	defer mt.mu.Unlock()
	mt.entries[pk] = addr
	mt.reverse[addr] = pk
}

// Count returns the number of entries within the PKTable implementation.
func (mt *memoryTable) Count() int {
	mt.mu.RLock()
	defer mt.mu.RUnlock()
	return len(mt.entries)
}
