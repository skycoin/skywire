package dm

import (
	"context"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/skycoin/skywire/pkg/app/appnet"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/skychat/history"
	"github.com/skycoin/skywire/pkg/skychat/message"
)

// inbox stands in for the peers' dmsg-async inbox hosts: one host that holds
// for every key. A real host keeps the signer the visor verified as From.
type inbox struct {
	mu   sync.Mutex
	host cipher.PubKey
	next int
	msgs map[cipher.PubKey][]Parked
	refs map[string]bool
}

func newInbox(t *testing.T) *inbox {
	return &inbox{host: mustPK(t), msgs: map[cipher.PubKey][]Parked{}, refs: map[string]bool{}}
}

func (b *inbox) count(pk cipher.PubKey) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.msgs[pk])
}

// put deposits frame for to as from, as a host would, ignoring refs.
func (b *inbox) put(from, to cipher.PubKey, frame []byte, at time.Time) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.next++
	b.msgs[to] = append(b.msgs[to], Parked{ID: fmt.Sprint(b.next), Host: b.host, From: from, Frame: frame, At: at})
}

type inboxParker struct {
	b    *inbox
	self cipher.PubKey
}

func (p inboxParker) Park(_ context.Context, pk cipher.PubKey, frame []byte, ref string) (cipher.PubKey, error) {
	p.b.mu.Lock()
	seen := p.b.refs[p.self.Hex()+ref]
	p.b.refs[p.self.Hex()+ref] = true
	p.b.mu.Unlock()
	if !seen {
		p.b.put(p.self, pk, frame, time.Now())
	}
	return p.b.host, nil
}

func (p inboxParker) Unpark(context.Context) ([]Parked, error) {
	p.b.mu.Lock()
	defer p.b.mu.Unlock()
	return append([]Parked(nil), p.b.msgs[p.self]...), nil
}

func (p inboxParker) Ack(_ context.Context, done []Parked) error {
	p.b.mu.Lock()
	defer p.b.mu.Unlock()
	var keep []Parked
	for _, m := range p.b.msgs[p.self] {
		acked := false
		for _, d := range done {
			acked = acked || d.ID == m.ID
		}
		if !acked {
			keep = append(keep, m)
		}
	}
	p.b.msgs[p.self] = keep
	return nil
}

func boltStore(t *testing.T) *history.BoltStore {
	t.Helper()
	s, err := history.NewBoltStore(filepath.Join(t.TempDir(), "h.db"), history.DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() }) //nolint:errcheck
	return s
}

