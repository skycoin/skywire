// Package disc pkg/dmsg/disc/entry.go c1-net-dmsg
package disc

import (
	"errors"
	"fmt"
	"net/netip"
	"strings"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/pqbinding"
)

const (
	currentVersion             = "0.0.1"
	entryLifetime              = 1 * time.Minute
	allowedEntryTimestampError = 5 * time.Second
)

var (
	// ErrKeyNotFound occurs in case when entry of public key is not found
	ErrKeyNotFound = errors.New("entry of public key is not found")
	// ErrNoAvailableServers occurs when dmsg client cannot find any delegated servers available for the given remote.
	ErrNoAvailableServers = errors.New("no delegated dmsg servers available for remote")
	// ErrUnexpected occurs in case when something unexpected happened
	ErrUnexpected = errors.New("something unexpected happened")
	// ErrUnauthorized occurs in case of invalid signature
	ErrUnauthorized = errors.New("invalid signature")
	// ErrBadInput occurs in case of bad input
	ErrBadInput = errors.New("error bad input")
	// ErrValidationNonZeroSequence occurs in case when new entry has non-zero sequence
	ErrValidationNonZeroSequence = NewEntryValidationError("new entry has non-zero sequence")
	// ErrValidationNilEphemerals occurs in case when entry of client instance has nil ephemeral keys
	ErrValidationNilEphemerals = NewEntryValidationError("entry of client instance has nil ephemeral keys")
	// ErrValidationNilKeys occurs in case when entry Keys is nil
	ErrValidationNilKeys = NewEntryValidationError("entry Keys is nil")
	// ErrValidationNonNilEphemerals occurs in case when entry of server instance has non nil Keys.Ephemerals field
	ErrValidationNonNilEphemerals = NewEntryValidationError("entry of server instance has non nil Keys.Ephemerals field")
	// ErrValidationNoSignature occurs in case when entry has no signature
	ErrValidationNoSignature = NewEntryValidationError("entry has no signature")
	// ErrValidationNoVersion occurs in case when entry has no version
	ErrValidationNoVersion = NewEntryValidationError("entry has no version")
	// ErrValidationNoClientOrServer occurs in case when entry has neither client or server field
	ErrValidationNoClientOrServer = NewEntryValidationError("entry has neither client or server field")
	// ErrValidationWrongSequence occurs in case when sequence field of new entry is not sequence of old entry + 1
	ErrValidationWrongSequence = NewEntryValidationError("sequence field of new entry is not sequence of old entry + 1")
	// ErrValidationWrongTime occurs in case when previous entry timestamp is not set before current entry timestamp
	ErrValidationWrongTime = NewEntryValidationError("advertised entry timestamp is not greater than previous")
	// ErrValidationOutdatedTime occurs when the timestamp provided is not recent enough.
	ErrValidationOutdatedTime = NewEntryValidationError("advertised entry has outdated timestamp")
	// ErrValidationServerAddress occurs in case when client want to advertise wrong Server address
	ErrValidationServerAddress = NewEntryValidationError("advertising localhost listening address is not allowed in production mode")
	// ErrValidationEmptyServerAddress occurs when a server entry is submitted with an empty address.
	ErrValidationEmptyServerAddress = NewEntryValidationError("server address cannot be empty")
	// ErrValidationUnspecifiedServerAddress occurs when a server entry advertises a bind address such as [::]:port.
	ErrValidationUnspecifiedServerAddress = NewEntryValidationError("server address host cannot be unspecified")
	// ErrUnauthorizedNetworkMonitor occurs in case of invalid network monitor key
	ErrUnauthorizedNetworkMonitor = errors.New("invalid network monitor key")
	// ErrValidationPQBinding occurs when an entry's pq binding is invalid or is for another key.
	ErrValidationPQBinding = NewEntryValidationError("pq binding is invalid or does not match the entry key")
	// ErrPQBindingConflict occurs when a key already has a different first pq binding (docs/design/pq-identity.md §5).
	ErrPQBindingConflict = errors.New("pq binding differs from the first binding recorded for this key, which cannot be replaced")

	errReverseMap = map[string]error{
		ErrKeyNotFound.Error():                        ErrKeyNotFound,
		ErrNoAvailableServers.Error():                 ErrNoAvailableServers,
		ErrUnexpected.Error():                         ErrUnexpected,
		ErrUnauthorized.Error():                       ErrUnauthorized,
		ErrBadInput.Error():                           ErrBadInput,
		ErrValidationNonZeroSequence.Error():          ErrValidationNonZeroSequence,
		ErrValidationNilEphemerals.Error():            ErrValidationNilEphemerals,
		ErrValidationNilKeys.Error():                  ErrValidationNilKeys,
		ErrValidationNonNilEphemerals.Error():         ErrValidationNonNilEphemerals,
		ErrValidationNoSignature.Error():              ErrValidationNoSignature,
		ErrValidationNoVersion.Error():                ErrValidationNoVersion,
		ErrValidationNoClientOrServer.Error():         ErrValidationNoClientOrServer,
		ErrValidationWrongSequence.Error():            ErrValidationWrongSequence,
		ErrValidationWrongTime.Error():                ErrValidationWrongTime,
		ErrValidationOutdatedTime.Error():             ErrValidationOutdatedTime,
		ErrValidationServerAddress.Error():            ErrValidationServerAddress,
		ErrValidationEmptyServerAddress.Error():       ErrValidationEmptyServerAddress,
		ErrValidationUnspecifiedServerAddress.Error(): ErrValidationUnspecifiedServerAddress,
		ErrValidationPQBinding.Error():                ErrValidationPQBinding,
		ErrPQBindingConflict.Error():                  ErrPQBindingConflict,
		pqbinding.ErrRebindStale.Error():              pqbinding.ErrRebindStale,
		pqbinding.ErrRebindRecoveryKey.Error():        pqbinding.ErrRebindRecoveryKey,
		pqbinding.ErrRebindRecoveryAlgorithm.Error():  pqbinding.ErrRebindRecoveryAlgorithm,
		pqbinding.ErrRecoveryAlgorithm.Error():        pqbinding.ErrRecoveryAlgorithm,
		pqbinding.ErrRebindRecoveryReused.Error():     pqbinding.ErrRebindRecoveryReused,
		pqbinding.ErrRebindSignature.Error():          pqbinding.ErrRebindSignature,
		pqbinding.ErrRebindPK.Error():                 pqbinding.ErrRebindPK,
		pqbinding.ErrSignature.Error():                pqbinding.ErrSignature,
		pqbinding.ErrMLDSASignature.Error():           pqbinding.ErrMLDSASignature,
		pqbinding.ErrLabel.Error():                    pqbinding.ErrLabel,
		pqbinding.ErrKeySize.Error():                  pqbinding.ErrKeySize,
	}
)

