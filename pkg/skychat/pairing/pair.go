// Package pairing pkg/skychat/pairing/pair.go c3-app-chat
//
// One CXO node per pair side on the deterministic pair port, publishing to the peer only
// and subscribing to the peer's feed. Open and Connect are split for the handshake.
package pairing

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/cxo/treestore"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/dmsg/dmsgcxo"
	"github.com/skycoin/skywire/pkg/logging"
)

// MessagePathPrefix is the path prefix of message leaves, so other metadata under other
// prefixes does not surface as messages.
const MessagePathPrefix = "msgs"

// announceRetryAfter is the minimum time between retries of a failed announcement. Retries
// happen only on Send, not on a timer.
const announceRetryAfter = 30 * time.Second

// pairKeepRoots keeps the last few Roots, so a peer on a slow link can finish
// filling a Root after the next one is published.
const pairKeepRoots = 10

// MessageTypeDelete marks a record that retracts the message named by ID. Handlers skip any
// non-empty Type, while older peers may show it as a blank bubble.
const MessageTypeDelete = "delete"

// Message is the wire form of a chat message in a pair feed.
type Message struct {
	Text string    `json:"text"`
	TS   time.Time `json:"ts"`

	// Type is empty for a chat message and MessageTypeDelete for a retraction. omitempty keeps
	// the common record unchanged on the wire.
	Type string `json:"type,omitempty"`

	// ID is the MsgID a delete record retracts. Chat messages omit it.
	ID string `json:"id,omitempty"`

	// Seq is the publisher's per-pair counter, also in the leaf path, that keeps MsgID unique
	// within a nanosecond. Records from older peers lack it, so their ids end in -0.
	Seq uint64 `json:"seq,omitempty"`
}

// MsgID names this message on both ends. It uses only fields sealed in the body, so a later
// delete can refer to it.
func (m Message) MsgID() string {
	return strconv.FormatInt(m.TS.UnixNano(), 10) + "-" + strconv.FormatUint(m.Seq, 10)
}

// MessageHandler is called for every new peer message on the subscriber's update goroutine,
// so it should not block.
type MessageHandler func(peerPK cipher.PubKey, msg Message)

// Config bundles the inputs Pair.Open needs.
type Config struct {
	// MyPK / MySK are this visor's identity.
	MyPK cipher.PubKey
	MySK cipher.SecKey

	// PeerPK is the chat partner.
	PeerPK cipher.PubKey

	// DmsgC is the shared DMSG client.
	DmsgC *dmsg.Client

	// DataDir is the per-visor parent directory for CXO state. Each
	// Pair carves its own pair/<peer-pk-hex>/ subtree inside it.
	DataDir string

	// InMemoryDB keeps the pair's CXO tree in memory and ignores DataDir. js/wasm needs it
	// because the on-disk CXDS there always errors.
	InMemoryDB bool

	// Logger is optional; nil falls back to a tag-based default.
	Logger *logging.Logger

	// BatchWindow forwards to the publisher (see treestore.Config).
	BatchWindow time.Duration

	// Ratchet is the persisted forward-secrecy state. If nil, Open mints a first keypair.
	Ratchet *RatchetState

	// OnRatchetChange gets the ratchet snapshot on every advance so it can be saved. Without it
	// a restart loses the derived epochs.
	OnRatchetChange func(RatchetState)
}

