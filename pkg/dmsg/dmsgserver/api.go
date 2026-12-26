// Package dmsgserver pkg/dmsg/dmsgserver/api.go c1-net-dmsg
package dmsgserver

import (
	"context"
	"fmt"
	"math"
	"math/big"
	"net"
	"net/http"
	"runtime/debug"
	"sync"
	"time"

	"github.com/pires/go-proxyproto"

	"github.com/skycoin/skywire/pkg/buildinfo"
	"github.com/skycoin/skywire/pkg/cipher"
	dmsg "github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg/metrics"
	"github.com/skycoin/skywire/pkg/httputil"
	"github.com/skycoin/skywire/pkg/logging"
)

// ServerAPI main object of the server
type ServerAPI struct {
	metrics         metrics.Metrics
	startedAt       time.Time
	dmsgServer      *dmsg.Server
	svcLog          *logging.Logger
	sMu             sync.Mutex
	minuteDecValues map[*dmsg.SessionCommon]uint64
	minuteEncValues map[*dmsg.SessionCommon]uint64
	secondDecValues map[*dmsg.SessionCommon]uint64
	secondEncValues map[*dmsg.SessionCommon]uint64
	router          *httputil.Router
}

// NewServerAPI returns a new ServerAPI object, which can be started as a server
func NewServerAPI(r *httputil.Router, log *logging.Logger, m metrics.Metrics) *ServerAPI {
	api := &ServerAPI{
		metrics:         m,
		startedAt:       time.Now(),
		svcLog:          log,
		minuteDecValues: make(map[*dmsg.SessionCommon]uint64),
		minuteEncValues: make(map[*dmsg.SessionCommon]uint64),
		secondDecValues: make(map[*dmsg.SessionCommon]uint64),
		secondEncValues: make(map[*dmsg.SessionCommon]uint64),
		router:          r,
	}
	r.Use(httputil.SetLoggerMiddleware(log))
	r.Get("/health", api.health)
	return api
}

// RunBackgroundTasks is function which runs periodic tasks of dmsg-server.
func (a *ServerAPI) RunBackgroundTasks(ctx context.Context) {
	ticker := time.NewTicker(time.Second * 10)
	//tickerEverySecond := time.NewTicker(time.Second * 1)
	tickerEveryMinute := time.NewTicker(time.Second * 60)
	defer ticker.Stop()
	//defer tickerEverySecond.Stop()
	defer tickerEveryMinute.Stop()
	a.safely("updateInternalState", a.updateInternalState)
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			a.safely("updateInternalState", a.updateInternalState)
		case <-tickerEveryMinute.C:
			a.safely("updateAverageNumberOfPacketsPerMinute", a.updateAverageNumberOfPacketsPerMinute)
			/*case <-tickerEverySecond.C:
			a.updateAverageNumberOfPacketsPerSecond()*/
		}
	}
}

// safely recovers panics in periodic metrics tasks, so they cannot take the server down.
// Nothing served depends on them.
func (a *ServerAPI) safely(name string, fn func()) {
	defer func() {
		if r := recover(); r != nil {
			a.svcLog.Errorf("periodic task %s panicked (recovered, task skipped this tick): %v\n%s",
				name, r, debug.Stack())
		}
	}()
	fn()
}

// SetDmsgServer saves srv in the ServerAPI
func (a *ServerAPI) SetDmsgServer(srv *dmsg.Server) {
	a.sMu.Lock()
	a.dmsgServer = srv
	a.sMu.Unlock()
}

// ListenAndServe runs dmsg Serve and the health endpoint. A non-empty wsURL also serves
// dmsg-over-WebSocket on the main TCP port (docs/design/dmsg-server-protocol-unification.md).
func (a *ServerAPI) ListenAndServe(lAddr, pAddr, httpAddr, wsURL, wtURL string) error {
	errCh := make(chan error, 3)

	dmsgLn, err := net.Listen("tcp", lAddr)
	if err != nil {
		return err
	}
	dmsgLis := &proxyproto.Listener{Listener: dmsgLn, ConnPolicy: optionalProxyHeader}
	go func(l net.Listener, address, ws string) {
		var serr error
		if ws != "" {
			// raw-dmsg + WebSocket on the one port
			serr = a.dmsgServer.ServeWithWS(l, address, ws)
		} else {
			serr = a.dmsgServer.Serve(l, address)
		}
		l.Close() //nolint:errcheck,gosec
		// Label a dead data plane, and use %v so a clean stop still yields an error.
		errCh <- fmt.Errorf("dmsg data-plane server stopped: %v", serr)
	}(dmsgLis, pAddr, wsURL)

	// Also listen on UDP at the TCP port for dmsg-over-QUIC (#2607). Best effort, a bind failure
	// leaves TCP serving.
	if udpConn, uerr := net.ListenPacket("udp", lAddr); uerr != nil {
		logging.MustGetLogger("dmsg_server").WithError(uerr).
			Warn("dmsg-over-QUIC: failed to bind UDP listener; serving TCP only")
	} else {
		defer udpConn.Close() //nolint:errcheck
		go func(udp net.PacketConn, advertised, wt string) {
			// Serves QUIC and, when wt is set, WebTransport on this same UDP socket, split by ALPN.
			serr := a.dmsgServer.ServeUnifiedQUIC(udp, advertised, wt)
			udp.Close() //nolint:errcheck,gosec
			errCh <- fmt.Errorf("dmsg QUIC server stopped: %v", serr)
		}(udpConn, pAddr, wtURL)
	}

	ln, err := net.Listen("tcp", httpAddr)
	if err != nil {
		dmsgLis.Close() //nolint:errcheck,gosec
		return err
	}
	lis := &proxyproto.Listener{Listener: ln, ConnPolicy: optionalProxyHeader}
	srv := &http.Server{
		ReadTimeout:       3 * time.Second,
		WriteTimeout:      3 * time.Second,
		IdleTimeout:       30 * time.Second,
		ReadHeaderTimeout: 3 * time.Second,
		//Addr:              lis,
		Handler: a.router,
	}
	// Serve HTTP in the background so whichever server stops first returns. Otherwise /health
	// reports healthy while the dmsg listener is dead.
	go func() {
		serr := srv.Serve(lis)
		lis.Close() //nolint:errcheck,gosec
		errCh <- fmt.Errorf("dmsg http health server stopped: %v", serr)
	}()

	err = <-errCh
	// One half died — tear the other down so we don't leak a half-dead server.
	dmsgLis.Close() //nolint:errcheck,gosec
	lis.Close()     //nolint:errcheck,gosec
	return err
}

