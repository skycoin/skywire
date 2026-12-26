// Package dmsg pkg/dmsg/dmsg/types.go c1-net-dmsg
package dmsg

import (
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"time"

	"github.com/0magnet/yamux"
	"github.com/xtaci/smux"

	"github.com/skycoin/skywire/pkg/cipher"
)

const (
	// Type returns the stream type string.
	Type = "dmsg"

	// HandshakePayloadVersion contains payload version to maintain compatibility with future versions
	// of HandshakeData format.
	HandshakePayloadVersion = "2.0"
)

var (
	// DialTimeout defines the duration a TCP dial to a dmsg server should take.
	// This prevents blocking for minutes on unresponsive/overloaded servers.
	DialTimeout = 10 * time.Second

	// HandshakeTimeout bounds a stream handshake. Longer means the destination is unreachable.
	HandshakeTimeout = 5 * time.Second

	// quicMaxIncomingStreams caps a peer's open streams, since quic-go's default 100 is too low
	// for busy visors.
	quicMaxIncomingStreams int64 = 1 << 14

	// quicStreamOpenTimeout bounds waiting for a free QUIC stream, or relaying to a peer at its
	// limit leaks goroutines.
	quicStreamOpenTimeout = DialTimeout

	// quicStreamDrainTimeout bounds how long a closed QUIC stream waits for the
	// peer's FIN before it stops reading.
	quicStreamDrainTimeout = DialTimeout

	// StreamIdleTimeout closes streams idle of reads, so stuck ones do not hold ephemeral ports.
	StreamIdleTimeout = 2 * time.Minute

	// AcceptBufferSize is each Listener's pending-stream buffer. 20 saturated under restart
	// bursts, and drops give ErrAcceptChanMaxed.
	AcceptBufferSize = 256
)

// YamuxConfig returns a tuned yamux configuration for dmsg sessions.
func YamuxConfig() *yamux.Config {
	return &yamux.Config{
		AcceptBacklog:     512,
		EnableKeepAlive:   true,
		KeepAliveInterval: 30 * time.Second,
		// 45s ConnectionWriteTimeout tolerates cold-start congestion, since 10s killed live
		// sessions and caused churn.
		ConnectionWriteTimeout: 45 * time.Second,
		MaxStreamWindowSize:    256 * 1024,
		// 45s StreamOpenTimeout lets the SYN land after a cold-start burst, since 20s caused churn.
		StreamOpenTimeout:  45 * time.Second,
		StreamCloseTimeout: 30 * time.Second,
		LogOutput:          io.Discard,
	}
}

// SmuxConfig returns a tuned smux configuration for dmsg sessions.
func SmuxConfig() *smux.Config {
	return &smux.Config{
		Version:           2,
		KeepAliveInterval: 10 * time.Second,
		KeepAliveTimeout:  30 * time.Second,
		MaxFrameSize:      32768,
		MaxReceiveBuffer:  1048576,
		MaxStreamBuffer:   65536,
	}
}

// Addr implements net.Addr for dmsg addresses.
type Addr struct {
	PK   cipher.PubKey `json:"public_key"`
	Port uint16        `json:"port"`
}

// Network returns "dmsg"
func (Addr) Network() string {
	return Type
}

// String returns public key and port of node split by colon.
func (a Addr) String() string {
	if a.Port == 0 {
		return fmt.Sprintf("%s:~", a.PK)
	}
	return fmt.Sprintf("%s:%d", a.PK, a.Port)
}

// ShortString returns a shortened string representation of the address.
func (a Addr) ShortString() string {
	const PKLen = 8
	if a.Port == 0 {
		return fmt.Sprintf("%s:~", a.PK.String()[:PKLen])
	}
	return fmt.Sprintf("%s:%d", a.PK.String()[:PKLen], a.Port)
}

// Set implements pflag.Value for Addr.
func (a *Addr) Set(s string) error {
	parts := strings.Split(s, ":")
	for i, part := range parts {
		parts[i] = strings.TrimSpace(part)
	}
	switch len(parts) {
	case 0:
		a.PK = cipher.PubKey{}
		a.Port = 0
		return nil
	case 1:
		return a.PK.Set(parts[0])
	case 2:
		if parts[0] == "" {
			a.PK = cipher.PubKey{}
		} else {
			if err := a.PK.Set(parts[0]); err != nil {
				return err
			}
		}
		if parts[1] == "~" || parts[1] == "" {
			a.Port = 0
		} else {
			_, err := fmt.Sscan(parts[1], &a.Port)
			return err
		}
		return nil
	default:
		return errors.New("invalid dmsg.Addr string")
	}
}