// A sends to B while B is offline: the message is parked. B comes back, files
// it at the time the host took it and acks it to A. A replayed copy is dropped.
func TestController_ParkedMessageReachesThePeer(t *testing.T) {
	hub := newMemHub()
	pkA, pkB := mustPK(t), mustPK(t)
	box := newInbox(t)
	recA, recB := &recorder{}, &recorder{}
	acked := make(chan string, 1)
	ctrlA := New(Config{
		Client: &memClient{hub, pkA}, Networks: []appnet.Type{appnet.TypeDmsg}, OnEvent: recA.on,
		Parker:    inboxParker{box, pkA},
		OnReceipt: func(_, id, kind string) { acked <- kind + ":" + id },
	})
	if err := ctrlA.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ctrlA.Close() }) //nolint:errcheck

	res, err := ctrlA.Send(context.Background(), pkB, appnet.TypeDmsg, "while you were out", SendOpts{RequestAck: true})
	if err != nil {
		t.Fatalf("send: %v", err)
	}
	if !res.Parked || res.ParkHost != box.host || res.Network != NetworkParked {
		t.Fatalf("result = %+v, want parked on %s", res, box.host)
	}
	if box.count(pkB) != 1 {
		t.Fatalf("inbox holds %d for B, want 1", box.count(pkB))
	}
	waitFor(t, recA, func(e Event) bool { return e.Dir == "out" && e.ID == res.ID && e.Network == string(NetworkParked) })
	box.mu.Lock()
	at := box.msgs[pkB][0].At.UTC()
	box.mu.Unlock()

	storeB := boltStore(t)
	ctrlB := New(Config{
		Client: &memClient{hub, pkB}, Networks: []appnet.Type{appnet.TypeDmsg}, OnEvent: recB.on,
		Store: storeB, Parker: inboxParker{box, pkB},
	})
	if err := ctrlB.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ctrlB.Close() }) //nolint:errcheck
	if n := ctrlB.Unpark(context.Background()); n != 1 {
		t.Fatalf("Unpark filed %d, want 1", n)
	}
	in := waitFor(t, recB, func(e Event) bool { return e.Dir == "in" && e.ID == res.ID })
	if in.Peer != pkA.Hex() || in.Text != "while you were out" || in.Network != string(NetworkParked) || !in.TS.Equal(at) {
		t.Errorf("inbound = %+v", in)
	}
	if box.count(pkB) != 0 {
		t.Error("filed message left on the host")
	}
	select {
	case got := <-acked:
		if got != message.TypeAck+":"+res.ID {
			t.Errorf("receipt = %s", got)
		}
	case <-time.After(2 * time.Second):
		t.Error("A got no ack for the parked message")
	}

	// A host that replays the message gets it removed, not filed twice.
	frame, err := (message.Envelope{Type: message.TypeMsg, ID: res.ID, Body: "while you were out"}).Marshal()
	if err != nil {
		t.Fatal(err)
	}
	box.put(pkA, pkB, frame, time.Now())
	if n := ctrlB.Unpark(context.Background()); n != 0 {
		t.Errorf("replay filed %d", n)
	}
	if box.count(pkB) != 0 {
		t.Error("replay left on the host")
	}
	msgs, err := storeB.ListByPeer(pkA.Hex(), 0)
	if err != nil || len(msgs) != 1 {
		t.Errorf("history = %d messages (%v), want 1", len(msgs), err)
	}
}

// A blocked peer's parked message is removed without surfacing.
func TestController_ParkedFromABlockedPeerIsDropped(t *testing.T) {
	hub := newMemHub()
	pkA, pkB := mustPK(t), mustPK(t)
	box := newInbox(t)
	rec := &recorder{}
	ctrlB := New(Config{
		Client: &memClient{hub, pkB}, Networks: []appnet.Type{appnet.TypeDmsg}, OnEvent: rec.on,
		Parker:         inboxParker{box, pkB},
		PreHandleFrame: func(peer cipher.PubKey, _ []byte) bool { return peer == pkA },
	})
	frame, err := (message.Envelope{Type: message.TypeMsg, ID: "x1", Body: "spam"}).Marshal()
	if err != nil {
		t.Fatal(err)
	}
	box.put(pkA, pkB, frame, time.Now())
	if n := ctrlB.Unpark(context.Background()); n != 0 {
		t.Errorf("filed %d", n)
	}
	if box.count(pkB) != 0 {
		t.Error("blocked message left on the host")
	}
	if _, ok := rec.find(func(Event) bool { return true }); ok {
		t.Error("blocked message surfaced")
	}
}

// Without a Parker, or for a message with no id, a send no network delivers
// still fails.
func TestController_UnparkableSendFails(t *testing.T) {
	hub := newMemHub()
	pkA, pkB := mustPK(t), mustPK(t)
	box := newInbox(t)
	for name, cfg := range map[string]Config{
		"no parker": {},
		"no id":     {Parker: inboxParker{box, pkA}, RawText: true},
	} {
		cfg.Client, cfg.Networks, cfg.OnEvent = &memClient{hub, pkA}, []appnet.Type{appnet.TypeDmsg}, func(Event) {}
		ctrl := New(cfg)
		res, err := ctrl.Send(context.Background(), pkB, appnet.TypeDmsg, "nobody home", SendOpts{})
		if err == nil || res.Parked {
			t.Errorf("%s: err=%v parked=%v, want an error", name, err, res.Parked)
		}
		_ = ctrl.Close() //nolint:errcheck
	}
	if box.count(pkB) != 0 {
		t.Error("parked anyway")
	}
}

