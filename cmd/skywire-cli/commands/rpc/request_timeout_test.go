package clirpc

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestFetchWithinGivesUp(t *testing.T) {
	block := make(chan struct{})
	defer close(block)
	_, err := fetchWithin(10*time.Millisecond, func() ([]byte, error) { <-block; return nil, nil })
	require.ErrorContains(t, err, "--timeout")

	body, err := fetchWithin(time.Minute, func() ([]byte, error) { return []byte("ok"), nil })
	require.NoError(t, err)
	require.Equal(t, "ok", string(body))
}

// An address that is dmsg:// already needs no entry in the deployment map.
func TestDmsgURLOf(t *testing.T) {
	require.Equal(t, "dmsg://abc:80/health", dmsgURLOf("dmsg://abc:80/health"))
	require.Empty(t, dmsgURLOf("http://example.com/health"))
}

func TestCallTimeoutTakesRequestTimeout(t *testing.T) {
	defer func(d time.Duration) { RequestTimeout = d }(RequestTimeout)
	RequestTimeout = 0
	require.Equal(t, time.Duration(Timeout)*time.Second, callTimeout())
	RequestTimeout = 2 * time.Minute
	require.Equal(t, 2*time.Minute, callTimeout())
}
