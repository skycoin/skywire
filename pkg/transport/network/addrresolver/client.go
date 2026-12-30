// Package addrresolver pkg/transport/network/addrresolver/client.go c2-net-transport
package addrresolver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/httpauthclient"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/netutil"
	types "github.com/skycoin/skywire/pkg/transport/types"
)

const (
	// sudphPriority is used to set an order how connection filters apply.
	sudphPriority            = 1
	stcprBindPath            = "/bind/stcpr"
	quicBindPath             = "/bind/quic"
	wtBindPath               = "/bind/wt"
	addrChSize               = 1024
	udpKeepHeartbeatInterval = 10 * time.Second
	sudphReRegisterInterval  = 90 * time.Second
	// UDPKeepHeartbeatMessage is used as a heartbeat packet to keep connection alive.
	UDPKeepHeartbeatMessage = "heartbeat"
	defaultUDPPort          = "30178"
	// stcprBindPublicIPWait bounds BindSTCPR's wait for the async public IP, covering the dmsg
	// and STUN lookups. On timeout the re-registration loop sends it later.
	stcprBindPublicIPWait = 35 * time.Second
	// UDPDelBindMessage is used as a deletebind packet on visor shutdown.
	UDPDelBindMessage = "delBind"
	// sudphReconnectInitialBackoff is the first retry sleep after a SUDPH connection to AR dies.
	// It doubles up to sudphReconnectMaxBackoff.
	sudphReconnectInitialBackoff = 2 * time.Second
	// sudphReconnectMaxBackoff caps the reconnect sleep so a long AR
	// outage doesn't push the retry interval out indefinitely.
	sudphReconnectMaxBackoff = 60 * time.Second
	// sudphARReadTimeout treats a silent AR as dead, the only reliable signal over KCP where
	// writes keep succeeding. It is about 4 missed heartbeat echoes.
	sudphARReadTimeout = 40 * time.Second
)

var (
	// ErrNoEntry means that there exists no entry for this PK.
	ErrNoEntry = errors.New("no entry for this PK")
	// ErrNotReady is returned when address resolver is not ready.
	ErrNotReady = errors.New("address resolver is not ready")
	// ErrNoTransportsFound returned when no transports are found.
	ErrNoTransportsFound = errors.New("failed to get response data from AR transports endpoint")
	// ErrBindingDisabled is returned by BindSUDPH after DisableBinding.
	ErrBindingDisabled = errors.New("address resolver registration is disabled")
)

// BindDisabler is implemented by clients that can stop registering this visor
// while still resolving peers.
type BindDisabler interface {
	DisableBinding()
}

// Error is the object returned to the client when there's an error.
type Error struct {
	Error string `json:"error"`
}

//go:generate mockery --name APIClient --case underscore --inpackage

// APIClient implements address resolver API client.
type APIClient interface {
	BindSTCPR(ctx context.Context, port string) error
	BindQUIC(ctx context.Context, port string) error
	// BindWT registers the WebTransport UDP port and the SHA-256 hex of the self-signed cert,
	// which dialers pin.
	BindWT(ctx context.Context, port, certHash, nextCertHash string) error
	Resolve(ctx context.Context, netType string, pk cipher.PubKey) (VisorData, error)
	Transports(ctx context.Context) (map[cipher.PubKey][]string, error)
	TransportsType(ctx context.Context, tpType types.Type) (map[cipher.PubKey][]string, error)
	Addresses(ctx context.Context) string
	LocalPublicIP() string
	// SetPublicIP records the public IPs once determined. Empty strings mean none are available
	// and unblock pending binds.
	SetPublicIP(publicIP, publicIPv6 string)
	Close() error
}

// VisorData stores visor data. RemoteAddr is the reachable IPv4 host:port and RemoteAddrV6
// the optional IPv6 one, empty for v4-only visors or older ARs (#1525).
type VisorData struct {
	RemoteAddr   string `json:"remote_addr"`
	RemoteAddrV6 string `json:"remote_addr_v6,omitempty"`
	Local        bool   `json:"is_local,omitempty"`
	LocalAddresses
}

// httpClient implements APIClient for the address resolver. httpClientV6, if non-nil, sends a
// second bind so AR learns the v6 address (#1525).
type httpClient struct {
	// fastResolve, when set, answers lookups other than sudph before HTTP.
	fastResolve atomic.Pointer[FastResolve]
	// bindOff makes every bind a no-op, so peers cannot resolve this visor.
	bindOff atomic.Bool
	// notFound remembers recent "no entry" answers (see notFoundFor).
	notFound notFoundCache
	// udpRes tracks sudph lookups sent on the control connection.
	udpRes         udpResolver
	log            *logging.Logger
	mLog           *logging.MasterLogger
	httpClient     *httpauthclient.Client
	httpClientV6   *httpauthclient.Client
	pk             cipher.PubKey
	sk             cipher.SecKey
	remoteHTTPAddr string
	remoteHTTPURL  *url.URL
	remoteUDPAddr  string
	sudphConn      net.PacketConn
	sudphArConn    net.Conn
	sudphArConnMu  sync.Mutex
	sudphLocalAddr LocalAddresses
	sudphStats     sudphControlCounters
	// clientPublicIP and clientPublicIPv6 are declared to AR on bind. They may arrive later, so
	// guard every access with pubIPMu.
	pubIPMu          sync.RWMutex
	clientPublicIP   string
	clientPublicIPv6 string
	// ipReady closes once the public IP is known or unavailable, at once if supplied. The bind
	// path waits on it, bounded.
	ipReady        chan struct{}
	ipReadyOnce    sync.Once
	ready          chan struct{}
	closed         chan struct{}
	delBindSudphWg sync.WaitGroup

	// bindPublishHook gets each successful bind to mirror it to CXO (init_ar_bind_cxo.go).
	// Guarded by bindHookMu, and never blocks the bind path.
	bindHookMu      sync.RWMutex
	bindPublishHook func(netType string, payload LocalAddresses)

	// cxoHealthy reports CXO bind feed health and AR's subscription epoch. An unchanged re-bind
	// on that epoch skips HTTP. bound holds the last accepted payloads, under boundMu.
	cxoHealthy func() (bool, uint64)
	boundMu    sync.Mutex
	bound      map[string]boundBind
}