func errFromString(s string) error {
	err, ok := errReverseMap[s]
	if !ok {
		return ErrUnexpected
	}
	return err
}

// EntryValidationError represents transient error caused by invalid
// data in Entry
type EntryValidationError struct {
	Cause string
}

// NewEntryValidationError constructs a new validation error.
func NewEntryValidationError(cause string) error {
	return EntryValidationError{cause}
}

func (e EntryValidationError) Error() string {
	return fmt.Sprintf("entry validation error: %s", e.Cause)
}

// Entry represents a Dmsg Node's entry in the Discovery database.
type Entry struct {
	// The data structure's version.
	Version string `json:"version"`

	// An Entry of a given public key may need to iterate. This is the iteration sequence.
	Sequence uint64 `json:"sequence"`

	// Timestamp of the current iteration.
	Timestamp int64 `json:"timestamp"`

	// Static public key of an instance.
	Static cipher.PubKey `json:"static"`

	// Contains the instance's client meta if it's to be advertised as a DMSG Client.
	Client *Client `json:"client,omitempty"`

	// ClientType the instance's client_type meta if it's to be advertised as a DMSG Client.
	ClientType string `json:"client_type,omitempty"`

	// Contains the instance's server meta if it's to be advertised as a DMSG Server.
	Server *Server `json:"server,omitempty"`

	// Signature for proving authenticity of an Entry.
	Signature string `json:"signature,omitempty"`

	// Protocol is the lib that use for multiplexing.
	Protocol string `json:"protocol,omitempty"`

	// PQBinding binds post-quantum keys to Static. It carries its own
	// signature and is left out of the bytes Signature covers, so a parser
	// that drops the field still verifies the entry.
	PQBinding *pqbinding.Binding `json:"pq_binding,omitempty"`
}