// Type implements pflag.Value for Addr.
func (Addr) Type() string {
	return "dmsg.Addr"
}

/* Request & Response */

const sigLen = len(cipher.Sig{})

// SignedObject represents a gob-encoded structure prepended with a signature.
type SignedObject []byte

// MakeSignedStreamRequest encodes and signs a StreamRequest into a SignedObject format.
func MakeSignedStreamRequest(req *StreamRequest, sk cipher.SecKey) (SignedObject, error) {
	obj, err := encodeGob(req)
	if err != nil {
		return nil, fmt.Errorf("dmsg: encode stream request: %w", err)
	}
	sig, err := SignBytes(obj, sk)
	if err != nil {
		return nil, err
	}
	signedObj := append(sig[:], obj...)
	req.raw = signedObj
	return signedObj, nil
}

// MakeSignedStreamResponse encodes and signs a StreamResponse into a SignedObject format.
func MakeSignedStreamResponse(resp *StreamResponse, sk cipher.SecKey) (SignedObject, error) {
	obj, err := encodeGob(resp)
	if err != nil {
		return nil, fmt.Errorf("dmsg: encode stream response: %w", err)
	}
	sig, err := SignBytes(obj, sk)
	if err != nil {
		return nil, err
	}
	signedObj := append(sig[:], obj...)
	resp.raw = signedObj
	return signedObj, nil
}

// Valid returns true if the SignedObject has a valid length.
func (so SignedObject) Valid() bool {
	return len(so) > sigLen
}

// Hash returns the hash of the SignedObject.
func (so SignedObject) Hash() cipher.SHA256 {
	return cipher.SumSHA256(so)
}

// Sig returns the prepended signature section of the SignedObject.
func (so SignedObject) Sig() cipher.Sig {
	var sig cipher.Sig
	copy(sig[:], so)
	return sig
}

// Object returns the bytes of the SignedObject that contain the encoded object.
func (so SignedObject) Object() []byte {
	return so[sigLen:]
}

// ObtainStreamRequest obtains a StreamRequest from the encoded object bytes.
func (so SignedObject) ObtainStreamRequest() (StreamRequest, error) {
	if !so.Valid() {
		return StreamRequest{}, ErrSignedObjectInvalid
	}
	var req StreamRequest
	err := decodeGob(&req, so[sigLen:])
	req.raw = so
	return req, err
}

// ObtainStreamResponse obtains a StreamResponse from the encoded object bytes.
func (so SignedObject) ObtainStreamResponse() (StreamResponse, error) {
	if !so.Valid() {
		return StreamResponse{}, ErrSignedObjectInvalid
	}
	var resp StreamResponse
	err := decodeGob(&resp, so[sigLen:])
	resp.raw = so
	return resp, err
}

// StreamRequest represents a stream dial request object.
type StreamRequest struct {
	Timestamp int64
	SrcAddr   Addr
	DstAddr   Addr
	IPinfo    bool
	// GeoInfo asks the server to fill geo fields. It needs IPinfo, and older servers ignore it.
	GeoInfo  bool
	NoiseMsg []byte
	// AcceptsServerRefusal says the dialer checks a refusal against the server's
	// key. A build without the field ignores it, and unset it encodes as nothing.
	AcceptsServerRefusal bool

	raw SignedObject `enc:"-"` // back reference.
}

// verifySig checks a signed object. Tests count the checks through it.
var verifySig = cipher.VerifyPubKeySignedPayload

// Verify verifies the StreamRequest, signature included.
func (req StreamRequest) Verify(lastTimestamp int64) error {
	if err := req.verifyFields(lastTimestamp); err != nil {
		return err
	}
	if err := verifySig(req.SrcAddr.PK, req.raw.Sig(), req.raw.Object()); err != nil {
		return ErrReqInvalidSig.Wrap(err)
	}
	return nil
}

// verifyFields checks everything in the StreamRequest but the signature.
func (req StreamRequest) verifyFields(lastTimestamp int64) error {
	if req.SrcAddr.PK.Null() {
		return ErrReqInvalidSrcPK
	}
	if req.SrcAddr.Port == 0 {
		return ErrReqInvalidSrcPort
	}
	if req.DstAddr.PK.Null() {
		return ErrReqInvalidDstPK
	}
	if req.DstAddr.Port == 0 {
		return ErrReqInvalidDstPort
	}
	if req.Timestamp <= lastTimestamp {
		return ErrReqInvalidTimestamp
	}
	return nil
}