// boundBind is the last payload the AR accepted for one transport type, and
// the CXO keepalive epoch at the time.
type boundBind struct {
	raw   []byte
	epoch uint64
}

// BindPublisher is an optional extension to mirror AR bindings, kept off APIClient so mocks
// and TinyGo clients need no change.
type BindPublisher interface {
	// SetBindPublishHook installs or clears fn, which gets the transport type wire name and the
	// registered LocalAddresses.
	SetBindPublishHook(fn func(netType string, payload LocalAddresses))
	// SetCXOKeepaliveHealthyFunc installs or clears fn. While healthy on the last bind's epoch,
	// an unchanged re-bind skips the POST.
	SetCXOKeepaliveHealthyFunc(fn func() (healthy bool, epoch uint64))
}

// SetBindPublishHook implements BindPublisher.
func (c *httpClient) SetBindPublishHook(fn func(netType string, payload LocalAddresses)) {
	c.bindHookMu.Lock()
	c.bindPublishHook = fn
	c.bindHookMu.Unlock()
}

// SetCXOKeepaliveHealthyFunc implements BindPublisher.
func (c *httpClient) SetCXOKeepaliveHealthyFunc(fn func() (healthy bool, epoch uint64)) {
	c.boundMu.Lock()
	c.cxoHealthy = fn
	c.boundMu.Unlock()
}

// cxoKeepsBindAlive reports whether an identical re-bind can skip the POST because the CXO
// keepalive is healthy on the same epoch.
func (c *httpClient) cxoKeepsBindAlive(netType string, payload LocalAddresses) bool {
	c.boundMu.Lock()
	health, last := c.cxoHealthy, c.bound[netType]
	c.boundMu.Unlock()
	if health == nil || last.raw == nil {
		return false
	}
	if healthy, epoch := health(); !healthy || epoch != last.epoch {
		return false
	}
	raw, err := json.Marshal(payload)
	return err == nil && bytes.Equal(raw, last.raw)
}

// noteBound records payload as the one the AR just accepted for netType.
func (c *httpClient) noteBound(netType string, payload LocalAddresses) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return
	}
	c.boundMu.Lock()
	var epoch uint64
	if c.cxoHealthy != nil {
		_, epoch = c.cxoHealthy()
	}
	if c.bound == nil {
		c.bound = make(map[string]boundBind)
	}
	c.bound[netType] = boundBind{raw: raw, epoch: epoch}
	c.boundMu.Unlock()
}

// NetworkMover refreshes every registration after a network change. It is kept off APIClient
// so mocks and browser clients need no change.
type NetworkMover interface {
	// NetworkMoved makes every next bind reach AR and drops the SUDPH session, which reconnects
	// with a fresh payload.
	NetworkMoved()
}

// NetworkMoved implements NetworkMover.
func (c *httpClient) NetworkMoved() {
	c.boundMu.Lock()
	c.bound = nil
	c.boundMu.Unlock()
	if c.isClosed() {
		return
	}
	c.sudphArConnMu.Lock()
	conn := c.sudphArConn
	c.sudphArConnMu.Unlock()
	if conn != nil {
		_ = conn.Close() //nolint:errcheck,gosec
	}
}

// forgetBound drops the memo for netType so its next bind reaches the AR.
func (c *httpClient) forgetBound(netType string) {
	c.boundMu.Lock()
	delete(c.bound, netType)
	c.boundMu.Unlock()
}

// fireBindPublishHook invokes the installed bind-publish hook, if any. Safe to
// call with the hook unset. Never panics on a nil hook.
func (c *httpClient) fireBindPublishHook(netType string, payload LocalAddresses) {
	c.bindHookMu.RLock()
	hook := c.bindPublishHook
	c.bindHookMu.RUnlock()
	if hook != nil {
		hook(netType, payload)
	}
}

// NewHTTP creates a client that signs requests (SW-Public, SW-Nonce, SW-Sig). With a dmsg://
// AR the SUDPH UDP address comes from /health, if published.
func NewHTTP(remoteAddr string, pk cipher.PubKey, sk cipher.SecKey, httpC, httpCV6 *http.Client, clientPublicIP, clientPublicIPv6 string, log *logging.Logger, mLog *logging.MasterLogger) (APIClient, error) {
	remoteURL, err := url.Parse(remoteAddr)
	if err != nil {
		return nil, fmt.Errorf("parse URL: %w", err)
	}

	var remoteUDP string
	if remoteURL.Scheme != "dmsg" {
		remoteUDP = remoteURL.Host
		if _, _, err := net.SplitHostPort(remoteUDP); err != nil {
			remoteUDP = net.JoinHostPort(remoteUDP, defaultUDPPort)
		}
	}

	client := &httpClient{
		log:              log,
		mLog:             mLog,
		pk:               pk,
		sk:               sk,
		remoteHTTPAddr:   remoteAddr,
		remoteHTTPURL:    remoteURL,
		remoteUDPAddr:    remoteUDP,
		clientPublicIP:   clientPublicIP,
		clientPublicIPv6: clientPublicIPv6,
		ipReady:          make(chan struct{}),
		ready:            make(chan struct{}),
		closed:           make(chan struct{}),
	}

	// A public IP given at construction marks ready at once. Deferring callers pass "" and call
	// SetPublicIP later.
	if clientPublicIP != "" {
		client.ipReadyOnce.Do(func() { close(client.ipReady) })
	}

	client.log.Debugf("Remote UDP server: %q", remoteUDP)

	go client.initHTTPClient(httpC, httpCV6)

	return client, nil
}