// Close closes connection to both http server and dmsg server
func (a *ServerAPI) Close() error {
	return a.dmsgServer.Close()
}

// Health serves health page
func (a *ServerAPI) health(w http.ResponseWriter, r *http.Request) {
	info := buildinfo.Get()
	httputil.WriteJSON(w, r, http.StatusOK, httputil.HealthCheckResponse{
		BuildInfo: info,
		StartedAt: a.startedAt,
	})
}

// UpdateInternalState is background function which updates numbers of clients.
func (a *ServerAPI) updateInternalState() {
	if a.dmsgServer != nil {
		a.metrics.SetClientsCount(int64(len(a.dmsgServer.GetSessions())))
	}
}

// UpdateAverageNumberOfPacketsPerMinute is function which needs to called every minute.
func (a *ServerAPI) updateAverageNumberOfPacketsPerMinute() {
	if a.dmsgServer != nil {
		a.sMu.Lock()
		defer a.sMu.Unlock()

		newDecValues, newEncValues, average := calculateThroughput(
			a.dmsgServer.GetSessions(),
			a.minuteDecValues,
			a.minuteEncValues,
		)

		a.metrics.SetPacketsPerMinute(average)

		a.minuteDecValues = newDecValues
		a.minuteEncValues = newEncValues
	}
}

// TODO (darkrengarius): reimplement updateAverageNumberOfPacketsPerSecond efficiently, to be
// called every second (old code is commented out).

func calculateThroughput(
	sessions map[cipher.PubKey]*dmsg.SessionCommon,
	previousDecValues map[*dmsg.SessionCommon]uint64,
	previousEncValues map[*dmsg.SessionCommon]uint64,
) (
	map[*dmsg.SessionCommon]uint64,
	map[*dmsg.SessionCommon]uint64,
	uint64,
) {

	var average uint64 = math.MaxUint64
	total := big.NewInt(0)
	count := big.NewInt(0)
	bigOne := big.NewInt(1)
	newDecValues := make(map[*dmsg.SessionCommon]uint64)
	newEncValues := make(map[*dmsg.SessionCommon]uint64)
	for _, session := range sessions {
		// Skip sessions with no noise state. Recording zero would look like a uint64 overflow in the
		// delta and report bogus throughput.
		currentDecValue, currentEncValue, ok := session.NonceValues()
		if !ok {
			continue
		}

		newDecValues[session] = currentDecValue
		newEncValues[session] = currentEncValue

		previousDecValue := previousDecValues[session]
		previousEncValue := previousEncValues[session]
		if currentDecValue != previousDecValue {
			if currentDecValue < previousDecValue {
				// overflow happened
				tmp := new(big.Int).SetUint64(currentDecValue)
				total = total.Add(total, tmp)
				tmp = new(big.Int).SetUint64(math.MaxUint64 - previousDecValue)
				total = total.Add(total, tmp)
			} else {
				tmp := new(big.Int).SetUint64(currentDecValue - previousDecValue)
				total = total.Add(total, tmp)
			}
			count = count.Add(count, bigOne)
		}
		if currentEncValue != previousEncValue {
			if currentEncValue < previousEncValue {
				// overflow happened
				tmp := new(big.Int).SetUint64(currentEncValue)
				total = total.Add(total, tmp)
				tmp = new(big.Int).SetUint64(math.MaxUint64 - previousEncValue)
				total = total.Add(total, tmp)
			} else {
				tmp := new(big.Int).SetUint64(currentEncValue - previousEncValue)
				total = total.Add(total, tmp)
			}
			count = count.Add(count, bigOne)
		}
	}
	if count.Uint64() == uint64(0) {
		average = 0
	} else {
		res := total.Div(total, count)
		if res.IsUint64() {
			average = res.Uint64()
		}
	}
	return newDecValues, newEncValues, average
}

// optionalProxyHeader accepts connections with or without a PROXY header. The library default
// REQUIRE rejects direct dmsg clients and health checks.
func optionalProxyHeader(proxyproto.ConnPolicyOptions) (proxyproto.Policy, error) {
	return proxyproto.USE, nil
}