func (e *Entry) String() string {
	res := ""
	res += fmt.Sprintf("\tversion: %s\n", e.Version)
	res += fmt.Sprintf("\tsequence: %d\n", e.Sequence)
	res += fmt.Sprintf("\tregistered at: %d\n", e.Timestamp)
	res += fmt.Sprintf("\tstatic public key: %s\n", e.Static)
	res += fmt.Sprintf("\tsignature: %s\n", e.Signature)
	if e.PQBinding != nil {
		res += fmt.Sprintf("\tpq id: %s\n", e.PQBinding.ID())
	}

	if e.Client != nil {
		indentedStr := strings.Replace(e.Client.String(), "\n\t", "\n\t\t\t", -1)
		res += fmt.Sprintf("\tentry is registered as client. Related info: \n\t\t%s\n", indentedStr)
	}

	if e.Server != nil {
		indentedStr := strings.Replace(e.Server.String(), "\n\t", "\n\t\t", -1)
		res += fmt.Sprintf("\tentry is registered as server. Related info: \n\t%s\n", indentedStr)
	}

	return res
}

// Client contains parameters for Client instances.
type Client struct {
	// DelegatedServers contains a list of delegated servers represented by their public keys.
	DelegatedServers []cipher.PubKey `json:"delegated_servers"`
}

// String implements stringer
func (c *Client) String() string {
	res := "delegated servers: \n"

	for _, ds := range c.DelegatedServers {
		res += fmt.Sprintf("\t%s\n", ds)
	}

	return res
}