func (c *httpClient) initHTTPClient(httpC, httpCV6 *http.Client) {
	// Read once under the lock, as SetPublicIP may run concurrently. Empty just omits the header.
	pubIP := c.localPublicIPRaw()
	httpAuthClient, err := httpauthclient.NewClient(context.Background(), c.remoteHTTPAddr, c.pk, c.sk, httpC, pubIP, c.mLog)
	if err != nil {
		c.log.WithError(err).
			Warnf("Failed to connect to address resolver. STCPR/SUDPH services are temporarily unavailable. Retrying...")

		retry := netutil.NewRetrier(c.log, 1*time.Second, 10*time.Second, 0, 1)

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		go func() {
			select {
			case <-c.closed:
				cancel()
			case <-ctx.Done():
			}
		}()
		err := retry.Do(ctx, func() error {
			httpAuthClient, err = httpauthclient.NewClient(context.Background(), c.remoteHTTPAddr, c.pk, c.sk, httpC, c.localPublicIPRaw(), c.mLog)
			return err
		})

		if c.isClosed() {
			return
		}
		if err != nil {
			// This should not happen as retrier is set to try indefinitely.
			// If address resolver cannot be contacted indefinitely, 'c.ready' will be blocked indefinitely.
			c.log.WithError(err).Fatal("Permanently failed to connect to address resolver.")
		}
	}

	httpAuthClient.SetPublicIPFunc(c.localPublicIPRaw)
	c.httpClient = httpAuthClient

	// The v6 client is optional, so init it once with no retry. On failure we stay v4 only
	// (#1525).
	if httpCV6 != nil {
		v6AuthClient, v6Err := httpauthclient.NewClient(context.Background(), c.remoteHTTPAddr, c.pk, c.sk, httpCV6, c.localPublicIPRaw(), c.mLog)
		if v6Err != nil {
			c.log.WithError(v6Err).Debug("v6 address-resolver init failed; proceeding v4-only")
		} else {
			v6AuthClient.SetPublicIPFunc(c.localPublicIPRaw)
			c.httpClientV6 = v6AuthClient
			c.log.Debug("v6 address-resolver init ok; BindSTCPR will dual-stack")
		}
	}

	// A dmsg:// URL has no IP, so take SUDPH's UDP address from /health. Without it SUDPH is
	// unavailable for this AR.
	if c.remoteHTTPURL != nil && c.remoteHTTPURL.Scheme == "dmsg" {
		if udpAddr := c.fetchPublicUDPAddr(httpC); udpAddr != "" {
			c.remoteUDPAddr = udpAddr
			c.log.Debugf("Resolved AR UDP address via /health: %q", udpAddr)
		} else {
			c.log.Info("AR /health did not advertise udp_address; SUDPH unavailable for this AR")
		}
	}

	c.log.Debug("Connected to address resolver. STCPR/SUDPH services are available.")

	close(c.ready)
}