// A peer that takes the write but never acks is how a dead conn shows. A send
// that waits for the ack, or watches for it, parks the message then.
func TestController_UnackedSendIsParked(t *testing.T) {
	hub := newMemHub()
	pkA, pkB := mustPK(t), mustPK(t)
	box := newInbox(t)
	ctrlB := New(Config{
		Client: &memClient{hub, pkB}, Networks: []appnet.Type{appnet.TypeDmsg}, OnEvent: func(Event) {},
		PreHandleFrame: func(cipher.PubKey, []byte) bool { return true },
	})
	ctrlA := New(Config{
		Client: &memClient{hub, pkA}, Networks: []appnet.Type{appnet.TypeDmsg}, OnEvent: func(Event) {},
		Parker: inboxParker{box, pkA}, StaleAckWindow: 50 * time.Millisecond,
	})
	for _, c := range []*Controller{ctrlB, ctrlA} {
		if err := c.Start(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { _ = ctrlA.Close(); _ = ctrlB.Close() }) //nolint:errcheck

	res, err := ctrlA.Send(context.Background(), pkB, appnet.TypeDmsg, "waited", SendOpts{WaitAck: 50 * time.Millisecond})
	if err != nil || res.Acked || !res.Parked || res.ParkHost != box.host {
		t.Fatalf("wait: err=%v result=%+v, want parked", err, res)
	}
	if _, err := ctrlA.Send(context.Background(), pkB, appnet.TypeDmsg, "watched", SendOpts{RequestAck: true}); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for box.count(pkB) < 2 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if box.count(pkB) != 2 {
		t.Errorf("inbox holds %d for B, want 2", box.count(pkB))
	}
}

// A raw control frame is parked when no network delivers it or the peer does
// not ack it, and the peer's PreHandleFrame gets it when it fetches. A frame
// the peer acks is not parked.
func TestController_SendRawAcked(t *testing.T) {
	hub := newMemHub()
	pkA, pkB, pkC := mustPK(t), mustPK(t), mustPK(t)
	box := newInbox(t)
	ctrlA := New(Config{Client: &memClient{hub, pkA}, Networks: []appnet.Type{appnet.TypeDmsg}, OnEvent: func(Event) {}, Parker: inboxParker{box, pkA}})
	if err := ctrlA.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ctrlA.Close() }) //nolint:errcheck
	frame := []byte(`{"type":"pair-invite","id":"i1"}`)
	const wait = 100 * time.Millisecond

	parked, err := ctrlA.SendRawAcked(context.Background(), pkB, frame, "i1", wait)
	if err != nil || !parked {
		t.Fatalf("unreachable: parked=%v err=%v", parked, err)
	}
	parked, err = ctrlA.SendRawAcked(context.Background(), pkB, frame, "i1", wait)
	if err != nil || !parked || box.count(pkB) != 1 {
		t.Fatalf("a repeat: parked=%v err=%v held=%d, want stored once", parked, err, box.count(pkB))
	}

	var got []string
	ctrlB := New(Config{
		Client: &memClient{hub, pkB}, Networks: []appnet.Type{appnet.TypeDmsg}, OnEvent: func(Event) {},
		Parker: inboxParker{box, pkB},
		PreHandleFrame: func(peer cipher.PubKey, payload []byte) bool {
			got = append(got, peer.Hex()+" "+string(payload))
			return true
		},
	})
	if n := ctrlB.Unpark(context.Background()); n != 0 {
		t.Errorf("a control frame surfaced as %d chat lines", n)
	}
	if len(got) != 1 || got[0] != pkA.Hex()+" "+string(frame) {
		t.Errorf("PreHandleFrame got %q", got)
	}
	if box.count(pkB) != 0 {
		t.Error("taken frame left on the host")
	}

	// B is up but never acks, as when its app is down behind a live route.
	if err := ctrlB.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ctrlB.Close() }) //nolint:errcheck
	parked, err = ctrlA.SendRawAcked(context.Background(), pkB, []byte(`{"id":"i2"}`), "i2", wait)
	if err != nil || !parked || box.count(pkB) != 1 {
		t.Errorf("unacked: parked=%v err=%v held=%d", parked, err, box.count(pkB))
	}

	// C acks what it takes.
	var ctrlC *Controller
	ctrlC = New(Config{
		Client: &memClient{hub, pkC}, Networks: []appnet.Type{appnet.TypeDmsg}, OnEvent: func(Event) {},
		PreHandleFrame: func(peer cipher.PubKey, _ []byte) bool {
			ack, _ := (message.Envelope{Type: message.TypeAck, ID: "i3"}).Marshal() //nolint:errcheck
			go ctrlC.SendRaw(context.Background(), peer, ack)                       //nolint:errcheck
			return true
		},
	})
	if err := ctrlC.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ctrlC.Close() }) //nolint:errcheck
	parked, err = ctrlA.SendRawAcked(context.Background(), pkC, []byte(`{"id":"i3"}`), "i3", 2*time.Second)
	if err != nil || parked || box.count(pkC) != 0 {
		t.Errorf("acked: parked=%v err=%v held=%d, want delivered", parked, err, box.count(pkC))
	}

	noPark := New(Config{Client: &memClient{hub, pkA}, Networks: []appnet.Type{appnet.TypeDmsg}, OnEvent: func(Event) {}})
	if parked, err := noPark.SendRawAcked(context.Background(), mustPK(t), frame, "i1", wait); err == nil || parked {
		t.Errorf("without a parker: parked=%v err=%v, want the send error", parked, err)
	}
}