// Server contains parameters for Server instances.
type Server struct {
	// Address is the DMSG Server's reachable endpoint ("host:port").
	// Historically an IPv4 or IPv6 address could go in this field
	// either-or; with the dual-stack-within-record design (see #1525)
	// Address now canonically carries the IPv4 endpoint and
	// AddressV6 carries the IPv6 counterpart. Servers listening on
	// only one family leave the other blank; servers listening on
	// both populate both. Dialers prefer v6 with v4 fallback per
	// RFC 8305.
	Address string `json:"address"`

	// AddressV6 is the optional IPv6 ("[host]:port") endpoint for
	// dual-stack DMSG servers. Empty when the server is v4-only.
	// Backward-compat: older servers omit this field; older clients
	// ignore it; either side absent the field falls through to
	// Address as today.
	AddressV6 string `json:"address_v6,omitempty"`

	// AddressUDP / AddressUDPV6 are the optional QUIC (UDP) endpoints a
	// server also listens on (#2607 dmsg-over-QUIC). A QUIC-speaking server
	// populates these alongside the TCP Address(es) and advertises
	// Entry.Protocol="quic"; QUIC-capable clients dial these for a session
	// with native QUIC stream multiplexing + an unreliable datagram channel,
	// while clients/servers that don't know QUIC ignore the fields and use
	// the TCP Address as today. Fully backward-compatible (omitempty +
	// dual-listen). The UDP port may share the TCP port number.
	AddressUDP   string `json:"address_udp,omitempty"`
	AddressUDPV6 string `json:"address_udp_v6,omitempty"`

	// AddressWS is the optional WebSocket endpoint a server also listens on
	// (dmsg-over-WebSocket). It carries a full ws:// or wss:// URL including
	// path (e.g. "wss://dmsg1.skywire.skycoin.com/dmsg"). A WS connection is
	// a net.Conn, so the session runs the SAME Noise+yamux stack as the TCP
	// Address — WS is purely a browser-reachable / CDN-frontable / restrictive-
	// network transport, orthogonal to Protocol (which still selects the mux).
	// The primary consumer is a dmsg client compiled to js/wasm, which cannot
	// open a raw TCP or UDP socket and so can only reach the mesh over WS.
	// Backward-compatible: omitempty + older clients/servers ignore it.
	AddressWS string `json:"address_ws,omitempty"`

	// AddressWT is the optional WebTransport (HTTP/3-over-QUIC) endpoint a server
	// also listens on (dmsg-over-WebTransport). It carries a full https:// URL
	// including path (e.g. "https://1.2.3.4:8443/dmsg"). Like AddressWS it is a
	// net.Conn-style single stream carrying the SAME Noise+yamux stack — the
	// session is identical, only the underlying transport differs. WebTransport's
	// value over WS is that a browser can reach it by BARE IP with no CA-issued
	// certificate: the browser pins CertHashWT (below) in its WebTransport
	// serverCertificateHashes constructor. Backward-compatible: omitempty + older
	// clients/servers ignore it.
	AddressWT string `json:"address_wt,omitempty"`

	// CertHashWT is the lowercase-hex SHA-256 of the DER of the self-signed ECDSA
	// certificate served on AddressWT. It is the value a browser pins in the
	// WebTransport serverCertificateHashes option to reach AddressWT with no CA.
	// The server rotates its cert (<=14-day validity, browser-enforced) and
	// re-advertises this hash. Empty unless AddressWT is set.
	CertHashWT string `json:"cert_hash_wt,omitempty"`

	// CertHashWTNext is the hash of the certificate the server will serve
	// after its next rotation. A browser pins both, so it keeps connecting
	// across the rotation without looking the server up again. Empty from
	// older servers and when AddressWT is unset.
	CertHashWTNext string `json:"cert_hash_wt_next,omitempty"`

	// AvailableSessions is the number of available sessions that the server can currently accept.
	AvailableSessions int `json:"availableSessions"`

	// ServerType of DMSG Server, be `official` of `community`
	ServerType string `json:"serverType,omitempty"`

	// DHTBootstrap indicates this server runs a DHT full node on port 100
	// and can be used as a Kademlia bootstrap peer by visors.
	DHTBootstrap bool `json:"dht_bootstrap,omitempty"`
}

// String implements stringer
func (s *Server) String() string {
	res := fmt.Sprintf("\taddress: %s\n", s.Address)
	if s.AddressUDP != "" {
		res += fmt.Sprintf("\taddress (quic/udp): %s\n", s.AddressUDP)
	}
	if s.AddressWS != "" {
		res += fmt.Sprintf("\taddress (websocket): %s\n", s.AddressWS)
	}
	if s.AddressWT != "" {
		res += fmt.Sprintf("\taddress (webtransport): %s\n", s.AddressWT)
	}
	res += fmt.Sprintf("\tavailable sessions: %d\n", s.AvailableSessions)

	return res
}

// NewClientEntry is a convenience function that returns a valid client entry, but this entry
// should be signed with the private key before sending it to the server
func NewClientEntry(pubkey cipher.PubKey, sequence uint64, delegatedServers []cipher.PubKey) *Entry {
	return &Entry{
		Version:   currentVersion,
		Sequence:  sequence,
		Client:    &Client{delegatedServers},
		Static:    pubkey,
		Timestamp: time.Now().UnixNano(),
	}
}

// NewServerEntry constructs a new Server entry.
func NewServerEntry(pk cipher.PubKey, seq uint64, addr string, availableSessions int) *Entry {
	return &Entry{
		Version:   currentVersion,
		Sequence:  seq,
		Server:    &Server{Address: addr, AvailableSessions: availableSessions},
		Static:    pk,
		Timestamp: time.Now().UnixNano(),
	}
}

