// Package noop pkg/services/noop/noop.go c3-vis-appsvc
//
// The "noop" service tests the pkg/services framework. It logs "tick" every tick_seconds
// (default 30) until ctx cancels, and a value below 0 disables it.
package noop

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/services"
)

// Type is the registry key used in services.json.
const Type = "noop"

func init() {
	services.Register(Type, factory)
}

// Config is the JSON shape of a noop block, minimal because it only validates the pipeline.
type Config struct {
	Type        string `json:"type"`
	Name        string `json:"name,omitempty"`
	TickSeconds int    `json:"tick_seconds,omitempty"`
}

// service is the runnable instance built from a block. It is unexported because operators use
// it through the Factory and JSON.
type service struct {
	cfg Config
	log *logging.Logger
}

func factory(raw json.RawMessage, log *logging.Logger) (services.Service, error) {
	var c Config
	if err := json.Unmarshal(raw, &c); err != nil {
		return nil, fmt.Errorf("noop: parse config: %w", err)
	}
	return &service{cfg: c, log: log}, nil
}

func (s *service) Run(ctx context.Context) error {
	tick := s.cfg.TickSeconds
	if tick == 0 {
		tick = 30
	}
	if tick < 0 {
		// Negative disables ticking entirely — useful as a
		// "this service exists but does nothing" placeholder.
		s.log.Info("noop service running (no tick)")
		<-ctx.Done()
		return nil
	}
	t := time.NewTicker(time.Duration(tick) * time.Second)
	defer t.Stop()
	s.log.WithField("interval_seconds", tick).Info("noop service ticking")
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
			s.log.Info("tick")
		}
	}
}
