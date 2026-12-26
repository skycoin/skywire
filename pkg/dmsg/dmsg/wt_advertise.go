// Package dmsg pkg/dmsg/dmsg/wt_advertise.go c1-net-dmsg
//
// What a server advertises about WebTransport. Untagged, unlike wt.go, so callers that only
// advertise build for every target.
package dmsg

// WTPath is the HTTP/3 path the WebTransport endpoint is served on. The
// advertised Server.AddressWT URL includes it (e.g. "https://host:port/dmsg").
const WTPath = "/dmsg"

// AdvertiseWT publishes url and the current and next cert hashes, for a server whose
// sessions arrive through ServeWTSession.
func (s *Server) AdvertiseWT(url string, certHash, nextCertHash [32]byte) {
	s.setAdvertisedWT(url, certHash, nextCertHash)
}