// fetchPublicUDPAddr reads AR's UDP address from /health, retrying only transport errors. A
// valid reply without udp_address means no SUDPH.
func (c *httpClient) fetchPublicUDPAddr(httpC *http.Client) string {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	var resp *http.Response
	for {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.remoteHTTPAddr+"/health", nil)
		if err != nil {
			c.log.WithError(err).Debug("Failed to build /health request for udp_address lookup")
			return ""
		}
		resp, err = httpC.Do(req)
		if err == nil {
			break
		}
		c.log.WithError(err).Debug("Failed to GET /health for udp_address lookup; retrying")
		select {
		case <-ctx.Done():
			return ""
		case <-time.After(250 * time.Millisecond):
		}
	}
	defer func() {
		if cerr := resp.Body.Close(); cerr != nil {
			c.log.WithError(cerr).Debug("Failed to close /health response body")
		}
	}()
	if resp.StatusCode != http.StatusOK {
		c.log.Debugf("/health returned status %d for udp_address lookup", resp.StatusCode)
		return ""
	}
	var body struct {
		UDPAddr string `json:"udp_address"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		c.log.WithError(err).Debug("Failed to decode /health for udp_address lookup")
		return ""
	}
	udpAddr := strings.TrimSpace(body.UDPAddr)
	if udpAddr == "" {
		return ""
	}
	if _, _, err := net.SplitHostPort(udpAddr); err != nil {
		// Allow "host" without port; default to AR's well-known SUDPH port.
		udpAddr = net.JoinHostPort(udpAddr, defaultUDPPort)
	}
	return udpAddr
}

// Get performs a new GET request.
func (c *httpClient) Get(ctx context.Context, path string) (*http.Response, error) {
	if err := c.waitReady(ctx); err != nil {
		return nil, err
	}

	addr := c.httpClient.Addr() + path

	req, err := http.NewRequest(http.MethodGet, addr, new(bytes.Buffer))
	if err != nil {
		return nil, err
	}

	return c.httpClient.Do(req.WithContext(ctx))
}

// Post performs a POST request.
func (c *httpClient) Post(ctx context.Context, path string, payload any) (*http.Response, error) {
	if err := c.waitReady(ctx); err != nil {
		return nil, err
	}

	body := bytes.NewBuffer(nil)
	if err := json.NewEncoder(body).Encode(payload); err != nil {
		return nil, err
	}

	addr := c.httpClient.Addr() + path

	req, err := http.NewRequest(http.MethodPost, addr, body)
	if err != nil {
		return nil, err
	}

	return c.httpClient.Do(req.WithContext(ctx))
}

// Delete performs a DELETE request.
func (c *httpClient) Delete(ctx context.Context, path string) (*http.Response, error) {
	if err := c.waitReady(ctx); err != nil {
		return nil, err
	}
	var payload struct{}
	body := bytes.NewBuffer(nil)
	if err := json.NewEncoder(body).Encode(payload); err != nil {
		return nil, err
	}

	addr := c.httpClient.Addr() + path

	req, err := http.NewRequest(http.MethodDelete, addr, body)
	if err != nil {
		return nil, err
	}
	return c.httpClient.Do(req.WithContext(ctx))
}

// BindRequest stores bind request values.
type BindRequest struct {
	Port string `json:"port"`
}

// LocalAddresses contains outbound port and all network addresses of visor.
type LocalAddresses struct {
	Port      string   `json:"port"`
	Addresses []string `json:"addresses"`
	// PublicIP is the public IPv4, which overrides a non-public source IP that AR observes. Empty
	// lets AR decide. AR still accepts v6 here from old visors.
	PublicIP string `json:"public_ip,omitempty"`
	// PublicIPv6 is the declared public IPv6, for visors whose source AR cannot see, such as over
	// dmsg. Empty when v4 only (#1525).
	PublicIPv6 string `json:"public_ip_v6,omitempty"`
	// CertHash is the lowercase SHA-256 hex of the self-signed WebTransport cert, which dialers
	// pin. Only the WT bind sets it.
	CertHash string `json:"cert_hash,omitempty"`
	// CertHashNext is the next rotation's cert hash, pinned too so peers keep connecting. Empty
	// from older visors.
	CertHashNext string `json:"cert_hash_next,omitempty"`
}

func (c *httpClient) Addresses(_ context.Context) string {
	if c.sudphConn != nil {
		if _, port, err := net.SplitHostPort(c.sudphConn.LocalAddr().String()); err == nil {
			return port
		}
	}
	return ""
}

// LocalPublicIP returns our public IP, used to spot peers behind the same NAT and try LAN
// addresses first.
func (c *httpClient) LocalPublicIP() string {
	ip := c.localPublicIPRaw()
	if ip == "" {
		return ""
	}
	// Extract just the IP (without port) from clientPublicIP
	if host, _, err := net.SplitHostPort(ip); err == nil {
		return host
	}
	return ip
}

// localPublicIPRaw returns the declared public IPv4 (possibly "host:port")
// under the lock. Empty until determined.
func (c *httpClient) localPublicIPRaw() string {
	c.pubIPMu.RLock()
	defer c.pubIPMu.RUnlock()
	return c.clientPublicIP
}

// localPublicIPv6Raw returns the declared public IPv6 under the lock.
func (c *httpClient) localPublicIPv6Raw() string {
	c.pubIPMu.RLock()
	defer c.pubIPMu.RUnlock()
	return c.clientPublicIPv6
}

// SetPublicIP records the public IPs and unblocks binds in awaitPublicIP. Empty strings mean
// none, so binds do not wait out the timeout.
func (c *httpClient) SetPublicIP(publicIP, publicIPv6 string) {
	c.pubIPMu.Lock()
	c.clientPublicIP = publicIP
	c.clientPublicIPv6 = publicIPv6
	c.pubIPMu.Unlock()
	c.ipReadyOnce.Do(func() { close(c.ipReady) })
}

// awaitPublicIP blocks until the IP is known, the client closes or timeout. Only bind
// goroutines call it, so RPC never waits.
func (c *httpClient) awaitPublicIP(timeout time.Duration) {
	select {
	case <-c.ipReady:
	case <-c.closed:
	case <-time.After(timeout):
	}
}

// BindQUIC registers the visor's QUIC UDP port with AR under "quic". It targets reachable
// nodes, with no hole punching.
func (c *httpClient) BindQUIC(ctx context.Context, port string) error {
	if c.bindOff.Load() {
		return nil
	}
	log := c.log.WithField("func", "httpClient.BindQUIC")
	if !c.isReady() {
		log.Debug("Address resolver is not ready yet, waiting...")
		if err := c.waitReady(ctx); err != nil {
			return err
		}
		log.Debug("Address resolver became ready, binding")
	}

	c.awaitPublicIP(stcprBindPublicIPWait)

	addresses, err := netutil.LocalAddresses()
	if err != nil {
		return err
	}
	clientPublicIP := c.localPublicIPRaw()
	if clientPublicIP != "" {
		publicIP := clientPublicIP
		if host, _, err := net.SplitHostPort(publicIP); err == nil {
			publicIP = host
		}
		found := slices.Contains(addresses, publicIP)
		if !found {
			addresses = append(addresses, publicIP)
		}
	}

	localAddresses := LocalAddresses{
		Addresses:  addresses,
		Port:       port,
		PublicIP:   c.LocalPublicIP(),
		PublicIPv6: c.localPublicIPv6Raw(),
	}
	log.Debugf("Address resolver binding QUIC with: %v port %s", addresses, port)
	if c.cxoKeepsBindAlive("squicr", localAddresses) {
		log.Debug("Binding unchanged and kept alive over CXO; skipping HTTP re-registration")
		return nil
	}
	resp, err := c.Post(ctx, quicBindPath, localAddresses)
	if err != nil {
		return err
	}
	defer func() {
		if err := resp.Body.Close(); err != nil {
			log.WithError(err).Warn("Failed to close response body")
		}
	}()
	if resp.StatusCode == http.StatusTooManyRequests {
		return fmt.Errorf("rate limited by address resolver (status 429)")
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("status: %d, error: %w", resp.StatusCode, httpauthclient.ExtractError(resp.Body))
	}
	// Mirror onto the CXO AR-bind feed. Wire name matches types.QUIC.
	c.noteBound("squicr", localAddresses)
	c.fireBindPublishHook("squicr", localAddresses)
	return nil
}

// BindWT registers the WebTransport UDP port and cert hash, which dialers pin since WT has no
// CA. /resolve/wt returns it.
func (c *httpClient) BindWT(ctx context.Context, port, certHash, nextCertHash string) error {
	if c.bindOff.Load() {
		return nil
	}
	log := c.log.WithField("func", "httpClient.BindWT")
	if !c.isReady() {
		log.Debug("Address resolver is not ready yet, waiting...")
		if err := c.waitReady(ctx); err != nil {
			return err
		}
		log.Debug("Address resolver became ready, binding")
	}

	c.awaitPublicIP(stcprBindPublicIPWait)

	addresses, err := netutil.LocalAddresses()
	if err != nil {
		return err
	}
	clientPublicIP := c.localPublicIPRaw()
	if clientPublicIP != "" {
		publicIP := clientPublicIP
		if host, _, err := net.SplitHostPort(publicIP); err == nil {
			publicIP = host
		}
		found := slices.Contains(addresses, publicIP)
		if !found {
			addresses = append(addresses, publicIP)
		}
	}

	localAddresses := LocalAddresses{
		Addresses:    addresses,
		Port:         port,
		PublicIP:     c.LocalPublicIP(),
		PublicIPv6:   c.localPublicIPv6Raw(),
		CertHash:     certHash,
		CertHashNext: nextCertHash,
	}
	log.Debugf("Address resolver binding WT with: %v port %s cert %s", addresses, port, certHash)
	if c.cxoKeepsBindAlive("swtr", localAddresses) {
		log.Debug("Binding unchanged and kept alive over CXO; skipping HTTP re-registration")
		return nil
	}
	resp, err := c.Post(ctx, wtBindPath, localAddresses)
	if err != nil {
		return err
	}
	defer func() {
		if err := resp.Body.Close(); err != nil {
			log.WithError(err).Warn("Failed to close response body")
		}
	}()
	if resp.StatusCode == http.StatusTooManyRequests {
		return fmt.Errorf("rate limited by address resolver (status 429)")
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("status: %d, error: %w", resp.StatusCode, httpauthclient.ExtractError(resp.Body))
	}
	// Mirror onto the CXO AR-bind feed. Wire name matches types.WT.
	c.noteBound("swtr", localAddresses)
	c.fireBindPublishHook("swtr", localAddresses)
	return nil
}

func (c *httpClient) BindSTCPR(ctx context.Context, port string) error {
	if c.bindOff.Load() {
		return nil
	}
	log := c.log.WithField("func", "httpClient.BindSTCPR")
	if !c.isReady() {
		log.Debug("Address resolver is not ready yet, waiting...")
		if err := c.waitReady(ctx); err != nil {
			return err
		}
		log.Debug("Address resolver became ready, binding")
	}

	// The public IP arrives asynchronously, so wait briefly. Otherwise AR uses the observed
	// source IP until re-registration.
	c.awaitPublicIP(stcprBindPublicIPWait)

	addresses, err := netutil.LocalAddresses()
	if err != nil {
		return err
	}

	clientPublicIP := c.localPublicIPRaw()
	// Include public IP in addresses list to pass address resolver's hasAddress check
	// when behind NAT (public IP won't be on local interfaces)
	if clientPublicIP != "" {
		// Extract just the IP (without port) from clientPublicIP
		publicIP := clientPublicIP
		if host, _, err := net.SplitHostPort(publicIP); err == nil {
			publicIP = host
		}
		// Add public IP if not already in the list
		found := slices.Contains(addresses, publicIP)
		if !found {
			addresses = append(addresses, publicIP)
		}
	}

	localAddresses := LocalAddresses{
		Addresses:  addresses,
		Port:       port,
		PublicIP:   c.LocalPublicIP(),
		PublicIPv6: c.localPublicIPv6Raw(),
	}
	log.Debugf("Address resolver binding with: %v", addresses)
	if c.cxoKeepsBindAlive("stcpr", localAddresses) {
		log.Debug("Binding unchanged and kept alive over CXO; skipping HTTP re-registration")
		return nil
	}
	resp, err := c.Post(ctx, stcprBindPath, localAddresses)
	if err != nil {
		return err
	}

	defer func() {
		if err := resp.Body.Close(); err != nil {
			log.WithError(err).Warn("Failed to close response body")
		}
	}()

	if resp.StatusCode == http.StatusTooManyRequests {
		return fmt.Errorf("rate limited by address resolver (status 429)")
	}

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("status: %d, error: %w", resp.StatusCode, httpauthclient.ExtractError(resp.Body))
	}

	// Mirror the just-registered binding onto the CXO AR-bind feed (when a
	// publisher installed a hook). Wire name matches types.STCPR.
	c.noteBound("stcpr", localAddresses)
	c.fireBindPublishHook("stcpr", localAddresses)

	// With v6, POST again over the v6 client so AR stores RemoteAddrV6. It is best effort
	// (#1525).
	c.postV6BindSTCPR(ctx, localAddresses, log)

	return nil
}

// postV6BindSTCPR fires the v6 bind, a no-op with no v6 client. Errors are only logged at
// debug.
func (c *httpClient) postV6BindSTCPR(ctx context.Context, payload LocalAddresses, log *logging.Entry) {
	if c.httpClientV6 == nil {
		return
	}
	body := bytes.NewBuffer(nil)
	if err := json.NewEncoder(body).Encode(payload); err != nil {
		log.WithError(err).Debug("v6 BindSTCPR: encode payload failed")
		return
	}
	addr := c.httpClientV6.Addr() + stcprBindPath
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, addr, body)
	if err != nil {
		log.WithError(err).Debug("v6 BindSTCPR: build request failed")
		return
	}
	resp, err := c.httpClientV6.Do(req)
	if err != nil {
		log.WithError(err).Debug("v6 BindSTCPR: POST failed (AR v6 transient unreachable; v4 bind already succeeded)")
		return
	}
	defer func() { _ = resp.Body.Close() }() //nolint:errcheck
	if resp.StatusCode != http.StatusOK {
		log.WithField("status", resp.StatusCode).Debug("v6 BindSTCPR: non-OK status (v4 bind already succeeded)")
		return
	}
	log.Debug("v6 BindSTCPR: ok — AR will populate RemoteAddrV6")
}

// DisableBinding stops this visor from registering with the address resolver.
// Binds become no-ops and BindSUDPH fails, while Resolve keeps working.
func (c *httpClient) DisableBinding() {
	c.bindOff.Store(true)
}

// delBindSTCPR uinbinds STCPR entry PK to IP:port on address resolver.
func (c *httpClient) delBindSTCPR(ctx context.Context) error {
	if c.bindOff.Load() {
		return nil
	}
	log := c.log.WithField("func", "httpClient.delBindSTCPR")
	c.forgetBound("stcpr")
	if !c.isReady() {
		return nil // never reached, so nothing is bound there
	}

	log.Debugf("Deleting the binding pk: %v from Address resolver", c.pk.String())
	resp, err := c.Delete(ctx, stcprBindPath)
	if err != nil {
		return err
	}

	defer func() {
		if err := resp.Body.Close(); err != nil {
			log.WithError(err).Warn("Failed to close response body")
		}
	}()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("status: %d, error: %w", resp.StatusCode, httpauthclient.ExtractError(resp.Body))
	}

	log.Debugf("Deleted bind pk: %v from Address resolver successfully", c.pk.String())
	return nil
}

// Handshake type is used to decouple client from handshake and network packages
type Handshake func(net.Conn) (net.Conn, error)

// serveSUDPHConn runs the read, heartbeat and re-register loops until one fails or close. On
// clean close arConn stays open so the unbind can be sent.
func (c *httpClient) serveSUDPHConn(arConn net.Conn, addrCh chan<- RemoteVisor) {
	var (
		wg        sync.WaitGroup
		closeOnce sync.Once
		// dead stops the two timer loops at once, not at their next write.
		dead = make(chan struct{})
		// closeOnError ends the session; the first loop to fail names why.
		closeOnError = func(reason string) {
			if c.isClosed() {
				return
			}
			closeOnce.Do(func() {
				c.sudphStats.ended(reason)
				close(dead)
				_ = arConn.Close() //nolint:errcheck
			})
		}
	)

	wg.Add(3)
	go func() {
		defer wg.Done()
		err := c.readSUDPHIntoChan(arConn, addrCh)
		closeOnError(sudphReadEndReason(err))
	}()
	go func() {
		defer wg.Done()
		_ = c.keepSudphHeartbeatLoop(arConn, dead) //nolint:errcheck
		closeOnError(sudphEndHeartbeatFailed)
	}()
	go func() {
		defer wg.Done()
		_ = c.sudphReRegisterLoop(arConn, dead) //nolint:errcheck
		closeOnError(sudphEndReRegFailed)
	}()

	wg.Wait()
}

func (c *httpClient) Resolve(ctx context.Context, tType string, pk cipher.PubKey) (VisorData, error) {
	ask := asksResolver(ctx)
	if !ask && types.NormalizeType(types.Type(tType)) != types.SUDPH {
		if f := c.fastResolve.Load(); f != nil {
			if data, ok := (*f)(ctx, tType, pk); ok {
				data.Local = sameHost(data.RemoteAddr, c.localPublicIPRaw())
				return data, nil
			}
		}
	}
	if !c.isReady() {
		return VisorData{}, ErrNotReady
	}
	nfKey := notFoundKey(tType, pk)
	if !ask && c.notFound.recent(nfKey, time.Now()) {
		return VisorData{}, ErrNoEntry
	}
	if types.NormalizeType(types.Type(tType)) == types.SUDPH {
		if data, err, ok := c.resolveUDP(ctx, pk); ok {
			if errors.Is(err, ErrNoEntry) {
				c.notFound.note(nfKey, time.Now())
			}
			if err == nil {
				data.Local = sameHost(data.RemoteAddr, c.localPublicIPRaw())
			}
			return data, err
		}
	}

	path := fmt.Sprintf("/resolve/%s/%s", tType, pk.String())

	const maxRetries = 3
	delay := 2 * time.Second

	for attempt := 0; attempt <= maxRetries; attempt++ {
		if attempt > 0 {
			c.log.Debugf("Retrying resolve for %s (attempt %d/%d) after %v", pk.String(), attempt+1, maxRetries+1, delay)
			select {
			case <-ctx.Done():
				return VisorData{}, ctx.Err()
			case <-time.After(delay):
			}
			delay *= 2
		}

		resp, err := c.Get(ctx, path)
		if err != nil {
			return VisorData{}, err
		}

		status := resp.StatusCode

		if status == http.StatusTooManyRequests {
			resp.Body.Close() //nolint:errcheck,gosec
			c.log.Warnf("Rate limited by address resolver on resolve for %s, retrying...", pk.String())
			continue
		}

		// The resolver or its store is briefly down, e.g. redis reloading
		// after a restart. Retry on the same backoff unless out of attempts.
		if transientStatus(status) && attempt < maxRetries {
			resp.Body.Close() //nolint:errcheck,gosec
			c.log.Debugf("Address resolver returned %d on resolve for %s, retrying...", status, pk.String())
			continue
		}

		defer func() {
			if err := resp.Body.Close(); err != nil {
				c.log.WithError(err).Warn("Failed to close response body")
			}
		}()

		if status == http.StatusNotFound {
			c.notFound.note(nfKey, time.Now())
			return VisorData{}, ErrNoEntry
		}

		if status != http.StatusOK {
			return VisorData{}, fmt.Errorf("status: %d, error: %w", status, httpauthclient.ExtractError(resp.Body))
		}

		rawBody, err := io.ReadAll(resp.Body)
		if err != nil {
			return VisorData{}, err
		}

		var resolveResp VisorData
		if err := json.Unmarshal(rawBody, &resolveResp); err != nil {
			return VisorData{}, err
		}

		return resolveResp, nil
	}

	return VisorData{}, fmt.Errorf("resolve for %s failed: rate limited after %d attempts", pk.String(), maxRetries+1)
}

// transientStatus reports whether an address resolver response means it is
// temporarily unable to answer and the request is worth retrying.
func transientStatus(status int) bool {
	switch status {
	case http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return true
	}
	return false
}

// Transports query available transports.
func (c *httpClient) Transports(ctx context.Context) (map[cipher.PubKey][]string, error) {
	resp, err := c.Get(ctx, "/transports")
	if err != nil {
		return nil, err
	}
	defer func() {
		if err = resp.Body.Close(); err != nil {
			c.log.WithError(err).Warn("Failed to close response body")
		}
	}()

	if resp.StatusCode != http.StatusOK {
		c.log.Warn(ErrNoTransportsFound.Error())
		return nil, ErrNoTransportsFound
	}

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}

	transportsMap := map[string][]string{}
	if err = json.Unmarshal(body, &transportsMap); err != nil {
		return nil, err
	}

	results := map[cipher.PubKey][]string{}

	for k, pks := range transportsMap {
		for _, pk := range pks {
			rPK := cipher.PubKey{}
			if err := rPK.Set(pk); err != nil {
				c.log.WithError(err).Warn("Invalid public key")
				continue
			}

			// Two kinds of network, SUDPH and STCPR
			if _, ok := results[rPK]; ok {
				if len(results[rPK]) == 1 && k != results[rPK][0] {
					results[rPK] = append(results[rPK], k)
				}
			} else {
				nTypeSlice := make([]string, 0, 2)
				nTypeSlice = append(nTypeSlice, k)
				results[rPK] = nTypeSlice
			}
		}
	}
	return results, nil
}

func (c *httpClient) TransportsType(ctx context.Context, tpType types.Type) (map[cipher.PubKey][]string, error) {
	resp, err := c.Get(ctx, "/transports")
	if err != nil {
		return nil, err
	}
	defer func() {
		if err = resp.Body.Close(); err != nil {
			c.log.WithError(err).Warn("Failed to close response body")
		}
	}()

	if resp.StatusCode != http.StatusOK {
		c.log.Warn(ErrNoTransportsFound.Error())
		return nil, ErrNoTransportsFound
	}

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}

	var data struct {
		SUDPH []string `json:"sudph"`
		STCPR []string `json:"stcpr"`
	}

	if err := json.Unmarshal(body, &data); err != nil {
		return nil, err
	}

	// Select the appropriate key slice
	var keyList []string
	switch tpType {
	case types.SUDPH:
		keyList = data.SUDPH
	case types.STCPR:
		keyList = data.STCPR
	default:
		return nil, fmt.Errorf("unsupported network type: %s", tpType)
	}

	results := make(map[cipher.PubKey][]string)
	for _, pkStr := range keyList {
		var pk cipher.PubKey
		if err := pk.Set(pkStr); err != nil {
			c.log.WithError(err).WithField("pk", pkStr).Warn("Invalid public key")
			continue
		}
		results[pk] = nil
	}

	return results, nil
}

// UDPAddressReporter is an address resolver client that knows the UDP address
// its sudph control session dials.
type UDPAddressReporter interface {
	UDPAddress() string
}

// UDPAddress is the resolver's UDP address, or "" until the client is ready
// or when the resolver advertises none.
func (c *httpClient) UDPAddress() string {
	if !c.isReady() {
		return ""
	}
	return c.remoteUDPAddr
}

// waitReady waits until the resolver has answered once.
func (c *httpClient) waitReady(ctx context.Context) error {
	select {
	case <-c.ready:
		return nil
	case <-c.closed:
		return net.ErrClosed
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (c *httpClient) isReady() bool {
	select {
	case <-c.ready:
		return true
	default:
		return false
	}
}

// RemoteVisor contains public key and address of remote visor.
type RemoteVisor struct {
	PK   cipher.PubKey
	Addr string
	// AddrV6 is the visor's IPv6 host:port, absent when it has none.
	AddrV6 string `json:",omitempty"`
}

// readSUDPHIntoChan forwards RemoteVisor entries to out, which it never closes. On close, a
// read deadline unblocks Read without closing the conn.
func (c *httpClient) readSUDPHIntoChan(arConn net.Conn, out chan<- RemoteVisor) error {
	done := make(chan struct{})
	defer close(done)

	go func() {
		select {
		case <-c.closed:
			_ = arConn.SetReadDeadline(time.Unix(1, 0)) //nolint:errcheck
		case <-done:
		}
	}()

	buf := make([]byte, 4096)
	for {
		select {
		case <-c.closed:
			return nil
		default:
		}

		// A read deadline detects a restarted AR, since KCP never gets EOF and writes still succeed.
		// AR echoes heartbeats, which reset it.
		if err := arConn.SetReadDeadline(time.Now().Add(sudphARReadTimeout)); err != nil {
			if !c.isClosed() {
				c.log.Debugf("SUDPH set read deadline failed (will reconnect): %v", err)
			}
			return err
		}

		n, err := arConn.Read(buf)
		if err != nil {
			if c.isClosed() {
				c.log.Debugf("SUDPH conn closed on shutdown: %v", err)
			} else {
				c.log.Debugf("SUDPH read error (will reconnect): %v", err)
			}
			return err
		}

		// A heartbeat echo only proves liveness, so skip it.
		if string(buf[:n]) == UDPKeepHeartbeatMessage {
			continue
		}

		if reply, ok := parseUDPResolveReply(buf[:n]); ok {
			c.deliverUDPReply(arConn, reply)
			continue
		}

		c.log.Debugf("New SUDPH message: %v", string(buf[:n]))

		var remote RemoteVisor
		if err := json.Unmarshal(buf[:n], &remote); err != nil {
			c.log.Errorf("Failed to unmarshal SUDPH message: %v", err)
			continue
		}

		select {
		case <-c.closed:
			return nil
		case out <- remote:
		}
	}
}

func (c *httpClient) Close() error {
	select {
	case <-c.closed:
		return nil // already closed
	default: // close
	}

	defer func() {
		c.sudphConn = nil
	}()

	// Signal shutdown to the SUDPH loops. delBindSudphWg is 0 if BindSUDPH never ran.
	close(c.closed)
	c.delBindSudphWg.Wait()

	if c.sudphConn != nil {
		if err := c.sudphConn.Close(); err != nil {
			c.log.WithError(err).Errorf("Failed to close SUDPH")
		}
	}

	publicIP, err := netutil.PublicIPPresent()
	if err != nil {
		c.log.Errorf("Failed to check for public IP: %v", err)
	}
	if publicIP {
		if err := c.delBindSTCPR(context.Background()); err != nil {
			c.log.WithError(err).Errorf("Failed to delete STCPR binding")
		}
	}

	return nil
}

// Keep NAT mapping alive. Returns on c.closed (clean shutdown) or the
// first Write error (connection dead → caller will reconnect).
func (c *httpClient) keepSudphHeartbeatLoop(w io.Writer, dead <-chan struct{}) error {
	for {
		select {
		case <-c.closed:
			return nil
		default:
		}
		if _, err := w.Write([]byte(UDPKeepHeartbeatMessage)); err != nil {
			return err
		}
		select {
		case <-c.closed:
			return nil
		case <-dead:
			return nil
		case <-time.After(udpKeepHeartbeatInterval):
		}
	}
}

// sudphReRegisterLoop periodically re-registers with address resolver to keep the entry alive.
func (c *httpClient) sudphReRegisterLoop(w io.Writer, dead <-chan struct{}) error {
	ticker := time.NewTicker(sudphReRegisterInterval)
	defer ticker.Stop()

	for {
		select {
		case <-c.closed:
			c.log.Debug("Stopping SUDPH re-registration loop")
			return nil
		case <-dead:
			return nil
		case <-ticker.C:
			c.log.Debug("Re-registering SUDPH with address resolver")
			laData, err := json.Marshal(c.sudphLocalAddr)
			if err != nil {
				c.log.WithError(err).Warn("Failed to marshal local addresses for SUDPH re-registration")
				continue
			}
			if _, err := w.Write(laData); err != nil {
				return err
			}
			c.log.Debug("Successfully re-registered SUDPH")
		}
	}
}

// delBindSUDPHLoop sends the unbind packet on close over the current arConn. A failure is
// harmless, as AR's TTL expires the entry.
func (c *httpClient) delBindSUDPHLoop() {
	defer c.delBindSudphWg.Done()
	<-c.closed

	c.sudphArConnMu.Lock()
	arConn := c.sudphArConn
	c.sudphArConnMu.Unlock()
	if arConn == nil {
		return
	}
	if _, err := arConn.Write([]byte(UDPDelBindMessage)); err != nil {
		c.log.WithError(err).Debugf("Failed to send UDP unbind packet (entry will TTL out): pk=%v", c.pk.String())
		return
	}
	c.log.WithField("func", "httpClient.delBindSUDPHLoop").Debugf("Deleted bind pk: %v from Address resolver successfully", c.pk.String())
}

func (c *httpClient) isClosed() bool {
	select {
	case <-c.closed:
		return true
	default:
		return false
	}
}
