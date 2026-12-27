//go:build !withoutgotop && !tinygo

// Package cligotop cmd/skywire-cli/commands/gotop/grpcdevice.go c4-vis-cli
package cligotop

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/0magnet/gotop/v4/devices"

	"github.com/skycoin/skywire/pkg/visor/rpcgrpc"
)

// grpcDevice is a gotop device extension that fetches stats from a remote visor via gRPC.
// It replaces gotop's local gopsutil devices, so the widgets show only what
// the visor reports.
type grpcDevice struct {
	client *rpcgrpc.PingClient
	ctx    context.Context
	cancel context.CancelFunc

	mu    sync.RWMutex
	stats *rpcgrpc.SystemStats
	// staleSince is when the stream ended, zero while it runs.
	staleSince time.Time

	// Track if initial data has been received
	initialized chan struct{}
	// failed gets the error of the first stream that ended without data.
	failed chan error
}

var globalGRPCDevice *grpcDevice

// SetupGRPCDevice makes the local visor gotop's only source of CPU, memory and
// temperature readings.
func SetupGRPCDevice(client *rpcgrpc.PingClient, _ string, updateInterval time.Duration, includeProcs bool, procLimit int32) error {
	ctx, cancel := context.WithCancel(context.Background())

	globalGRPCDevice = &grpcDevice{
		client:      client,
		ctx:         ctx,
		cancel:      cancel,
		initialized: make(chan struct{}),
		failed:      make(chan error, 1),
	}

	globalGRPCDevice.register()

	// Start background streaming
	go globalGRPCDevice.streamStats(updateInterval, includeProcs, procLimit)

	// Wait for initial data (with timeout)
	select {
	case <-globalGRPCDevice.initialized:
		return nil
	case <-time.After(10 * time.Second):
		return nil // Proceed anyway, the stream is still tried
	}
}

// ShutdownGRPCDevice shuts down the gRPC device and connection.
func ShutdownGRPCDevice() {
	if globalGRPCDevice != nil {
		globalGRPCDevice.cancel()
	}
}

// SetupRemoteGRPCDevice initializes a gRPC device that fetches stats from a remote visor via DMSG.
// The local visor proxies the connection to the remote visor.
func SetupRemoteGRPCDevice(client *rpcgrpc.PingClient, remotePK string, updateInterval time.Duration, includeProcs bool, procLimit int32) error {
	ctx, cancel := context.WithCancel(context.Background())

	globalGRPCDevice = &grpcDevice{
		client:      client,
		ctx:         ctx,
		cancel:      cancel,
		initialized: make(chan struct{}),
		failed:      make(chan error, 1),
	}

	globalGRPCDevice.register()

	// Start background streaming from remote visor
	go globalGRPCDevice.streamRemoteStats(remotePK, updateInterval, includeProcs, procLimit)

	// Wait for initial data (with timeout)
	select {
	case <-globalGRPCDevice.initialized:
		return nil
	case err := <-globalGRPCDevice.failed:
		cancel()
		return err
	case <-time.After(30 * time.Second):
		cancel()
		return fmt.Errorf("timeout waiting for remote visor stats")
	}
}

func (g *grpcDevice) streamRemoteStats(remotePK string, updateInterval time.Duration, includeProcs bool, procLimit int32) {
	g.streamKeep(func(got func(*rpcgrpc.SystemStats)) error {
		return g.client.StreamRemoteSystemStats(g.ctx, remotePK, updateInterval, includeProcs, procLimit, got)
	})
}

func (g *grpcDevice) streamStats(updateInterval time.Duration, includeProcs bool, procLimit int32) {
	g.streamKeep(func(got func(*rpcgrpc.SystemStats)) error {
		return g.client.StreamSystemStats(g.ctx, updateInterval, includeProcs, procLimit, got)
	})
}

// streamRetryPause is the wait before a stream that ended is opened again.
const streamRetryPause = 2 * time.Second

