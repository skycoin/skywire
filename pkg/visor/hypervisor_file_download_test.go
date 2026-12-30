//go:build !mobile

package visor

import (
	"io"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
)

func TestFileDownloads(t *testing.T) {
	var downloads fileDownloads
	pk, _ := cipher.GenerateKeyPair()
	other, _ := cipher.GenerateKeyPair()
	one, end := downloads.Begin(pk, "a.iso")
	_, endOther := downloads.Begin(other, "b")
	defer endOther()
	one.size.Store(10e6)
	now := time.Now()
	require.Negative(t, downloads.Of(pk, now)[0].Speed)

	send := func(n int) {
		_, err := one.Writer(io.Discard).Write(make([]byte, n))
		require.NoError(t, err)
	}
	for i := 1; i <= 4; i++ {
		send(1e6)
		got := downloads.Of(pk, now.Add(time.Duration(i)*time.Second))
		require.Len(t, got, 1)
		require.EqualValues(t, i*1e6, got[0].Sent)
		require.InDelta(t, 1e6, got[0].Speed, 1)
	}
	// Nothing was sent for the whole span, so the speed is zero.
	downloads.Of(pk, now.Add(6*time.Second))
	require.Zero(t, downloads.Of(pk, now.Add(9*time.Second))[0].Speed)
	end()
	require.Empty(t, downloads.Of(pk, now))
	require.Len(t, downloads.Of(other, now), 1)
}
