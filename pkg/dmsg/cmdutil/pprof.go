// Package cmdutil pkg/dmsg/cmdutil/pprof.go c1-net-dmsg
package cmdutil

import (
	"encoding/json"
	"net/http"
	"os"
	"runtime"
	rpprof "runtime/pprof"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/gcmon"
	"github.com/skycoin/skywire/pkg/logging"
)

// CacheStatsSource reads the counters of a cache, such as noise.GetCacheStats.
type CacheStatsSource func() cipher.CacheStats

// cacheStatsHandler serves the signature-verify and noise DH cache counters as JSON at
// /debug/cache, beside the pprof endpoints.
func cacheStatsHandler(dhCache CacheStatsSource) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		out := map[string]any{
			"verify_cache": cacheStatsFields(cipher.GetVerifyCacheStats()),
			"dh_cache":     cacheStatsFields(dhCache()),
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(out) //nolint:errcheck
	}
}

func cacheStatsFields(stats cipher.CacheStats) map[string]any {
	return map[string]any{
		"hits":      stats.Hits,
		"misses":    stats.Misses,
		"evictions": stats.Evictions,
		"size":      stats.Size,
		"capacity":  stats.Capacity,
		"hit_rate":  hitRate(stats.Hits, stats.Misses),
	}
}

func hitRate(hits, misses uint64) float64 {
	total := hits + misses
	if total == 0 {
		return 0
	}
	return float64(hits) / float64(total)
}

// InitPProf starts profiling in mode http, cpu, mem, mutex, block or trace (empty is a
// no-op) and returns a stop function to call at shutdown. Mode http also serves dhCache.
func InitPProf(log *logging.Logger, mode string, addr string, dhCache CacheStatsSource) func() { //nolint:gocyclo
	noop := func() {}

	switch mode {
	case "http":
		startPProfHTTP(log, addr, false, dhCache)
		time.Sleep(100 * time.Millisecond)
		return noop

	case "cpu":
		f, err := os.Create("cpu.pprof")
		if err != nil {
			log.Errorf("failed to create cpu.pprof: %v", err)
			return noop
		}
		if err := rpprof.StartCPUProfile(f); err != nil {
			log.Errorf("failed to start CPU profile: %v", err)
			if err := f.Close(); err != nil {
				log.Errorf("failed to close cpu.pprof: %v", err)
			}
			return noop
		}
		log.Info("CPU profiling started, will write to cpu.pprof on shutdown")
		return func() {
			rpprof.StopCPUProfile()
			if err := f.Close(); err != nil {
				log.Errorf("failed to close cpu.pprof: %v", err)
			}
			log.Info("CPU profile written to cpu.pprof")
		}

	case "mem":
		log.Info("Memory profiling enabled, will write to mem.pprof on shutdown")
		return func() {
			f, err := os.Create("mem.pprof")
			if err != nil {
				log.Errorf("failed to create mem.pprof: %v", err)
				return
			}
			defer f.Close() //nolint:errcheck,gosec
			runtime.GC()
			if err := rpprof.WriteHeapProfile(f); err != nil {
				log.Errorf("failed to write memory profile: %v", err)
				return
			}
			log.Info("Memory profile written to mem.pprof")
		}

	case "mutex":
		runtime.SetMutexProfileFraction(1)
		log.Info("Mutex profiling enabled, will write to mutex.pprof on shutdown")
		return func() {
			f, err := os.Create("mutex.pprof")
			if err != nil {
				log.Errorf("failed to create mutex.pprof: %v", err)
				return
			}
			defer f.Close() //nolint:errcheck,gosec
			if err := rpprof.Lookup("mutex").WriteTo(f, 0); err != nil {
				log.Errorf("failed to write mutex profile: %v", err)
				return
			}
			log.Info("Mutex profile written to mutex.pprof")
		}

	case "block":
		runtime.SetBlockProfileRate(1)
		log.Info("Block profiling enabled, will write to block.pprof on shutdown")
		return func() {
			f, err := os.Create("block.pprof")
			if err != nil {
				log.Errorf("failed to create block.pprof: %v", err)
				return
			}
			defer f.Close() //nolint:errcheck,gosec
			if err := rpprof.Lookup("block").WriteTo(f, 0); err != nil {
				log.Errorf("failed to write block profile: %v", err)
				return
			}
			log.Info("Block profile written to block.pprof")
		}

	case "trace":
		startPProfHTTP(log, addr, true, dhCache)
		time.Sleep(100 * time.Millisecond)
		return noop

	case "":
		// no-op

	default:
		log.Errorf("unknown pprof mode %q, supported: [ cpu | mem | mutex | block | trace | http ]", mode)
	}

	return noop
}

// startPProfHTTP serves pprof on a locked OS thread, so it gets CPU time even when
// goroutines saturate the runtime.
func startPProfHTTP(log *logging.Logger, addr string, traceOnly bool, dhCache CacheStatsSource) {
	// Reserve an extra OS thread for the pprof server so it doesn't
	// compete with application goroutines for GOMAXPROCS slots.
	runtime.GOMAXPROCS(runtime.GOMAXPROCS(0) + 1)

	go func() {
		// Lock to an OS thread so the kernel schedules this apart from Go's scheduler.
		runtime.LockOSThread()

		mux := http.NewServeMux()
		registerPprofHandlers(mux, traceOnly)
		if traceOnly {
			log.Infof("Serving trace endpoint on http://%s/debug/pprof/trace (dedicated thread)", addr)
		} else {
			mux.HandleFunc("/debug/cache", cacheStatsHandler(dhCache))
			mux.Handle("/debug/gctrace", gcmon.DefaultHandler())
			log.Infof("Serving pprof on http://%s (dedicated thread); cipher+DH cache stats at /debug/cache", addr)
		}

		srv := &http.Server{
			Addr:              addr,
			Handler:           mux,
			ReadHeaderTimeout: 5 * time.Second,
			WriteTimeout:      30 * time.Second,
		}
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Errorf("pprof http server failed: %v", err)
		}
	}()
}