// Pair is one live chat pair. Safe for concurrent use after Open
// returns; Send and Close may be called from any goroutine.
type Pair struct {
	cfg  Config
	port uint16

	pub *treestore.Publisher
	sub *treestore.Subscriber

	// key is the legacy static ECDH key, kept only for leaves from before the ratchet and for
	// peers that never announce one. New messages use an epoch key.
	key pairKey

	// ratchet holds our ratchet secret, the peer's announced key and the ring of epoch keys
	// that still open history.
	ratchet *ratchetState

	// onRatchetChange persists the ratchet after every advance.
	onRatchetChange func(RatchetState)

	// deferred holds leaves of epochs we cannot derive yet. The peer's announcement may sync
	// after them and OnUpdate fires once per leaf, so dropping them would lose them for good.
	deferredMu sync.Mutex
	deferred   []deferredLeaf

	// announceMu guards the announcement bookkeeping below. Retries are rate limited per
	// generation and all of it is used only from Send.
	announceMu      sync.Mutex
	announcedGen    uint64
	triedGen        uint64
	lastAnnounceTry time.Time

	// seq disambiguates messages with the same nanosecond, so tight send loops don't overwrite
	// leaves.
	seq atomic.Uint64

	handler MessageHandler

	connect connectLoop
	closed  atomic.Bool

	log *logging.Logger
}

// Open builds the pair's CXO node with a publisher allowlisting only PeerPK and a
// subscriber that stays unconnected until Connect.
func Open(cfg Config) (*Pair, error) {
	if cfg.DmsgC == nil {
		return nil, errors.New("pairing: Open: DmsgC required")
	}
	if cfg.PeerPK == (cipher.PubKey{}) {
		return nil, errors.New("pairing: Open: PeerPK required")
	}
	if cfg.DataDir == "" && !cfg.InMemoryDB {
		return nil, errors.New("pairing: Open: DataDir required (unless InMemoryDB)")
	}
	log := cfg.Logger
	if log == nil {
		log = logging.MustGetLogger("skychat-pair")
	}

	port, err := ComputePairPort(cfg.MyPK, cfg.PeerPK)
	if err != nil {
		return nil, fmt.Errorf("pairing: Open: compute port: %w", err)
	}

	// Derive the key first so a bad peer PK fails before any CXO node starts.
	key, err := derivePairKey(cfg.MySK, cfg.PeerPK)
	if err != nil {
		return nil, fmt.Errorf("pairing: Open: %w", err)
	}

	peerHex := cfg.PeerPK.Hex()
	pub, err := treestore.NewWithDMSG(dmsgcxo.Network{Client: cfg.DmsgC}, cfg.MySK, treestore.PubConfig{
		BatchWindow:         cfg.BatchWindow,
		Logger:              log,
		DataDir:             filepath.Join(cfg.DataDir, "pair", peerHex),
		InMemoryDB:          cfg.InMemoryDB,
		DmsgPort:            port,
		SubscriberAllowlist: []cipher.PubKey{cfg.PeerPK},
		// No fsync is needed, since a torn write costs at most one batch that the next sync
		// recovers.
		NoSyncCXDS: true,
		KeepRoots:  pairKeepRoots,
	})
	if err != nil {
		return nil, fmt.Errorf("pairing: Open: build publisher: %w", err)
	}

	// Subscriber piggybacks on the publisher's CXO node. One node
	// per pair side hosts both roles, addressed by feed PK.
	sub, err := treestore.NewSubscriberOnNode(pub.Node(), cfg.PeerPK, treestore.SubConfig{
		Logger: log,
	})
	if err != nil {
		_ = pub.Close() //nolint:errcheck
		return nil, fmt.Errorf("pairing: Open: attach subscriber: %w", err)
	}
	// The ratchet/ prefix carries the peer's announced keys. Without it the pair would stay on
	// the legacy static key forever.
	sub.SetPrefixes([]string{MessagePathPrefix, RatchetPathPrefix})

	now := time.Now().UTC()
	var rt *ratchetState
	if cfg.Ratchet != nil {
		rt = restoreRatchetState(*cfg.Ratchet, now)
	} else {
		rt = newRatchetState(now)
	}

	p := &Pair{
		cfg: cfg, port: port, pub: pub, sub: sub, key: key, log: log,
		ratchet:         rt,
		onRatchetChange: cfg.OnRatchetChange,
	}
	sub.OnUpdate(p.onUpdate)

	// Save the ratchet now, or a restart would mint generation 1 again under a new secret while
	// the peer holds the old announcement.
	p.saveRatchet()

	// No announcement here, and no background timer to publish one
	// either — Send does it. See maybeAnnounce.
	return p, nil
}

