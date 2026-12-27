// Package services pkg/services/services.go c3-vis-appsvc
//
// Runs several deployment services in one process, each built by a Factory from
// services.json, with its own HTTP listener as in the multi-container setup.
package services

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"

	"github.com/skycoin/skywire/pkg/logging"
)

// Service is what a Factory returns. Run blocks until ctx is canceled or a fatal error, and
// there is no Stop method.
type Service interface {
	Run(ctx context.Context) error
}

// Factory builds a Service from a block, the full JSON object including "type", which
// factories usually ignore.
type Factory func(raw json.RawMessage, log *logging.Logger) (Service, error)

// File is the on-disk shape of services.json. Each Block keeps its full JSON, so factories do
// not lose fields the framework does not know.
type File struct {
	Services []Block `json:"services"`
}

// Block is one service entry. UnmarshalJSON pulls the type marker
// out and stashes the full block bytes on Raw for the factory.
type Block struct {
	Type string
	Name string
	Raw  json.RawMessage

	// LogLevel is the block's optional "log_level", read here so the supervisor can pick a shared
	// level before building. Each factory still reads its own.
	LogLevel string
}

// UnmarshalJSON captures "type", "name" and the full block bytes, so service-specific fields
// reach the factory through Raw.
func (b *Block) UnmarshalJSON(data []byte) error {
	if string(data) == "null" {
		return nil
	}
	var probe struct {
		Type     string `json:"type"`
		Name     string `json:"name,omitempty"`
		LogLevel string `json:"log_level,omitempty"`
	}
	if err := json.Unmarshal(data, &probe); err != nil {
		return fmt.Errorf("services: parse block header: %w", err)
	}
	if probe.Type == "" {
		return fmt.Errorf("services: block missing required \"type\" field")
	}
	b.Type = probe.Type
	b.Name = probe.Name
	b.LogLevel = probe.LogLevel
	b.Raw = make(json.RawMessage, len(data))
	copy(b.Raw, data)
	return nil
}

// Label returns the block's name, or its type when unnamed, for log prefixes.
func (b *Block) Label() string {
	if b.Name != "" {
		return b.Name
	}
	return b.Type
}

var (
	registryMu sync.RWMutex
	registry   = map[string]Factory{}
)

// Register installs a Factory for svcType, called from each service's init(). A duplicate
// panics.
func Register(svcType string, f Factory) {
	registryMu.Lock()
	defer registryMu.Unlock()
	if _, dup := registry[svcType]; dup {
		panic(fmt.Sprintf("services: duplicate registration for type %q", svcType))
	}
	registry[svcType] = f
}

// Lookup returns the Factory for svcType, exported so the CLI can list the available types
// before building.
func Lookup(svcType string) (Factory, bool) {
	registryMu.RLock()
	defer registryMu.RUnlock()
	f, ok := registry[svcType]
	return f, ok
}

// RegisteredTypes returns the sorted service types, for CLI errors and `skywire svc run
// --list`.
func RegisteredTypes() []string {
	registryMu.RLock()
	defer registryMu.RUnlock()
	out := make([]string, 0, len(registry))
	for t := range registry {
		out = append(out, t)
	}
	sortStrings(out)
	return out
}

// sortStrings is a small dependency-free sort to avoid pulling in
// "sort" just for one call site.
func sortStrings(s []string) {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && s[j-1] > s[j]; j-- {
			s[j-1], s[j] = s[j], s[j-1]
		}
	}
}