// ParkText parks without a network attempt and without an outgoing record.
func TestController_ParkText(t *testing.T) {
	hub := newMemHub()
	pkA, pkB := mustPK(t), mustPK(t)
	box := newInbox(t)
	recA, recB := &recorder{}, &recorder{}
	ctrlA := New(Config{Client: &memClient{hub, pkA}, Networks: []appnet.Type{appnet.TypeDmsg}, OnEvent: recA.on, Parker: inboxParker{box, pkA}})
	ctrlB := New(Config{Client: &memClient{hub, pkB}, Networks: []appnet.Type{appnet.TypeDmsg}, OnEvent: recB.on, Store: boltStore(t), Parker: inboxParker{box, pkB}})
	for _, c := range []*Controller{ctrlA, ctrlB} {
		if err := c.Start(context.Background()); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = c.Close() }) //nolint:errcheck
	}
	for range 2 {
		if !ctrlA.ParkText(context.Background(), pkB, "missed", "call-1") {
			t.Fatal("ParkText did not park")
		}
	}
	if n := box.count(pkB); n != 1 {
		t.Fatalf("inbox holds %d, want 1", n)
	}
	if n := ctrlB.Unpark(context.Background()); n != 1 {
		t.Fatalf("Unpark filed %d, want 1", n)
	}
	waitFor(t, recB, func(e Event) bool { return e.Dir == "in" && e.ID == "call-1" && e.Text == "missed" })
	if e, ok := recA.find(func(e Event) bool { return e.Dir == "out" }); ok {
		t.Errorf("ParkText recorded %+v", e)
	}
}

// A message that arrived live and was deleted does not come back from the
// copy parked for it.
func TestController_DeletedMessageStaysDeleted(t *testing.T) {
	box, pkA, pkB := newInbox(t), mustPK(t), mustPK(t)
	store := boltStore(t)
	c := New(Config{Client: &memClient{newMemHub(), pkB}, Store: store, Parker: inboxParker{box, pkB}})
	frame, err := (message.Envelope{Type: message.TypeMsg, ID: "m1", Body: "hi"}).Marshal()
	if err != nil {
		t.Fatal(err)
	}
	if !c.handleFrame(pkA, "dmsg", frame, time.Now(), func([]byte) error { return nil }) {
		t.Fatal("the live message did not surface")
	}
	if ok, err := store.DeleteByID(pkA.Hex(), "m1"); !ok || err != nil {
		t.Fatalf("delete = %v, %v", ok, err)
	}
	box.put(pkA, pkB, frame, time.Now())
	if n := c.Unpark(context.Background()); n != 0 {
		t.Errorf("the parked copy surfaced %d times", n)
	}
}