// StreamResponse is the response of a StreamRequest.
type StreamResponse struct {
	ReqHash  cipher.SHA256 // Hash of associated dial request.
	Accepted bool          // Whether the request is accepted.
	IP       net.IP        // IP address of the node.
	// Geo fields are set only with IPinfo, GeoInfo and a server lookup. Fall back to local when
	// GeoCountry is empty.
	GeoCountry string  // ISO country code
	GeoRegion  string  // ISO region/subdivision code
	GeoLat     float64 // latitude
	GeoLon     float64 // longitude
	ErrCode    errorCode
	NoiseMsg   []byte
	// Timestamp is the server's clock in Unix nanoseconds when it answered an
	// IP request, so an IPProof cannot be replayed later. Older servers send 0.
	Timestamp int64

	raw SignedObject `enc:"-"` // back reference.
}

// Verify verifies the StreamResponse.
func (resp StreamResponse) Verify(req StreamRequest) error {
	return resp.verify(req, true)
}

// verify checks the StreamResponse, and its signature when sig is set.
func (resp StreamResponse) verify(req StreamRequest, sig bool) error {
	if err := resp.verifyOrigin(req, sig); err != nil {
		return err
	}
	return resp.refusal()
}

// verifyOrigin checks that the response answers req, and its signature when
// sig is set.
func (resp StreamResponse) verifyOrigin(req StreamRequest, sig bool) error {
	if resp.ReqHash != req.raw.Hash() {
		return ErrDialRespInvalidHash
	}
	if sig {
		if err := verifySig(req.DstAddr.PK, resp.raw.Sig(), resp.raw.Object()); err != nil {
			return ErrDialRespInvalidSig.Wrap(err)
		}
	}
	return nil
}

// refusal returns the error an unaccepted response carries, nil if accepted.
func (resp StreamResponse) refusal() error {
	if resp.Accepted {
		return nil
	}
	ok, err := ErrorFromCode(resp.ErrCode)
	if !ok {
		err = ErrDialRespNotAccepted
	}
	return err
}

// SignBytes signs the provided bytes with the given secret key.
func SignBytes(b []byte, sk cipher.SecKey) (cipher.Sig, error) {
	sig, err := cipher.SignPayload(b, sk)
	if err != nil {
		return cipher.Sig{}, fmt.Errorf("dmsg: error during sign: %w", err)
	}
	return sig, nil
}

// PeerAnnounce is a dialing server's signed offer to forward client streams over this link,
// bound to the session PK.
type PeerAnnounce struct {
	Timestamp int64
	SrcPK     cipher.PubKey // the announcing server's PK

	raw SignedObject `enc:"-"` // back reference.
}

// MakeSignedPeerAnnounce encodes and signs a PeerAnnounce into a SignedObject.
func MakeSignedPeerAnnounce(a *PeerAnnounce, sk cipher.SecKey) (SignedObject, error) {
	obj, err := encodeGob(a)
	if err != nil {
		return nil, fmt.Errorf("dmsg: encode peer announce: %w", err)
	}
	sig, err := SignBytes(obj, sk)
	if err != nil {
		return nil, err
	}
	signedObj := append(sig[:], obj...)
	a.raw = signedObj
	return signedObj, nil
}

// ObtainPeerAnnounce obtains a PeerAnnounce from the encoded object bytes.
func (so SignedObject) ObtainPeerAnnounce() (PeerAnnounce, error) {
	if !so.Valid() {
		return PeerAnnounce{}, ErrSignedObjectInvalid
	}
	var a PeerAnnounce
	err := decodeGob(&a, so[sigLen:])
	a.raw = so
	return a, err
}

// Verify requires a non-null SrcPK equal to the session's remote PK and a valid signature,
// which prevents spoofing.
func (a PeerAnnounce) Verify(remoteStatic cipher.PubKey) error {
	if a.SrcPK.Null() {
		return ErrReqInvalidSrcPK
	}
	if a.SrcPK != remoteStatic {
		return ErrReqInvalidSrcPK
	}
	if err := verifySig(a.SrcPK, a.raw.Sig(), a.raw.Object()); err != nil {
		return ErrReqInvalidSig.Wrap(err)
	}
	return nil
}
