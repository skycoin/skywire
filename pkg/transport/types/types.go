// Package tptypes pkg/transport/types/types.go c2-net-transport
package tptypes

// Type is a type of network. Type affects the way connection is established
// and the way data is sent
type Type string

const (
	// STCPR is a type of a transport that works via TCP and resolves addresses using address-resolver service.
	STCPR Type = "stcpr"
	// SUDPH is a type of a transport that works via UDP, resolves addresses using address-resolver service,
	// and uses UDP hole punching.
	SUDPH Type = "sudph"
	// STCP is a type of a transport that works via TCP and resolves addresses using PK table.
	STCP Type = "stcp"
	// DMSG is a type of a transport that works through an intermediary service
	DMSG Type = "dmsg"
	// QUIC ("squicr") is QUIC/UDP with noise, resolved via AR, with TLS bound to the skywire key
	// (#2607). "squic" and "quic" are still accepted.
	QUIC Type = "squicr"
	// QUICLegacy and QUICLegacy2 are old names "quic" and "squic", accepted on input but never
	// emitted.
	QUICLegacy  Type = "quic"
	QUICLegacy2 Type = "squic"
	// WS ("swsr") is a direct visor-to-visor WebSocket transport, AR-resolved. Browsers can only
	// dial. "ws" is still accepted.
	WS Type = "swsr"
	// WSLegacy is the pre-rename wire name for WS ("ws" → "swsr"), accepted on
	// input so older configs / discovery entries keep working. Not emitted.
	WSLegacy Type = "ws"
	// WEBRTC is a direct peer-to-peer WebRTC DataChannel transport, signaled over dmsg, with no
	// relay.
	WEBRTC Type = "webrtc"
	// WT ("swtr") is a direct WebTransport link, AR-resolved, with a pinned self-signed cert.
	// Browsers can only dial. "wt" is still accepted.
	WT Type = "swtr"
	// WTLegacy is the pre-rename wire name for WT ("wt" → "swtr"), accepted on
	// input so older configs / discovery entries keep working. Not emitted.
	WTLegacy Type = "wt"

	// LOCAL is a host visor's in-process link to a deployment service it runs
	// under the service's own key. Nothing is routed over it.
	LOCAL Type = "local"
)

// NormalizeType maps legacy names ("quic", "squic", "ws", "wt") to canonical Types. Others
// pass through.
func NormalizeType(t Type) Type {
	switch t {
	case QUICLegacy, QUICLegacy2:
		return QUIC
	case WSLegacy:
		return WS
	case WTLegacy:
		return WT
	}
	return t
}

// Known returns every recognized type, the single source of truth for callers.
func Known() []Type {
	return []Type{STCPR, QUIC, SUDPH, STCP, WEBRTC, WS, WT, DMSG}
}

// Valid reports whether t names a recognized transport type. Alias-aware (the
// legacy "quic" name normalizes to "squic"), so older invocations keep working.
func Valid(t Type) bool {
	switch NormalizeType(t) {
	case STCPR, QUIC, SUDPH, STCP, WEBRTC, WS, WT, DMSG:
		return true
	default:
		return false
	}
}

// Relay reports whether t is a relay transport. Only DMSG is. It accepts aliases.
func Relay(t Type) bool {
	return NormalizeType(t) == DMSG
}

// Direct reports whether t is a known non-relay transport. Unknown types are neither direct
// nor relay. It accepts aliases.
func Direct(t Type) bool {
	return Valid(t) && !Relay(t)
}

// Local reports whether t is a host visor's in-process link to a service.
func Local(t Type) bool { return t == LOCAL }