// maybeAnnounce publishes our ratchet key, rotating first if due, in the caller's publish
// batch. It runs from Send, so forward secrecy starts once both sides have sent.
func (p *Pair) maybeAnnounce(now time.Time) {
	if p.closed.Load() {
		return
	}
	if p.ratchet.rotationDue(now) {
		gen := p.ratchet.rotate(now)
		p.log.WithField("peer", p.cfg.PeerPK.Hex()).WithField("generation", gen).
			Debug("pairing: rotated ratchet key")
		p.saveRatchet()
	}
	gen := p.ratchet.generation()

	p.announceMu.Lock()
	switch {
	case p.announcedGen == gen:
		// Already out. Re-publishing the same leaf would be a no-op
		// write on every send.
		p.announceMu.Unlock()
		return
	case p.triedGen == gen && now.Sub(p.lastAnnounceTry) < announceRetryAfter:
		// The backoff is per generation, since a fresh rotation must go out at once or the peer
		// cannot derive the new epoch.
		p.announceMu.Unlock()
		return
	}
	p.triedGen, p.lastAnnounceTry = gen, now
	p.announceMu.Unlock()

	if p.publishRatchet() {
		p.announceMu.Lock()
		p.announcedGen = gen
		p.announceMu.Unlock()
	}
}

// publishRatchet signs and publishes our announcement at ratchet/<generation>. It is
// idempotent and best effort, and the legacy key works until it succeeds.
func (p *Pair) publishRatchet() bool {
	if p.closed.Load() {
		return false
	}
	a, err := p.ratchet.announce(p.cfg.MySK, time.Now().UTC())
	if err != nil {
		p.log.WithError(err).Debug("pairing: could not sign ratchet announcement")
		return false
	}
	body, err := marshalRatchet(a)
	if err != nil {
		p.log.WithError(err).Debug("pairing: could not marshal ratchet announcement")
		return false
	}
	path := RatchetPathPrefix + "/" + strconv.FormatUint(a.Generation, 10)
	if err := p.pub.Put(path, body); err != nil {
		p.log.WithError(err).WithField("path", path).
			Debug("pairing: could not publish ratchet announcement; will retry on the next send")
		return false
	}
	return true
}

// saveRatchet hands the ratchet's current snapshot to the persistence
// callback.
func (p *Pair) saveRatchet() {
	if p.onRatchetChange == nil {
		return
	}
	p.onRatchetChange(p.ratchet.snapshot())
}

// EpochID returns the epoch now sealed under, or false while on the legacy static key, as
// before both sides have sent. The UI shows which mode is in use.
func (p *Pair) EpochID() (EpochID, bool) {
	id, _, ok := p.ratchet.currentEpoch()
	return id, ok
}

// Connect dials the peer and subscribes, and is a no-op if connected. ctx bounds the dial.
// It returns ErrPairClosed after Close.
func (p *Pair) Connect(ctx context.Context) error {
	if p.closed.Load() {
		return ErrPairClosed
	}
	if err := p.sub.Connect(ctx, p.cfg.PeerPK); err != nil {
		return fmt.Errorf("pairing: Connect: %w", err)
	}
	return nil
}

// Port returns the deterministic DMSG port this pair uses on both sides.
func (p *Pair) Port() uint16 {
	return p.port
}

// PeerPK is a convenience accessor.
func (p *Pair) PeerPK() cipher.PubKey {
	return p.cfg.PeerPK
}

// SetMessageHandler registers (or replaces) the inbound-message
// callback. Pass nil to unregister.
func (p *Pair) SetMessageHandler(h MessageHandler) {
	p.handler = h
}

// ErrPairClosed is returned by Send and Connect after Close, so callers can tell a closed
// pair from a transient publisher error.
var ErrPairClosed = errors.New("pairing: pair is closed")

// Send seals text and publishes it to our outbox feed. The path stays plaintext.
// It returns ErrPairClosed after Close.
func (p *Pair) Send(text string) error {
	_, err := p.SendID(text)
	return err
}

