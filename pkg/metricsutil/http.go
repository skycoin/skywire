// Package metricsutil pkg/metricsutil/http.go c0-com-util

package metricsutil

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/pprof"
	"time"

	"github.com/0magnet/metrics"

	"github.com/skycoin/skywire/pkg/buildinfo"
	"github.com/skycoin/skywire/pkg/httputil"
	"github.com/skycoin/skywire/pkg/logging"
)

// AddMetricsHandler adds a prometheus-format Handle at '/metrics' to the provided serve mux.
func AddMetricsHandler(mux *httputil.Router) {
	mux.HandleFunc("/metrics", func(w http.ResponseWriter, _ *http.Request) {
		metrics.WritePrometheus(w, true)
	})
}

// ServePProf starts a pprof debug server on the given address.
// The serviceName is exposed at /debug/service so operators can identify
// which service a pprof endpoint belongs to.
func ServePProf(log logging.FieldLogger, addr, serviceName string) {
	if addr == "" {
		return
	}

	startTime := time.Now()
	mux := http.NewServeMux()

	// Service identifier
	mux.HandleFunc("/debug/service", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		fmt.Fprintln(w, serviceName) //nolint:errcheck
	})

	// Health/version endpoint
	mux.HandleFunc("/health", func(w http.ResponseWriter, _ *http.Request) {
		info := buildinfo.Get()
		w.Header().Set("Content-Type", "application/json")
		resp := map[string]any{
			"service_name": serviceName,
			"build_info":   info,
			"started_at":   startTime.Format(time.RFC3339),
		}
		json.NewEncoder(w).Encode(resp) //nolint:errcheck,gosec
	})

	// Standard pprof handlers
	mux.HandleFunc("/debug/pprof/", pprof.Index)
	mux.HandleFunc("/debug/pprof/cmdline", pprof.Cmdline)
	mux.HandleFunc("/debug/pprof/profile", pprof.Profile)
	mux.HandleFunc("/debug/pprof/symbol", pprof.Symbol)
	mux.HandleFunc("/debug/pprof/trace", pprof.Trace)

	for _, profile := range []string{"heap", "goroutine", "goroutineleak", "threadcreate", "block", "mutex", "allocs"} {
		mux.Handle("/debug/pprof/"+profile, pprof.Handler(profile))
	}

	go func() {
		log.WithField("addr", addr).WithField("service", serviceName).Info("Starting pprof server")
		server := &http.Server{
			Addr:              addr,
			Handler:           mux,
			ReadHeaderTimeout: 10 * time.Second,
			ReadTimeout:       30 * time.Second,
			WriteTimeout:      30 * time.Second,
			IdleTimeout:       60 * time.Second,
		}
		if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.WithError(err).Error("pprof server failed")
		}
	}()
}

// metricsBindRetry is the pause between tries to listen, as an earlier run of the same
// service may still be closing.
var metricsBindRetry = 5 * time.Second

// ServeHTTPMetrics serves metrics on addr until ctx ends. A failure is only logged.
func ServeHTTPMetrics(ctx context.Context, log logging.FieldLogger, addr string) {
	if addr == "" {
		return
	}

	r := httputil.NewRouter()

	r.Use(httputil.RequestID)
	r.Use(httputil.RealIP) //nolint:staticcheck
	r.Use(httputil.NewLogMiddleware(log))
	r.Use(httputil.Recoverer)

	AddMetricsHandler(r)

	log.WithField("addr", addr).Info("Serving metrics.")
	go func() {
		for {
			err := metricsServe(ctx, addr, r)
			if ctx.Err() != nil {
				return
			}
			log.WithError(err).WithField("addr", addr).Warn("Metrics not served, trying again.")
			select {
			case <-ctx.Done():
				return
			case <-time.After(metricsBindRetry):
			}
		}
	}()
}

func metricsServe(ctx context.Context, addr string, h http.Handler) error {
	srv := &http.Server{Addr: addr, Handler: h, ReadHeaderTimeout: 10 * time.Second}
	defer context.AfterFunc(ctx, func() { srv.Close() })() //nolint:errcheck,gosec
	return srv.ListenAndServe()
}