// streamKeep runs stream again each time it ends, as when a visor restarts.
func (g *grpcDevice) streamKeep(stream func(got func(*rpcgrpc.SystemStats)) error) {
	var first sync.Once
	for {
		err := stream(func(stats *rpcgrpc.SystemStats) {
			if stats.Error != "" {
				g.staleSet()
				return
			}
			g.mu.Lock()
			g.stats, g.staleSince = stats, time.Time{}
			g.mu.Unlock()
			first.Do(func() { close(g.initialized) })
		})
		if g.ctx.Err() != nil {
			return
		}
		g.staleSet()
		if err != nil {
			select {
			case g.failed <- err:
			default:
			}
		}
		select {
		case <-g.ctx.Done():
			return
		case <-time.After(streamRetryPause):
		}
	}
}

func (g *grpcDevice) staleSet() {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.staleSince.IsZero() {
		g.staleSince = time.Now()
	}
}

// staleText says since when the values on screen are old, "" while they are live.
func (g *grpcDevice) staleText() string {
	if g == nil {
		return ""
	}
	g.mu.RLock()
	defer g.mu.RUnlock()
	if g.staleSince.IsZero() {
		return ""
	}
	return "NO DATA SINCE " + g.staleSince.Format(time.TimeOnly) + " "
}

func (g *grpcDevice) shutdown() error {
	g.cancel()
	return g.client.Close()
}

func (g *grpcDevice) updateCPU(cpus map[string]int, _ bool) map[string]error {
	g.mu.RLock()
	defer g.mu.RUnlock()

	if g.stats == nil {
		return nil
	}

	// Use the same naming format as local gopsutil device: "CPU0", "CPU1", etc.
	// This matches cpu_cpu.go's format string "CPU%1d" or "CPU%02d"
	cpuCount := len(g.stats.Cpu)
	formatString := "CPU%d"
	if cpuCount > 10 {
		formatString = "CPU%02d"
	}

	for i, cpu := range g.stats.Cpu {
		key := fmt.Sprintf(formatString, i)
		v := cpu.UsagePercent
		if v > 100 {
			v = 100
		}
		cpus[key] = int(v)
	}

	return nil
}

func (g *grpcDevice) updateMem(mems map[string]devices.MemoryInfo) map[string]error {
	g.mu.RLock()
	defer g.mu.RUnlock()

	if g.stats == nil {
		return nil
	}

	// Use the same naming as local gopsutil device: "Main" and "Swap"
	// This matches mem_mem.go and mem_swap_other.go
	if g.stats.Memory != nil {
		mems["Main"] = devices.MemoryInfo{
			Total:       g.stats.Memory.Total,
			Used:        g.stats.Memory.Used,
			UsedPercent: g.stats.Memory.UsedPercent,
		}
	}

	// Add swap
	if g.stats.Swap != nil && g.stats.Swap.Total > 0 {
		mems["Swap"] = devices.MemoryInfo{
			Total:       g.stats.Swap.Total,
			Used:        g.stats.Swap.Used,
			UsedPercent: g.stats.Swap.UsedPercent,
		}
	}

	return nil
}

func (g *grpcDevice) updateTemp(temps map[string]int) map[string]error {
	g.mu.RLock()
	defer g.mu.RUnlock()

	if g.stats == nil {
		return nil
	}

	// Use the sensor keys directly from the remote system
	// These won't match local sensor names (different hardware),
	// but that's expected - we're showing remote temps, not local ones
	for _, t := range g.stats.Temps {
		temps[t.SensorKey] = int(t.Temperature)
	}

	return nil
}

// register makes g the only CPU, memory and temperature device. Registered next
// to the local gopsutil ones, a remote visor's readings only overwrote the local
// ones they shared a name with, so cores and sensors it lacked stayed local.
func (g *grpcDevice) register() {
	devices.ClearCPU()
	devices.ClearMem()
	devices.ClearTemps()
	devices.RegisterCPU(g.updateCPU)
	devices.RegisterMem(g.updateMem)
	devices.RegisterTemp(g.updateTemp)
	devices.RegisterShutdown(g.shutdown)
}