// SendID is Send that also returns the new MsgID, which a caller needs to retract the
// message later.
func (p *Pair) SendID(text string) (string, error) {
	return p.publish(Message{Text: text})
}

// SendDelete publishes a delete record for id on the same feed, so an offline peer applies
// it on next sync. The feed is single-writer, so only our own messages can be retracted.
func (p *Pair) SendDelete(id string) error {
	if id == "" {
		return errors.New("pairing: SendDelete: empty id")
	}
	if _, err := p.publish(Message{Type: MessageTypeDelete, ID: id}); err != nil {
		return err
	}
	path, ok := messageLeafPath(id)
	if !ok {
		return nil
	}
	if err := p.pub.Delete(path); err != nil {
		return fmt.Errorf("pairing: SendDelete: %w", err)
	}
	return nil
}

// messageLeafPath returns the feed path of the message a MsgID names.
func messageLeafPath(id string) (string, bool) {
	ts, seq, ok := strings.Cut(id, "-")
	if !ok {
		return "", false
	}
	for _, n := range []string{ts, seq} {
		if _, err := strconv.ParseUint(n, 10, 64); err != nil {
			return "", false
		}
	}
	return MessagePathPrefix + "/" + ts + "/" + seq, true
}

// publish timestamps, seals and puts msg on the outbox feed and returns its MsgID.
func (p *Pair) publish(msg Message) (string, error) {
	if p.closed.Load() {
		return "", ErrPairClosed
	}
	now := time.Now().UTC()
	// Announce first so the ratchet leaf and this message go out in one publish batch.
	p.maybeAnnounce(now)

	// Take seq before sealing, since the body and the leaf path must carry the same number.
	seq := p.seq.Add(1)
	msg.TS, msg.Seq = now, seq
	body, err := json.Marshal(msg)
	if err != nil {
		return "", fmt.Errorf("pairing: Send: marshal: %w", err)
	}
	// The static key is used only until the peer's first announcement arrives. There is never a
	// downgrade once an epoch exists.
	var sealed []byte
	if id, key, ok := p.ratchet.currentEpoch(); ok {
		sealed, err = sealEnvelope(id, key, body)
		if err != nil {
			return "", fmt.Errorf("pairing: Send: %w", err)
		}
		p.ratchet.noteSent()
	} else {
		sealed, err = sealMessage(p.key, body)
		if err != nil {
			return "", fmt.Errorf("pairing: Send: %w", err)
		}
	}
	path := MessagePathPrefix + "/" + strconv.FormatInt(now.UnixNano(), 10) + "/" + strconv.FormatUint(seq, 10)
	if err := p.pub.Put(path, sealed); err != nil {
		return "", fmt.Errorf("pairing: Send: put %q: %w", path, err)
	}
	return msg.MsgID(), nil
}