// VerifySignature and Sign live in entry_native.go (//go:build !js)
// because their implementations call json.Marshal on the Entry to
// produce the signed payload. encoding/json drags reflect runtime
// helpers TinyGo's stdlib can't link; signing isn't reachable from
// the install-page WASM either way, so the build-tag split is a
// pure WASM-bundle reduction with no functional cost.

// Validate checks if entry is valid.
func (e *Entry) Validate(validateTimestamp bool) error {
	// Must have version
	if e.Version == "" {
		return ErrValidationNoVersion
	}

	// Must be signed
	if e.Signature == "" {
		return ErrValidationNoSignature
	}

	// The Keys field must exist
	if e.Static.Null() {
		return ErrValidationNilKeys
	}

	// A record must have either client or server record
	if e.Client == nil && e.Server == nil {
		return ErrValidationNoClientOrServer
	}

	if e.Server != nil && e.Server.Address == "" {
		return ErrValidationEmptyServerAddress
	}

	if e.Server != nil && AddressUnspecified(e.Server.Address) {
		return ErrValidationUnspecifiedServerAddress
	}

	if validateTimestamp {
		now, ts := time.Now(), time.Unix(0, e.Timestamp)
		earliestAcceptable := now.Add(-entryLifetime)
		latestAcceptable := now.Add(allowedEntryTimestampError) // in case when time on nodes mismatches a bit

		if ts.After(latestAcceptable) || ts.Before(earliestAcceptable) {
			return ErrValidationOutdatedTime
		}
	}

	return nil
}

// ValidateIteration verifies Entry's Sequence against nextEntry.
func (e *Entry) ValidateIteration(nextEntry *Entry) error {

	// Sequence value must be greater then current sequence.
	if nextEntry.Sequence <= e.Sequence {
		return ErrValidationWrongSequence
	}

	currentTimeStamp := time.Unix(0, e.Timestamp)
	nextTimeStamp := time.Unix(0, nextEntry.Timestamp)

	// Timestamp must be greater than current timestamp.
	if nextTimeStamp.Before(currentTimeStamp) {
		return ErrValidationWrongTime
	}

	return nil
}

// Copy performs a deep copy of two entries. It is safe to use with empty entries
func Copy(dst, src *Entry) {
	if dst.Server == nil && src.Server != nil {
		dst.Server = &Server{}
	}
	if dst.Client == nil && src.Client != nil {
		dst.Client = &Client{}
	}

	if src.Server == nil {
		dst.Server = nil
	} else {
		*dst.Server = *src.Server
	}
	if src.Client == nil {
		dst.Client = nil
	} else {
		*dst.Client = *src.Client
		if src.Client.DelegatedServers != nil {
			dst.Client.DelegatedServers = make([]cipher.PubKey, len(src.Client.DelegatedServers))
			copy(dst.Client.DelegatedServers, src.Client.DelegatedServers)
		}
	}

	dst.Static = src.Static
	dst.Signature = src.Signature
	dst.Version = src.Version
	dst.Sequence = src.Sequence
	dst.Timestamp = src.Timestamp
	dst.ClientType = src.ClientType
	// Protocol is signed like every other field; dropping it here silently
	// stripped "quic" from entries read back through the mock discovery.
	dst.Protocol = src.Protocol
	dst.PQBinding = src.PQBinding
}

// PQBindingCheck verifies e.PQBinding and that it binds e.Static. An entry
// without a binding passes.
func (e *Entry) PQBindingCheck() error {
	if e.PQBinding == nil {
		return nil
	}
	if e.PQBinding.PK != e.Static || e.PQBinding.Verify() != nil {
		return ErrValidationPQBinding
	}
	return nil
}

// AddressUnspecified reports whether the host of addr is empty or an
// unspecified IP (0.0.0.0, ::), a bind address no peer can dial.
func AddressUnspecified(addr string) bool {
	i := strings.LastIndexByte(addr, ':')
	if i < 0 {
		return false
	}
	host := strings.TrimSuffix(strings.TrimPrefix(addr[:i], "["), "]")
	if host == "" {
		return true
	}
	ip, err := netip.ParseAddr(host)
	return err == nil && ip.IsUnspecified()
}
