package call

import (
	"context"
	"io"
	"math"
	"net"
	"testing"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
)

// TestBridgeCallCarriesAudioBothWays places an answered Opus call between two
// visors whose devices are both bridged, the setup of an Android visor whose
// audio a page or app supplies, and checks each side hears the other's tone.
func TestBridgeCallCarriesAudioBothWays(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	pkA, _ := cipher.GenerateKeyPair()
	pkB, _ := cipher.GenerateKeyPair()
	lis := newMemListener()
	defer lis.Close() //nolint:errcheck

	opus := func() Codec {
		c, err := NewOpusCodec()
		if err != nil {
			t.Fatalf("opus: %v", err)
		}
		return c
	}
	bridgeA, bridgeB := NewBridge(), NewBridge()
	rang := make(chan Sig, 1)
	mgrB := NewManager(Config{
		LocalPK:      pkB,
		Dial:         func(context.Context, cipher.PubKey, uint16) (net.Conn, error) { return nil, io.EOF },
		ManualAnswer: true,
		Ring:         func(inv Sig) { rang <- inv },
		NewCodec:     opus,
		NewSource:    bridgeB.Source,
		NewSink:      bridgeB.Sink,
	})
	go mgrB.Serve(ctx, lis)
	mgrA := NewManager(Config{
		LocalPK:   pkA,
		Dial:      func(context.Context, cipher.PubKey, uint16) (net.Conn, error) { return lis.dial() },
		NewCodec:  opus,
		NewSource: bridgeA.Source,
		NewSink:   bridgeA.Sink,
	})
	mgrA.Dial(pkB, RingTimeout+10*time.Second)

	select {
	case inv := <-rang:
		if err := mgrB.Answer(inv.CallID); err != nil {
			t.Fatalf("Answer: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("call never rang")
	}

	tone := make([]int16, FrameSamples)
	for i := range tone {
		tone[i] = int16(8000 * math.Sin(2*math.Pi*440*float64(i)/SampleRate))
	}
	heard := func(b *Bridge) float64 {
		pcm := make([]int16, FrameSamples)
		b.Pull(pcm)
		var s float64
		for _, v := range pcm {
			s += float64(v) * float64(v)
		}
		return math.Sqrt(s / float64(len(pcm)))
	}
	var atA, atB float64
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && (atA < 1000 || atB < 1000) {
		bridgeA.Push(tone)
		bridgeB.Push(tone)
		time.Sleep(20 * time.Millisecond)
		atA, atB = max(atA, heard(bridgeA)), max(atB, heard(bridgeB))
	}
	if atA < 1000 || atB < 1000 {
		t.Fatalf("tone level heard: A %.0f, B %.0f, want both over 1000", atA, atB)
	}
}