// Close tears down the subscriber + publisher (and the underlying
// CXO node, owned by the publisher). Idempotent.
func (p *Pair) Close() error {
	p.connect.stop()
	if !p.closed.CompareAndSwap(false, true) {
		return nil
	}
	// The fields stay set, since a send may be under way.
	var firstErr error
	if p.sub != nil {
		firstErr = p.sub.Close()
	}
	if p.pub != nil {
		if err := p.pub.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// onUpdate is the subscriber callback that opens and dispatches messages. Foreign or
// tampered leaves are dropped silently.
func (p *Pair) onUpdate(events []treestore.UpdateEvent) {
	for _, ev := range events {
		if ev.Value == nil {
			continue
		}
		// Apply ratchet announcements before opening messages in the batch, or a resync would drop
		// messages sealed under the new epoch.
		if strings.HasPrefix(ev.Path, RatchetPathPrefix+"/") {
			p.applyRatchetLeaf(ev.Value)
		}
	}
	h := p.handler
	if h == nil {
		return
	}
	for _, ev := range events {
		if ev.Value == nil || strings.HasPrefix(ev.Path, RatchetPathPrefix+"/") {
			continue
		}
		p.deliverLeaf(h, ev.Path, ev.Value)
	}
}

// deliverLeaf opens one message leaf and calls the handler. A leaf of an epoch we cannot
// derive yet is parked, and any other failure is dropped.
func (p *Pair) deliverLeaf(h MessageHandler, path string, leaf []byte) {
	plaintext, err := p.openLeaf(leaf)
	if err != nil {
		if id, _, tagged := parseEnvelope(leaf); tagged {
			if _, held := p.ratchet.keyFor(id); !held {
				p.deferLeaf(path, leaf)
				p.log.WithField("path", path).WithField("epoch", id.String()).
					Debug("pairing: parked a leaf until its epoch key arrives")
				return
			}
		}
		p.log.WithError(err).WithField("path", path).
			Debug("pairing: ignoring undecryptable leaf")
		return
	}
	var msg Message
	if err := json.Unmarshal(plaintext, &msg); err != nil {
		p.log.WithError(err).WithField("path", path).
			Debug("pairing: ignoring undecodable leaf")
		return
	}
	h(p.cfg.PeerPK, msg)
}

// deferredLeaf is one parked message plus the path it came from, which
// doubles as its dedup key.
type deferredLeaf struct {
	path string
	body []byte
}

// maxDeferredLeaves caps parked leaves, so a peer using epochs it never announces cannot
// grow the list without limit.
const maxDeferredLeaves = 256

func (p *Pair) deferLeaf(path string, body []byte) {
	p.deferredMu.Lock()
	defer p.deferredMu.Unlock()
	for _, d := range p.deferred {
		if d.path == path {
			return
		}
	}
	p.deferred = append(p.deferred, deferredLeaf{path: path, body: append([]byte(nil), body...)})
	if len(p.deferred) > maxDeferredLeaves {
		p.deferred = p.deferred[len(p.deferred)-maxDeferredLeaves:]
	}
}

// drainDeferred retries parked leaves and keeps the rest. Call it after a ratchet advance,
// the only event that can add a key.
func (p *Pair) drainDeferred() {
	h := p.handler
	if h == nil {
		return
	}
	p.deferredMu.Lock()
	pending := p.deferred
	p.deferred = nil
	p.deferredMu.Unlock()

	for _, d := range pending {
		p.deliverLeaf(h, d.path, d.body)
	}
}

// openLeaf decrypts an epoch envelope with the ring, or a legacy blob with the static key.
// The ring is bounded, so old history failing to open is expected.
func (p *Pair) openLeaf(leaf []byte) ([]byte, error) {
	id, body, tagged := parseEnvelope(leaf)
	if !tagged {
		return openMessage(p.key, leaf)
	}
	key, ok := p.ratchet.keyFor(id)
	if !ok {
		return nil, fmt.Errorf("pairing: no key for epoch %s (rotated out of the ring, or not yet derived)", id)
	}
	return openMessage(key, body)
}

// applyRatchetLeaf verifies a peer announcement and applies it. Each one is persisted, even
// an old one, since its epoch key may open messages already in the feed.
func (p *Pair) applyRatchetLeaf(body []byte) {
	a, err := unmarshalRatchet(body, p.cfg.PeerPK)
	if err != nil {
		p.log.WithError(err).Debug("pairing: ignoring invalid ratchet announcement")
		return
	}
	advanced, err := p.ratchet.observePeer(a, time.Now().UTC())
	if err != nil {
		p.log.WithError(err).WithField("generation", a.Generation).
			Debug("pairing: could not derive an epoch from the peer's ratchet key")
		return
	}
	p.saveRatchet()
	// Retry parked leaves even if not advanced, since an older announcement still adds a key.
	p.drainDeferred()
	if advanced {
		id, _ := p.EpochID()
		p.log.WithField("peer", p.cfg.PeerPK.Hex()).
			WithField("generation", a.Generation).WithField("epoch", id.String()).
			Debug("pairing: advanced to a new epoch")
	}
}
